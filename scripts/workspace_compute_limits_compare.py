"""Compare the file-only computation in fw-compat to the archived controller."""

import argparse
from contextlib import nullcontext
import datetime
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
from workspace_compute_status_compare import LIMITS, NEW, OLD, PUBLISHED, ROOT, check, selected, snapshot
from workspace_record_status_compare import STATE, STAMP, records, write
from workspace_task_policy_compare import CHOICE, POLICY, REGISTRY


SCOPE = "offline-contact-and-compute-files-only"


def reference():
    cfg = selected("config.py", "ETC_DIR LIMITS_FILE COMPUTE_STATE_DIR COMPUTE_RUN_DIR COMPUTE_KEYS_DIR "
                   "COMPUTE_MODES COMPUTE_LABEL_MAX COMPUTE_MAX_REQUEST_BYTES")
    features = selected("features.py", "OFF COMPUTE_LINE_RE COMPUTE_TIERS COMPUTE_OFF COMPUTE_STATIONS_RE "
                        "COMPUTE_MAX_STATIONS parse_compute read_compute parse_compute_stations read_compute_stations",
                        re=re, config=cfg)
    dates = SimpleNamespace(strptime=lambda value, fmt: datetime.datetime.strptime(value, fmt),
                            fromtimestamp=datetime.datetime.fromtimestamp)

    # Use exactly the pre-existing synthetic publication as slot evidence.
    # No archived account lookup, key parser, region writer or service runner.
    def paired(ctx, key):
        raw = ctx.data[compute.paths(key)["published"]]
        return sorted(row["slot"] for row in json.loads(raw)["stations"])

    def publish(ctx, key):
        path = compute.paths(key)["published"]
        # Model publish's best-effort failure after _write_meta saved the
        # private settings. No actual account lookup or privileged write.
        if ctx.interrupted or path not in ctx.data:
            return False
        next_value = compute.published_text(ctx, key)
        if ctx.data[path] == next_value:
            return False
        ctx.data[path] = next_value
        return True

    compute = selected("compute.py", "SLOTS _LABEL_RE _ISO_RE account _suffix paths _server_features read_policy "
                       "_write_policy parse_label read_meta _expired _now _parse_iso published_text refresh_server_limits "
                       "_record _need_enabled _json_request parse_stations_request _write_meta stations",
                       features=features, config=cfg, sorted=sorted, tuple=tuple, re=re, OSError=OSError, CtlError=RuntimeError,
                       UsageError=ValueError, json=SimpleNamespace(loads=json.loads, dumps=json.dumps),
                       datetime=SimpleNamespace(datetime=dates, timezone=datetime.timezone),
                       role=SimpleNamespace(is_comm=lambda row: row.get("role") == "comm"),
                       _paired_slots=paired, publish=publish, refresh_region=lambda *args: False)

    def run(rows, data, blocked, interrupted=None):
        def id_lock(key):
            if key in blocked:
                raise OSError("synthetic unavailable workspace")
            return nullcontext()

        def save(path, contents, mode):
            expected = path == "/" + REGISTRY if interrupted is not None else path.endswith("/policy.json")
            check(path in data and expected and mode == 0o644, "unexpected reference write")
            data[path] = contents

        files = SimpleNamespace(read_text=data.get, ensure_dir=lambda *args: None, write_plain=save)
        store = SimpleNamespace(get=rows.get, id_lock=id_lock, records=lambda: rows)
        ctx = SimpleNamespace(files=files, store=store, data=data, interrupted=interrupted is not None,
                              clock=lambda: 1700000000)
        if interrupted is not None:
            ctx.read_request = lambda limit: json.dumps(interrupted) if limit == 4096 else None
            return compute.stations(SimpleNamespace(ws_id="ws01"), ctx)
        return compute.refresh_server_limits(ctx)
    return run


def fixture(root, mixed):
    rows = records()
    docs = {
        POLICY: dict(server=["task"], set=["task"]),
        REGISTRY: dict(mode="multi", slots={"1": dict(label="预留"), "2": dict(label="乙", expires=OLD),
                                           "3": dict(label="丙", expires=NEW)}),
        PUBLISHED: dict(v=1, mode="multi", max=3, stations=[dict(slot=2, label="乙", expires=OLD, expired=False),
                                                           dict(slot=3, label="丙", expires=NEW, expired=False)]),
        CHOICE: "3\n",
    }
    if mixed:
        for n, state in ((3, "stopped"), (4, "destroying"), (5, "destroyed"), (6, "running"),
                         (7, "failed"), (8, "stopped")):
            rows[f"ws0{n}"] = dict(state=state, port=6767+n, createdAt=STAMP, updatedAt=STAMP)
        for n in (2, 3, 4, 5, 7, 8):
            docs[POLICY.replace("ws01", f"ws0{n}")] = dict(server=[] if n == 8 else ["task"],
                                                         set=["task"] if n < 7 else [])
    else:
        control = "etc/workspace-mgr/wxbridge/ws02/"
        docs[control + "contacts.json"] = dict(contacts=[dict(name=rows["ws02"]["contact"], agent="claude")])
        docs[control + "target-home"] = "/home/lab_work\n"
    docs[STATE] = dict(version=1, workspaces=rows)
    memory = {}
    for name, doc in docs.items():
        text = doc if isinstance(doc, str) else json.dumps(doc, ensure_ascii=False) + "\n"
        memory["/" + name] = text
        write(root, name, text.encode())
    return rows, memory


def compare(binary, station=None):
    work = binary.parent
    archived = reference()
    report = dict(scope=SCOPE, changes=[], failed_passes=0, station_calls=0, roundtrips={})

    def refresh(path, rows, memory, compute, maximum, blocked=()):
        limits = f"COMM=private,group\nCOMPUTE={compute}\nCOMPUTE_STATIONS={maximum}\n"
        memory["/" + LIMITS] = limits
        write(path, LIMITS, limits.encode())
        before = snapshot(path)
        count = archived(rows, memory, blocked)
        p = subprocess.run([binary, "--offline-root", path, "--", "fw-compat"], cwd=work,
                           stdin=subprocess.DEVNULL, capture_output=True, timeout=15)
        expected = dict(scope=SCOPE)
        if count:
            expected["computeLimits"] = count
        if blocked:
            expected["failed"] = list(blocked)
            report["failed_passes"] += 1
        check(not p.returncode and not p.stderr and len(p.stdout.splitlines()) == 1
              and json.loads(p.stdout) == dict(ok=True, data=expected), (count, p.returncode, p.stdout))
        after = snapshot(path)
        check(before.keys() == after.keys(), "created or lost station files")
        for key, (mtime, raw) in after.items():
            if raw is None:
                continue
            name = "/" + key.as_posix()
            check(raw == memory[name].encode(), ("unexpected bytes", key))
            if raw == before[key][1]:
                check(mtime == before[key][0], ("rewritten without change", key))
        report["changes"].append(count)

    root = work / "mixed"
    rows, docs = fixture(root, True)
    leaf = POLICY.replace("ws01", "ws03")
    # The archived in-memory lock fails for this ID. The real file command
    # encounters a private directory instead of a regular policy document.
    (root / leaf).unlink()
    (root / leaf).mkdir()
    refresh(root, rows, docs, "off", 1, ("ws03",))
    refresh(root, rows, docs, "off", 1, ("ws03",))
    (root / leaf).rmdir()
    write(root, leaf, docs["/" + leaf].encode())
    refresh(root, rows, docs, "off", 1)
    refresh(root, rows, docs, "task", 1)
    refresh(root, rows, docs, "task", 3)
    refresh(root, rows, docs, "task", 3)
    check(report["changes"] == [2, 0, 1, 4, 1, 0], report)

    source = work / "source"
    rows, docs = fixture(source, False)
    docs["/" + LIMITS] = "COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=3\n"
    write(source, LIMITS, docs["/" + LIMITS].encode())
    edit = dict(mode="single", labels={"1": "保留名", "2": "改名乙"})
    original = archived(rows, docs, (), interrupted=edit)
    check(original == dict(id="ws01", mode="single", labels={**edit["labels"], "3": "丙"}),
          "unexpected original station settings")

    def blocked_edit(action, body, code):
        result = subprocess.run([binary, "--offline-root", source, "--", "compute", action, "ws01"],
                                input=json.dumps(body).encode(), cwd=work, capture_output=True, timeout=15)
        check(result.returncode == code and not result.stderr and json.loads(result.stdout)["code"] == code,
              ("expected rejected station operation", action, result.returncode))

    if os.name == "nt":
        # The existing publication can be read but a Windows rename fails
        # while this handle is open. Only the temporary fixture is affected.
        with (source / PUBLISHED).open("rb"):
            blocked_edit("stations", edit, 6)
        report["interrupted"] = "windows-rename"
    else:
        # POSIX rename can replace an open file. Materialize the same
        # interrupted pair of documents from the archived pure functions.
        write(source, REGISTRY, docs["/" + REGISTRY].encode())
        report["interrupted"] = "archived-private-write"
    blocked_edit("set", dict(tiers=[]), 3)
    for key, value in docs.items():
        check((source / key.lstrip("/")).read_bytes() == value.encode(), ("unexpected interrupted file", key))
    if station is not None:
        before = snapshot(source)
        p = subprocess.run([station, "-offline-host-import", source, work / "stale-store"], cwd=work,
                           stdin=subprocess.DEVNULL, capture_output=True, timeout=30)
        check(p.returncode == 1 and not p.stdout and len(p.stderr.splitlines()) == 1 and snapshot(source) == before,
              "expected an ordinary import rejection before repair")
        report["station_calls"] += 1
        report["stale_import_rejected"] = True
    refresh(source, rows, docs, "off", 1)
    refresh(source, rows, docs, "off", 1)
    check(report["changes"][-2:] == [1, 0], "repair was not idempotent")
    check(json.loads(docs["/" + POLICY]) == dict(server=[], set=[]), "old grant survived shutdown")
    pub = json.loads(docs["/" + PUBLISHED])
    check(pub["mode"] == "single" and pub["max"] == 1 and
          pub["stations"] == [dict(slot=2, label="改名乙", expires=OLD, expired=True),
                              dict(slot=3, label="丙", expires=NEW, expired=False)],
          "changed slot identities or deadlines")
    if station is None:
        return report

    def transfer(action, src, dst):
        p = subprocess.run([station, "-offline-host-" + action, src, dst], cwd=work,
                           stdin=subprocess.DEVNULL, capture_output=True, timeout=30)
        check(not p.returncode and not p.stderr and len(p.stdout.splitlines()) == 1, (action, p.returncode))
        info = json.loads(p.stdout)
        check(info["work"] == "ws01" and info["comm"] == "ws02" and info["routes"] == 1 and not info["history"], info)
        report["station_calls"] += 1
        return info["files"]

    for name in ("off", "task"):
        if name == "task":
            refresh(source, rows, docs, name, 3)
        before = snapshot(source)
        store, exported = work / (name + "-store"), work / (name + "-export")
        count = transfer("import", source, store)
        number = transfer("export", store, exported)
        check(snapshot(source) == before, "source modified during import")
        indexed = snapshot(exported)
        policy = json.loads((exported / POLICY).read_bytes())
        publication = json.loads((exported / PUBLISHED).read_bytes())
        check(policy == dict(server=["task"] if name == "task" else [], set=[])
              and json.loads((exported / REGISTRY).read_bytes()) == json.loads(docs["/" + REGISTRY])
              and publication == json.loads(docs["/" + PUBLISHED]) and (exported / CHOICE).read_bytes().strip() == b"3",
              "changed grants or registered slots after reopening")
        reopened = transfer("import", exported, work / (name + "-again"))
        check(reopened == number and snapshot(exported) == indexed, "indexed export changed")
        report["roundtrips"][name] = [count, number, reopened]
    check(report["changes"] == [2, 0, 1, 4, 1, 0, 1, 0, 1], report)
    return report


def exercise(roundtrip=False):
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="workspace-compute-limits-") as tmp:
        def build(name):
            binary = Path(tmp).resolve() / (name + (".exe" if os.name == "nt" else ""))
            subprocess.run(["go", "build", "-o", binary, "./cmd/" + name], cwd=ROOT, env=env, check=True)
            return binary

        return compare(build("workspace-ctl"), build("station") if roundtrip else None)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    parser.add_argument("--roundtrip", action="store_true", help="import, export and reopen a synthetic host copy")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise(args.roundtrip)
    print(json.dumps(result) if args.json else f"算力上限对照通过，按工作区计数 {result['changes']}。")
