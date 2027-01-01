"""Check the record-only status projection against archived pure functions."""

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
from workspace_compute_status_compare import ROOT, check, selected, snapshot


STATE = "var/lib/workspace-ctl/state.json"
SCOPE = "offline-record-only"
STAMP = "2026-01-01T00:00:00Z"


def reference():
    # Only pure configuration and formatting rules. Never load lifecycle.status,
    # the original runner, account inspection, a service probe or a real cgroup.
    cfg = selected("config.py", "DEFAULT_CPUS DEFAULT_MEMORY_MB AGENT_IDS ROLE_WORK ROLE_COMM ROLES "
                   "RDP_PORT_BASE NOVNC_PORT_BASE ETC_DIR RDP_DIR_NAME RDP_DIR FILES_USER_SUFFIX FILES_HOME_DIR "
                   "SSH_DIR EGRESS_USER_SUFFIX EGRESS_DIR MIHOMO_USER_SUFFIX MIHOMO_PORT_BASE IDENTITY_DIR IDS",
                   tuple=tuple, range=range)
    state = selected("state.py", "derive valid_user _setup_missing _components COMPONENTS "
                     "_COMPONENTS_BEFORE_WXBRIDGE _link_fields _xfer_fields", config=cfg)
    role = selected("role.py", "role_of is_comm", config=cfg)
    lifecycle = selected("lifecycle.py", "component_on components_view", role=role)
    resources = selected("resources.py", "cpus_of memory_of _CGROUP_ROOT _SLICE_ID_RE _BYTES_RE _FULL_RE _MIB "
                         "memory_now", config=cfg, re=re, float=float)

    def project(ws_id, raw, samples):
        def read(path, limit):
            data = samples.get(path)
            return None if data is None else data[:limit].decode("utf-8", "replace")

        files = SimpleNamespace(read_text=read)
        kind = role.role_of(raw)
        rec = dict(raw, components=state._components(raw))
        # The ports are derived only from the ID, including for custom users.
        info = state.derive(ws_id)
        return dict(scope=SCOPE, id=ws_id, port=raw["port"], state=raw["state"],
                    failedStep=raw.get("failedStep"), cpus=resources.cpus_of(raw),
                    memoryMB=resources.memory_of(raw), rdpPort=info["rdpPort"], novncPort=info["novncPort"],
                    memoryNow=resources.memory_now(files, ws_id) if raw["state"] == "running" else None,
                    setupVersion=raw.get("setupVersion", 0), setupMissing=state._setup_missing(raw),
                    components=lifecycle.components_view(rec), link=state._link_fields(kind, raw),
                    xfer=state._xfer_fields(kind, raw))
    return project


def write(root, name, value):
    path = root / name
    path.parent.mkdir(parents=True, exist_ok=True)
    if not isinstance(value, bytes):
        value = json.dumps(value, ensure_ascii=False).encode()
    path.write_bytes(value)


def records():
    base = dict(state="running", createdAt=STAMP, updatedAt=STAMP)
    work = dict(base, port=6768, user="lab_work", cpus=4, memoryMB=6144, setupVersion=1,
                setupMissing=["deepseek", "codex"], components=dict(desktop=False, rdp=True, files=True))
    comm = dict(base, port=6769, user="lab_comm", role="comm", contact="合成主控", target="ws01",
                link=dict(enabled=True, paired=True), xfer=dict(enabled=True, keyed=True))
    return dict(ws01=work, ws02=comm)


def query(binary, root, ws_id, expected, code=0):
    before = snapshot(root)
    p = subprocess.run([binary, "--offline-root", root, "--", "status", ws_id], cwd=binary.parent,
                       stdin=subprocess.DEVNULL, capture_output=True, timeout=15)
    check(snapshot(root) == before, (ws_id, "query changed a file or directory"))
    check(p.returncode == code and not p.stderr and len(p.stdout.splitlines()) == 1, (ws_id, p.returncode))
    result = json.loads(p.stdout)
    if code:
        check(result.get("ok") is False and result.get("code") == code
              and set(result) == {"ok", "code", "step", "message"}, (ws_id, "unexpected error envelope"))
        return
    check(json.dumps(result, sort_keys=True) == json.dumps(dict(ok=True, data=expected), sort_keys=True),
          (ws_id, "unexpected projection", result, expected))


def local_cases(binary, project):
    root = binary.parent / "samples"
    rows = records()
    for n, state in [(3, "stopped"), (4, "failed"), (5, "destroyed"), (8, "running")]:
        rows[f"ws0{n}"] = dict(port=6767+n, state=state, createdAt=STAMP, updatedAt=STAMP)
    rows["ws04"]["failedStep"] = "环境安装"
    inventory = dict(version=1, workspaces=rows)
    write(root, STATE, inventory)
    samples = {}
    for ws_id in rows:
        base = f"/sys/fs/cgroup/{ws_id}.slice/"
        # Use valid prefixes with untrusted trailing bytes to check the original
        # 64-/512-byte bounds, plus a visibly invalid pressure value for ws08.
        samples[base + "memory.current"] = b"5242881".ljust(64) + b"ignored"
        samples[base + "memory.high"] = b"max\n" if ws_id == "ws02" else b"4194304\n"
        pressure = b"101.00" if ws_id == "ws08" else b"2.75"
        samples[base + "memory.pressure"] = b"some\nfull avg10=0.10 avg60=1.25 avg300=" + pressure + b" total=30\n"
    for name, data in samples.items():
        write(root, name.lstrip("/"), data)
    for ws_id, row in rows.items():
        query(binary, root, ws_id, project(ws_id, row, samples))
    query(binary, root, "ws07", None, 7)
    write(root, STATE, b'{"version":1,"workspaces":')
    query(binary, root, "ws01", None, 6)
    write(root, STATE, inventory)
    query(binary, root, "ws01", project("ws01", rows["ws01"], samples))
    return len(rows) + 3


def roundtrip(binary, station, project):
    work = binary.parent

    def transfer(action, source, destination):
        p = subprocess.run([station, "-offline-host-" + action, source, destination], cwd=work,
                           stdin=subprocess.DEVNULL, capture_output=True, timeout=30)
        check(not p.returncode and not p.stderr and len(p.stdout.splitlines()) == 1, (action, p.returncode))
        info = json.loads(p.stdout)
        check(info["work"] == "ws01" and info["comm"] == "ws02" and info["routes"] == 1
              and not info["history"] and info["files"] > 0, info)
        return info["files"]

    source, store, exported = work / "source", work / "stored", work / "exported"
    rows = records()
    write(source, STATE, dict(version=1, workspaces=rows))
    write(source, "etc/workspace-mgr/limits.conf", b"COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=3\n")
    control = "etc/workspace-mgr/wxbridge/ws02/"
    write(source, control + "contacts.json", dict(contacts=[dict(name=rows["ws02"]["contact"], agent="claude")]))
    write(source, control + "target-home", b"/home/lab_work\n")
    expected = {ws_id: project(ws_id, row, {}) for ws_id, row in rows.items()}
    for ws_id, value in expected.items():
        query(binary, source, ws_id, value)
    imported = transfer("import", source, store)
    count = transfer("export", store, exported)
    before = snapshot(exported)
    index = (exported / "study/host.json").read_bytes()
    check(index and sum(data is not None for _, data in before.values()) == count, "missing snapshot files")
    for ws_id, value in expected.items():
        query(binary, exported, ws_id, value)
    reimported = transfer("import", exported, work / "again")
    check(count == reimported and snapshot(exported) == before
          and (exported / "study/host.json").read_bytes() == index, "indexed export changed")
    return dict(imported=imported, exported=count, reimported=reimported, index_unchanged=True)


def exercise(with_station=False):
    project = reference()
    with tempfile.TemporaryDirectory(prefix="workspace-status-") as tmp:
        work = Path(tmp).resolve()
        env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
                   GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
                   GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
        for key in ("GOOS", "GOARCH"):
            env.pop(key, None)

        def build(name):
            binary = work / (name + (".exe" if os.name == "nt" else ""))
            subprocess.run(["go", "build", "-o", binary, "./cmd/" + name], cwd=ROOT, env=env, check=True)
            return binary

        binary = build("workspace-ctl")
        report = dict(scope=SCOPE, queries=local_cases(binary, project), rejected=2, read_only=True)
        if with_station:
            report["roundtrip"] = roundtrip(binary, build("station"), project)
            report["queries"] += 4
    return report


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    parser.add_argument("--roundtrip", action="store_true", help="also import and export a synthetic two-zone copy")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise(args.roundtrip)
    print(json.dumps(result) if args.json else f"工作区记录对照通过，{result['queries']} 次查询均未改写目录。")
