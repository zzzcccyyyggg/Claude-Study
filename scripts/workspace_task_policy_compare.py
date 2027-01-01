"""Compare fixed-task policy writes with archived set_tiers and synthetic station imports."""

import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
from types import SimpleNamespace

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from workspace_compute_status_compare import BASE, LIMITS, NEW, PUBLISHED, ROOT, check, selected, snapshot
from workspace_record_status_compare import STATE, records, write


POLICY = BASE + "policy.json"
REGISTRY = BASE + "stations.json"
CHOICE = "home/lab_work/.local/state/pc/station"
LOCAL = "study/stations/ws01.json"
ENABLED = "COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=2\n"
ON, OFF = '{"tiers":["task"]}', '{"tiers":[]}'


class Rejected(Exception):
    pass


def reference():
    # Hash-checked AST extraction. The original function receives an in-memory
    # store, a bounded request and only the three file operations below.
    cfg = selected("config.py", "ETC_DIR LIMITS_FILE COMPUTE_STATE_DIR COMPUTE_RUN_DIR "
                   "COMPUTE_KEYS_DIR COMPUTE_MAX_REQUEST_BYTES")
    errors = selected("errors.py", "PRECONDITION NOT_FOUND USAGE")
    features = selected("features.py", "OFF COMPUTE_LINE_RE COMPUTE_TIERS COMPUTE_OFF parse_compute "
                        "read_compute describe_compute", config=cfg, re=re)
    compute = selected("compute.py", "STEP _pre account _suffix paths _record _server_features _need_enabled "
                       "_json_request parse_set_request _write_policy set_tiers",
                       config=cfg, features=features, errors=errors, CtlError=Rejected, OSError=OSError,
                       role=SimpleNamespace(is_comm=lambda row: row.get("role") == "comm"),
                       json=SimpleNamespace(loads=json.loads, dumps=json.dumps),
                       UsageError=lambda msg: Rejected(errors.USAGE, "参数校验", msg))

    def expected(rows, ws_id, body, limits):
        calls = []

        def request(limit):
            check(len(body.encode()) <= limit == 4096, "unexpected request bound")
            return body

        def read(path):
            check(path == cfg.LIMITS_FILE, "unexpected reference read")
            return limits

        files = SimpleNamespace(read_text=read, ensure_dir=lambda *args: calls.append(args),
                                write_plain=lambda *args: calls.append(args))
        ctx = SimpleNamespace(files=files, store=SimpleNamespace(get=rows.get), read_request=request)
        try:
            result = compute.set_tiers(SimpleNamespace(ws_id=ws_id), ctx)
        except Rejected as exc:
            check(not calls, "rejected reference modified a file")
            code, step, message = exc.args
            return dict(ok=False, code=code, step=step, message=message), None
        check(len(calls) == 2 and calls[0] == ("/" + BASE.rstrip("/"), 0o755)
              and calls[1][0] == "/" + POLICY and calls[1][2] == 0o644, "unexpected write target")
        return dict(ok=True, data=result), calls[1][1].encode()

    return expected


def compare(binary, station=None):
    work = binary.parent
    source = work / "source"
    rows = records()
    write(source, STATE, dict(version=1, workspaces=rows))
    write(source, LIMITS, ENABLED.encode())
    control = "etc/workspace-mgr/wxbridge/ws02/"
    write(source, control + "contacts.json", dict(contacts=[dict(name=rows["ws02"]["contact"], agent="claude")]))
    write(source, control + "target-home", b"/home/lab_work\n")
    archived = reference()
    report = dict(archived_cases=0, policy_writes=0, rejected=0, status_queries=0, station_calls=0, roundtrips={})

    def command(root, action, ws_id, body, code):
        p = subprocess.run([binary, "--offline-root", root, "--", "compute", action, ws_id], cwd=work,
                           input=body.encode(), timeout=15, capture_output=True)
        check(p.returncode == code and not p.stderr and len(p.stdout.splitlines()) == 1, (action, p.returncode, code))
        return json.loads(p.stdout)

    def edit(body, ws_id="ws01"):
        expected, contents = archived(rows, ws_id, body, (source / LIMITS).read_text(encoding="utf-8"))
        before = snapshot(source)
        actual = command(source, "set", ws_id, body, expected.get("code", 0))
        check(json.dumps(actual, sort_keys=True) == json.dumps(expected, sort_keys=True), (actual, expected))
        after = snapshot(source)
        if contents is not None:
            check((source / POLICY).read_bytes() == contents, "policy bytes differ from original")
            report["policy_writes"] += 1
        else:
            report["rejected"] += 1
        # Directory timestamps may change when the writer lock is taken.
        def others(view):
            return {k: v for k, v in view.items() if v[1] is not None and (contents is None or k != Path(POLICY))}

        check(others(before) == others(after), "unrelated input changed")
        report["archived_cases"] += 1

    def verify(root, tiers, paired):
        before = snapshot(root)
        result = command(root, "status", "ws01", "", 0)
        status = result["data"]
        check(result["ok"] and status["server"] == ["task"] and status["set"] == tiers
              and status["maxStations"] == 2 and len(status["stations"]) == 2, "wrong task policy")
        actual = [s["slot"] for s in status["stations"] if s["paired"]]
        check(actual == ([2] if paired else []) and not any(s["online"] or s["waiting"] for s in status["stations"]),
              "policy changed the known station set")
        if paired:
            slot = status["stations"][1]
            check(slot["label"] == "乙" and slot["expires"] == NEW and not slot["expired"]
                  and (root / CHOICE).read_bytes().strip() == b"2", "lost original slot or expiry")
        check(snapshot(root) == before, "status changed files")
        report["status_queries"] += 1

    def transfer(action, src, dst):
        p = subprocess.run([station, "-offline-host-" + action, src, dst], cwd=work, stdin=subprocess.DEVNULL,
                           timeout=30, capture_output=True)
        check(not p.returncode and not p.stderr and len(p.stdout.splitlines()) == 1, (action, p.returncode))
        info = json.loads(p.stdout)
        check(info["work"] == "ws01" and info["comm"] == "ws02" and info["routes"] == 1
              and not info["history"] and info["files"] > 0, info)
        report["station_calls"] += 1
        return info["files"]

    def cycle(name, tiers, paired=False):
        verify(source, tiers, paired)
        if not paired:
            check(not any((source / path).exists() for path in (REGISTRY, PUBLISHED, LOCAL, CHOICE)),
                  "standalone policy created station data")
        if station is None:
            return
        store, exported = work / (name + "-store"), work / (name + "-export")
        before = snapshot(source)
        count = transfer("import", source, store)
        check(snapshot(source) == before, "import modified source")
        published = transfer("export", store, exported)
        verify(exported, tiers, paired)
        index = snapshot(exported)
        check(Path("study/host.json") in index and command(exported, "set", "ws01", ON, 3)["ok"] is False,
              "indexed export accepted a policy edit")
        report["rejected"] += 1
        reopened = transfer("import", exported, work / (name + "-again"))
        check(snapshot(exported) == index and reopened == published, "indexed files changed")
        report["roundtrips"][name] = [count, published, reopened]

    for bad in ("{}", '{"tiers":null}', '{"tiers":["task","task"]}', '{"tiers":["script"]}',
                '{"tiers":["task","native"]}', '{"tiers":["unknown"]}', '{"tiers":[],"slot":1}'):
        edit(bad)
    edit(ON, "ws02")
    edit(ON, "ws08")
    write(source, LIMITS, b"COMPUTE=off\n")
    edit(ON)
    write(source, LIMITS, ENABLED.encode())
    edit(OFF)
    cycle("empty", [])
    edit(ON)
    cycle("task", ["task"])
    edit(OFF)
    cycle("disabled", [])
    write(source, REGISTRY, dict(mode="multi", slots={"1": dict(label="预留"), "2": dict(label="乙", expires=NEW)}))
    write(source, PUBLISHED, dict(v=1, mode="multi", max=2, stations=[dict(slot=2, label="乙", expires=NEW, expired=False)]))
    write(source, LOCAL, dict(v=1, stations=[dict(slot=2, online=False, paused=True, jobs=["done"])]))
    write(source, CHOICE, b"2\n")
    edit(ON)
    cycle("slot-two", ["task"], True)
    edit(OFF)
    cycle("slot-two-disabled", [], True)
    return report


def exercise(roundtrip=False):
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="workspace-task-policy-") as tmp:
        def build(name):
            binary = Path(tmp).resolve() / (name + (".exe" if os.name == "nt" else ""))
            subprocess.run(["go", "build", "-o", binary, "./cmd/" + name], cwd=ROOT, env=env, check=True)
            return binary

        return compare(build("workspace-ctl"), build("station") if roundtrip else None)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    parser.add_argument("--roundtrip", action="store_true", help="import, export and reopen each synthetic policy")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise(args.roundtrip)
    print(json.dumps(result) if args.json else f"固定任务策略对照通过，原版分支共 {result['archived_cases']} 项。")
