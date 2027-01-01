"""Compare read-only compute status with archived Python and no live gateway."""

import argparse
import ast
import builtins
import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
from types import SimpleNamespace


ROOT = Path(__file__).resolve().parents[1]
SOURCE = ROOT / "recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl"
MANIFEST = (ROOT / "docs/ORIGINAL-DEPLOYMENT-ARCHIVE.md").read_text(encoding="utf-8").splitlines()
BASE = "var/lib/workspace-compute/ws01/"
PUBLISHED = "run/workspace-compute/ws01/stations.json"
LIMITS = "etc/workspace-mgr/limits.conf"
OLD, NEW = "2001-02-03T04:05:06Z", "2999-02-03T04:05:06Z"


def check(value, message):
    if not value:
        raise RuntimeError(message)


def selected(filename, names, **dependencies):
    path = SOURCE / filename
    raw = path.read_bytes()
    source = path.relative_to(ROOT).as_posix()
    digest = hashlib.sha256(raw).hexdigest()
    check(not path.is_symlink() and f"| `{source}` | {len(raw)} | `{digest}` |" in MANIFEST, source)
    required = set(names.split())
    body = []
    for node in ast.parse(raw, filename=source).body:
        if isinstance(node, ast.FunctionDef) and not node.decorator_list:
            name = node.name
        elif isinstance(node, ast.Assign) and len(node.targets) == 1 and isinstance(node.targets[0], ast.Name):
            name = node.targets[0].id
        else:
            continue
        if name in required:
            check(not any(isinstance(n, (ast.Import, ast.ImportFrom)) for n in ast.walk(node)), name)
            required.remove(name)
            body.append(node)
    check(not required, (filename, required))
    allowed = "ValueError KeyError TypeError any bool dict int isinstance len list set str type".split()
    env = dict(dependencies, __builtins__={key: getattr(builtins, key) for key in allowed})
    exec(compile(ast.Module(body=body, type_ignores=[]), source, "exec"), env)
    return SimpleNamespace(**{name: env[name] for name in names.split()})


def reference():
    cfg = selected("config.py", "ETC_DIR LIMITS_FILE COMPUTE_STATE_DIR COMPUTE_KEYS_DIR COMPUTE_RUN_DIR "
                   "COMPUTE_LABEL_MAX COMPUTE_MODES")
    features = selected("features.py", "OFF COMPUTE_LINE_RE COMPUTE_TIERS COMPUTE_OFF COMPUTE_STATIONS_RE "
                        "COMPUTE_MAX_STATIONS parse_compute read_compute parse_compute_stations read_compute_stations",
                        re=re, config=cfg)
    # strptime imports its standard-library parser internally. Keep that
    # operation outside the extracted code, which has no import or I/O builtins.
    dates = SimpleNamespace(strptime=lambda value, fmt: datetime.datetime.strptime(value, fmt),
                            fromtimestamp=datetime.datetime.fromtimestamp)
    return selected(
        "compute.py", "SLOTS _LABEL_RE _ISO_RE account _suffix paths _record _server_features read_policy "
        "parse_label read_meta _expired _now _parse_iso _count xfer_stat read_seen _slot_status status",
        config=cfg, features=features, re=re, json=SimpleNamespace(loads=json.loads),
        datetime=SimpleNamespace(datetime=dates, timezone=datetime.timezone),
        role=SimpleNamespace(is_comm=lambda rec: rec.get("role") == "comm"), UsageError=ValueError,
        _key_entries=lambda ctx, ws: ctx.entries, _gate_body=lambda *args: None,
    ).status


def fixtures():
    yield "empty", {}, [], []
    seen = dict(lastOnline=OLD, lastXfer=dict(kind="get", at=OLD, bytes=125, ms=3, path="REDACT_ME"))
    yield "first", {
        LIMITS: "COMPUTE=task,native,script\nCOMPUTE_STATIONS=1\n",
        BASE + "stations.json": dict(mode="multi", slots={"1": dict(label="主机")}),
        BASE + "policy.json": dict(server=[], set=["script", "task", "task", "unknown"]),
        BASE + "seen.json": seen,
    }, [1], []
    yield "beyond-limit", {
        LIMITS: "COMPUTE=task\nCOMPUTE_STATIONS=1\n",
        BASE + "stations.json": dict(mode="multi", slots={"2": dict(label="预留"), "3": dict(label="乙", expires=OLD)}),
        BASE + "seen.json": seen,
        BASE + "seen-2.json": seen,
        BASE + "seen-3.json": dict(seen, lastOnline="invalid"),
    }, [3], [dict(slot=1, pairId="0000000000000001", expires=OLD, stationDays=0),
             dict(slot=2, pairId="0000000000000002", expires=NEW, stationDays=30)]
    yield "closed", {
        LIMITS: "COMPUTE=off\nCOMPUTE_STATIONS=2\n",
        BASE + "stations.json": dict(mode="single", slots={"2": dict(label="备机", expires=NEW)}),
        BASE + "policy.json": dict(set=["task"]),
        BASE + "seen-2.json": dict(lastOnline=OLD, lastXfer=dict(kind="put", at=OLD, bytes=True, ms=9)),
    }, [2], []
    yield "invalid", {
        LIMITS: "COMPUTE=script\nCOMPUTE_STATIONS=1\nCOMPUTE_STATIONS=2\n",
        BASE + "stations.json": dict(mode="bad", slots={"1": dict(label=" 未登记 ", expires="bad")}),
        BASE + "policy.json": "invalid",
        BASE + "seen.json": seen,
    }, [], []
    yield "pending", {
        LIMITS: "COMPUTE=task\nCOMPUTE_STATIONS=1\n",
        BASE + "stations.json": dict(mode="single", slots={"1": dict(label="等候")}),
    }, [], [dict(slot=1, pairId="0000000000000001", expires=NEW, stationDays=7),
            dict(slot=3, pairId="0000000000000002", expires=OLD, stationDays=0)]


def write_case(root, docs, paired, pending, *, station_source=False):
    # The original controller sees in-memory evidence for registered slots
    # and waiting offers. No key or pairing files are opened or created.
    entries = [(None, "station", n) for n in paired]
    docs = dict(docs)
    if paired or pending:
        meta = docs[BASE + "stations.json"]
        rows = []
        for n in paired:
            info = meta["slots"][str(n)]
            expired = info.get("expires") == OLD
            # A stale flag deliberately contradicts expiry on standalone cases.
            rows.append(dict(slot=n, label=info["label"], expires=info.get("expires"),
                             expired=expired if station_source else not expired))
        docs[PUBLISHED] = dict(v=1, max=3, mode=meta["mode"], stations=rows)
        live = dict(v=1, stations=[dict(slot=n, online=True, paused=False) for n in paired])
        if pending:
            live["pending"] = dict(serial=len(pending), slots=pending)
        if not station_source:
            docs["study/stations/ws01.json"] = live
    record = dict(state="running", port=6768, user="lab_work", createdAt=OLD, updatedAt=OLD)
    records = dict(ws01=record)
    if station_source:
        records["ws02"] = dict(record, port=6769, role="comm", user="lab_comm", target="ws01",
                               contact="peer", link=dict(enabled=True, paired=True))
        docs["etc/workspace-mgr/wxbridge/ws02/contacts.json"] = dict(contacts=[dict(name="peer", agent="claude")])
    else:
        docs["study/host.json"] = {}
        docs["study/session.bin"] = "REDACT_ME"
    docs["var/lib/workspace-ctl/state.json"] = dict(version=1, workspaces=records)
    memory = {}
    for key, obj in docs.items():
        text = obj if isinstance(obj, str) else json.dumps(obj, ensure_ascii=False)
        path = root / key
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(text.encode())
        memory["/" + key] = text
    for offer in pending:
        entries.append((None, "pair", offer["pairId"]))
        suffix = "" if offer["slot"] == 1 else "-" + str(offer["slot"])
        memory["/" + BASE + "pair" + suffix + ".json"] = json.dumps(offer)
    return SimpleNamespace(files=SimpleNamespace(read_text=memory.get), store={"ws01": record},
                           entries=entries, clock=lambda: 1_700_000_000)


def snapshot(root):
    return {p.relative_to(root): (p.stat().st_mtime_ns, p.read_bytes() if p.is_file() else None)
            for p in (root, *root.rglob("*"))}


def query(binary, root, name, expected):
    before = snapshot(root)
    p = subprocess.run([binary, "--offline-root", root, "--", "compute", "status", "ws01"],
                       stdin=subprocess.DEVNULL, capture_output=True, cwd=binary.parent, timeout=15)
    check(snapshot(root) == before, (name, "modified directory"))
    check(not p.stderr and len(p.stdout.splitlines()) == 1, (name, p.returncode))
    result = json.loads(p.stdout)
    if expected is None:
        check(p.returncode == 6 and result.get("ok") is False and result.get("code") == 6
              and set(result) == {"ok", "code", "step", "message"}, (name, result))
        return
    check(p.returncode == 0 and json.dumps(result, sort_keys=True) ==
          json.dumps(dict(ok=True, data=expected), sort_keys=True), (name, result, expected))


def roundtrip(binary, station, status):
    def transfer(action, source, dest):
        p = subprocess.run([station, "-offline-host-" + action, source, dest],
                           stdin=subprocess.DEVNULL, capture_output=True, cwd=work, timeout=30)
        check(not p.returncode and not p.stderr and len(p.stdout.splitlines()) == 1, (action, p.returncode))
        info = json.loads(p.stdout)
        check(info["work"] == "ws01" and info["comm"] == "ws02" and info["routes"] == 1
              and not info["history"] and info["files"] > 0, info)
        return info["files"]

    work = binary.parent
    source, stored, exported = work / "initial", work / "stored", work / "exported"
    files = {
        LIMITS: "COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=3\n",
        BASE + "stations.json": dict(mode="multi", slots={"2": dict(label="Windows", expires=NEW)}),
        BASE + "policy.json": dict(server=["task"], set=["task"]),
        BASE + "seen-2.json": dict(lastOnline=OLD, lastXfer=dict(kind="get", bytes=234, ms=18, at=OLD)),
    }
    ctx = write_case(source, files, [2], [], station_source=True)
    expected = status(SimpleNamespace(ws_id="ws01"), ctx)
    imported = transfer("import", source, stored)
    count = transfer("export", stored, exported)
    before = snapshot(exported)
    index = (exported / "study/host.json").read_bytes()
    check(index and sum(data is not None for _, data in before.values()) == count, "missing snapshot files")
    query(binary, exported, "indexed", expected)

    # Damage a separate copy only. Confirm refusal cannot fix it implicitly.
    damaged = shutil.copytree(exported, work / "damaged")
    path = damaged / PUBLISHED
    original = path.read_bytes()
    path.write_bytes(b'{"v":1,"stations":[')
    query(binary, damaged, "truncated", None)
    path.write_bytes(original)
    query(binary, damaged, "restored", expected)
    reimported = transfer("import", exported, work / "reimported")
    check(count == reimported and snapshot(exported) == before
          and (exported / "study/host.json").read_bytes() == index, "indexed export changed")
    return dict(imported=imported, exported=count, reimported=reimported, index_unchanged=True, recovered=True)


def exercise(with_station=False):
    status = reference()
    passed = []
    with tempfile.TemporaryDirectory(prefix="compute-status-") as tmp:
        work = Path(tmp).resolve()
        binary = work / ("workspace-ctl.exe" if os.name == "nt" else "workspace-ctl")
        env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
                   GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
                   GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
        for key in ("GOOS", "GOARCH"):
            env.pop(key, None)
        subprocess.run(["go", "build", "-o", binary, "./cmd/workspace-ctl"], cwd=ROOT, env=env, check=True)
        for name, files, paired, pending in fixtures():
            root = work / name
            ctx = write_case(root, files, paired, pending)
            query(binary, root, name, status(SimpleNamespace(ws_id="ws01"), ctx))
            passed.append(name)
        report = dict(cases=passed, queries=len(passed), read_only=True, gateway=False)
        if with_station:
            station = work / ("station.exe" if os.name == "nt" else "station")
            subprocess.run(["go", "build", "-o", station, "./cmd/station"], cwd=ROOT, env=env, check=True)
            report["roundtrip"] = roundtrip(binary, station, status)
            report["queries"] += 3
    return report


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    parser.add_argument("--roundtrip", action="store_true", help="also check a real offline station export")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    report = exercise(args.roundtrip)
    print(json.dumps(report) if args.json else f"算力状态原版对照通过，{report['queries']} 次离线查询均未改写目录。")
