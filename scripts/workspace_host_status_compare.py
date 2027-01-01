"""Compare host-status for copied v1 inventories with archived resource and feature readers."""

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
from workspace_compute_status_compare import LIMITS, ROOT, check, selected, snapshot
from workspace_installed_profile_compare import cases, fixture, reference as resource_reference
from workspace_record_status_compare import SCOPE, STAMP, STATE, records, write


def reference():
    # Reuse the hash-checked hoststatus.py limit readers and group_ports.
    limits_reader = resource_reference()
    cfg = selected("config.py", "ETC_DIR LIMITS_FILE MEMINFO HOST_RESERVE_MB ROLE_COMM "
                   "DEFAULT_CPUS DEFAULT_MEMORY_MB MIN_MEMORY_MB")
    host = selected("hoststatus.py", "mem_available_mb", config=cfg)
    features = selected("features.py", "COMM_LINE_RE PARTS OFF ALL NONE parse read "
                        "COMPUTE_LINE_RE COMPUTE_TIERS COMPUTE_OFF parse_compute read_compute "
                        "COMPUTE_STATIONS_RE COMPUTE_MAX_STATIONS parse_compute_stations read_compute_stations",
                        config=cfg, re=re)
    resources = selected("resources.py", "HOLDING _RESERVE_RE _RESERVE_LINE_RE RESERVE_MAX_MB mem_total_mb "
                         "reserve_mb memory_of occupying committed_mb capacity",
                         config=cfg, re=re, sum=sum, max=max, CtlError=ValueError)

    def project(rows, raw, group, mem, cores):
        # Bytes are decoded without newline translation, as in runner.Files.
        # cpu_count is an explicit fixture, never the Python process's CPU count.
        texts = {cfg.LIMITS_FILE: raw.decode("utf-8"), cfg.MEMINFO: mem.decode("utf-8")}
        files = SimpleNamespace(read_text=lambda path: texts[path], cpu_count=lambda: cores)
        store = SimpleNamespace(records=lambda: rows)
        running, shared, reserve, ports = limits_reader(raw, group)
        capacity = resources.capacity(files, store, running=())
        check(capacity["memReserveMB"] == reserve, "archived reserve readers disagree")
        capacity.update(memAvailableMB=host.mem_available_mb(files), maxRunning=running, maxShared=shared,
                        reservedPorts=ports or [])
        compute = dict(features.read_compute(files), stations=features.read_compute_stations(files))
        return dict(scope=SCOPE, capacity=capacity, features=dict(features.read(files), compute=compute))

    return project


def compare(binary, station=None):
    work = binary.parent
    expected = reference()
    report = dict(scope=SCOPE, queries=0, archived=0, rejected=0, station_calls=0, roundtrips={})

    def query(root, group=0, *, cores=None, code=0, extra=()):
        before = snapshot(root)
        proc = subprocess.run([binary, "--offline-root", root, "--", "host-status", *extra], cwd=work,
                              stdin=subprocess.DEVNULL, capture_output=True, timeout=15)
        check(before == snapshot(root), (root.name, "query modified the copy"))
        check(proc.returncode == code and not proc.stderr and len(proc.stdout.splitlines()) == 1,
              (root.name, code, proc.returncode, proc.stdout[:120]))
        result = json.loads(proc.stdout)
        report["queries"] += 1
        if code:
            check(result["ok"] is False and result["code"] == code
                  and set(result) == {"ok", "code", "step", "message"}, (root.name, result))
            report["rejected"] += 1
            return
        rows = json.loads(before[Path(STATE)][1])["workspaces"]
        limits = before.get(Path(LIMITS), (None, b""))[1]
        memory = before.get(Path("proc/meminfo"), (None, b""))[1]
        original = expected(rows, limits, group, memory, cores)
        check(json.dumps(result, sort_keys=True) == json.dumps(dict(ok=True, data=original), sort_keys=True),
              (root.name, result, original))
        report["archived"] += 1
        return result["data"]

    empty = work / "empty"
    empty.mkdir()
    query(empty, code=3)
    write(empty, STATE, dict(version=1, workspaces={}))
    blank = query(empty)
    check(blank["capacity"]["memCommittedMB"] == 0 and blank["capacity"]["maxRunning"] is None, blank)
    query(empty, code=2, extra=("ws01",))
    write(empty, STATE, b'{"version":1,')
    query(empty, code=6)
    write(empty, STATE, dict(version=1, workspaces={}))
    check(query(empty) == blank, "state repair changed defaults")

    # 6144 running, 3072 starting (old record), 4097 stopping. A running
    # communication zone and every inactive work zone must stay out of the sum.
    mixed = work / "mixed"
    rows = records()
    for n, state in enumerate(("starting", "stopping", "stopped", "failed", "destroying", "destroyed"), 3):
        rows[f"ws0{n}"] = dict(port=6767+n, state=state, createdAt=STAMP, updatedAt=STAMP)
    rows["ws04"]["memoryMB"] = 4097
    rows["ws08"]["port"] = 8775
    write(mixed, STATE, dict(version=1, workspaces=rows))
    write(mixed, "proc/cpuinfo", b"processor : 0\nprocessor : 1\nprocessor : 3\n")
    write(mixed, "proc/meminfo", b"MemTotal: 16777216 kB\nMemAvailable: 3145984 kB\n")
    write(mixed, LIMITS, b"COMM=private\nCOMPUTE=native,task,script\nCOMPUTE_STATIONS=2\n"
                         b"HOST_RESERVE_MB=2048\nRESERVED_PORTS=6775\nMAX_RUNNING=6\nMAX_SHARED=0\n")
    first = query(mixed, cores=3)
    check(first["capacity"]["memCommittedMB"] == 13313 and first["capacity"]["memAllocatableMB"] == 14336, first)
    rows["ws01"]["state"] = "stopped"
    write(mixed, STATE, dict(version=1, workspaces=rows))
    write(mixed, LIMITS, b"COMM=off\nCOMPUTE=off\nHOST_RESERVE_MB=65536\n")
    second = query(mixed, cores=3)
    check(second["capacity"]["memCommittedMB"] == 7169 and second["capacity"]["memAllocatableMB"] == 0, second)
    write(mixed, LIMITS, b"COMM=group\nCOMM=private\nCOMPUTE=native\nCOMPUTE_STATIONS=0\nHOST_RESERVE_MB=bad\n")
    write(mixed, "proc/cpuinfo", b"processor: 0\nprocessor: 0\n")
    write(mixed, "proc/meminfo", b"MemTotal: invalid\nMemAvailable: 0 kB\n")
    bad = query(mixed)
    check(not bad["features"]["valid"] and not bad["features"]["compute"]["valid"]
          and bad["features"]["compute"]["stations"] == 1, bad)
    rows["ws05"]["port"] += 1000
    write(mixed, STATE, dict(version=1, workspaces=rows))
    query(mixed, code=3)

    def station_call(*args, event=None):
        body = b"" if event is None else json.dumps(event).encode() + b"\n"
        proc = subprocess.run([station, *args], cwd=work, input=body, capture_output=True, timeout=30)
        check(not proc.returncode and not proc.stderr and len(proc.stdout.splitlines()) == 1,
              (args[0], proc.returncode, proc.stderr[:160]))
        report["station_calls"] += 1
        return json.loads(proc.stdout)

    def transfer(action, src, dst):
        before = snapshot(src)
        reply = station_call("-offline-host-" + action, src, dst)
        check(reply["action"] == "host-" + action and not reply["history"]
              and reply["files"] > 0 and snapshot(src) == before, reply)
        return reply["files"]

    def reopen(name, store, group, original=None):
        folder, again = work / (name + "-export"), work / (name + "-again")
        count = transfer("export", store, folder)
        indexed = snapshot(folder)
        check(Path("study/host.json") in indexed and Path("study/session.bin") not in indexed
              and sum(data is not None for _, data in indexed.values()) == count, "expected ordinary indexed export")
        actual = query(folder, group)
        if original is not None:
            check(actual == original, (name, "projection changed on export"))
        else:
            check(json.loads(indexed[Path("study/host.json")][1])["empty_port_group"] == group
                  and actual["capacity"]["reservedPorts"] == [8768, 8775], "empty inventory lost its group")
        check(transfer("import", folder, again) == count and snapshot(folder) == indexed, "index changed")
        admin = station_call("-offline-zones-store", again, event=dict(op="admin", admin=dict(argv=["host-status"])))
        check(admin["ok"] and admin["action"] == "admin" and admin["data"]["features"] == actual["features"], name)
        # Station simulations add laboratory capacity and service observations.
        # For omitted MAX_RUNNING they use four, while the original reader returns None.
        capacity = admin["data"]["capacity"]
        for key, value in actual["capacity"].items():
            if value is not None:
                check(capacity[key] == value, (name, key, value, capacity[key]))
        if actual["capacity"]["maxRunning"] is None:
            check(capacity["maxRunning"] == 4, "unexpected lab default")
        report["roundtrips"][name] = count

    # The read-only report can describe invalid individual values even when
    # the stricter station importer or task policy editor must reject the file.
    for name, text, group, _, kind in cases():
        source = work / name
        fixture(source, text.encode(), group)
        original = query(source, group)
        if station and kind == "ok":
            store = work / (name + "-store")
            transfer("import", source, store)
            reopen(name, store, group, original)
    if station:
        store = work / "empty-store"
        event = dict(op="admin", admin=dict(argv=["port-group"], payload=dict(portGroup=2, reservedPorts=[8768, 8775])))
        reply = station_call("-offline-zones-empty-store", store, event=event)
        check(reply["ok"] and reply["data"]["group"] == 2, reply)
        reopen("empty-group", store, 2)
    return report


def exercise(roundtrip=False):
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="workspace-host-status-") as tmp:
        def build(name):
            binary = Path(tmp).resolve() / (name + (".exe" if os.name == "nt" else ""))
            subprocess.run(["go", "build", "-o", binary, "./cmd/" + name], cwd=ROOT, env=env, check=True)
            return binary

        return compare(build("workspace-ctl"), build("station") if roundtrip else None)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    parser.add_argument("--roundtrip", action="store_true", help="also export and reopen synthetic station copies")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise(args.roundtrip)
    print(json.dumps(result) if args.json else
          f"副本整机状态对照通过，{result['archived']} 次原函数对照，{result['rejected']} 次预期拒绝，"
          f"{len(result['roundtrips'])} 份索引目录重开。")
