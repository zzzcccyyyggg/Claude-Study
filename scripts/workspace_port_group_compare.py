"""Compare copied manager port groups with archived CLI and configuration rules.

Only hash-checked constants and pure argument, group and capacity readers
run from the archive. No deployment entry point or external service runs.
"""

import argparse
import ast
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
from types import SimpleNamespace

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from workspace_compute_status_compare import LIMITS, ROOT, SOURCE, check, selected, snapshot
from workspace_host_status_compare import reference as host_reference
from workspace_record_status_compare import STATE, records, reference as record_reference, write


CONFIG = "opt/workspace-mgr/config.json"
MODE = "etc/workspace-mgr/wxbridge/ws02/mode.json"
HIDDEN = "UNRELATED_SYNTHETIC_VALUE"
BAD = dict(ok=False, code=3, step="端口组", message="端口组配置无效")


class ConfigError(Exception):
    pass


def reference():
    # Verify cli.py via the archive manifest before inspecting its dispatch
    # order. Never compile or invoke main, its handlers or its log writer.
    selected("cli.py", "STDIN_WAIT_SECONDS")
    module = ast.parse((SOURCE / "cli.py").read_bytes())
    main, = [n for n in module.body if isinstance(n, ast.FunctionDef) and n.name == "main"]
    calls = {ast.unparse(n.func): n.lineno for n in ast.walk(main) if isinstance(n, ast.Call)}
    check(calls["parse_args"] < calls["portgroup.apply"] < calls["HANDLERS.get"] < calls["handler"],
          "original CLI ordering changed")
    cfg = selected("config.py", "MGR_CONFIG_FILE PORT_GROUPS")
    check(cfg.MGR_CONFIG_FILE == "/" + CONFIG, "manager config location changed")
    codes = selected("errors.py", "USAGE PRECONDITION")
    groups = selected("portgroup.py", "_BAD read_group", config=cfg, errors=codes, CtlError=ConfigError,
                      json=SimpleNamespace(loads=json.loads))
    validate = selected("validate.py", "ID_RE NO_ARG ID_ONLY COMPONENT_NAMES COMPONENT_SWITCHES "
                        "WXBRIDGE_MODES COMPUTE_ACTIONS parse_args parse_id", re=re, UsageError=ValueError,
                        Command=lambda name, ws_id=None, **kwargs: name)
    host, record = host_reference(), record_reference()

    def project(argv, raw, rows, limits):
        try:
            command = validate.parse_args(argv)
        except ValueError as exc:
            return dict(ok=False, code=codes.USAGE, step="参数校验", message=str(exc))
        sample = {cfg.MGR_CONFIG_FILE: None if raw is None else raw.decode("utf-8")}
        try:
            group = groups.read_group(SimpleNamespace(read_text=sample.__getitem__))
        except ConfigError as exc:
            code, step, message = exc.args
            return dict(ok=False, code=code, step=step, message=message)
        if command == "host-status":
            return dict(ok=True, data=host(rows, limits, group, b"", None))
        check(command == "status", "unexpected successful reference command")
        return dict(ok=True, data=record(argv[1], rows[argv[1]], {}))

    return project


def compare(binary, station=None):
    work = binary.parent
    expected = reference()
    report = dict(commands=0, archived_success=0, archived_errors=0, offline_checks=0, station_calls=0)

    def call(root, command, *, local=None, writable=False):
        argv = command.split()
        before = snapshot(root)
        if local is None:
            raw = before.get(Path(CONFIG), (None, None))[1]
            rows = json.loads(before[Path(STATE)][1])["workspaces"]
            wanted = expected(argv, raw, rows, before[Path(LIMITS)][1])
        else:
            wanted = local
        result = subprocess.run([binary, "--offline-root", root, "--", *argv], cwd=work,
                                stdin=subprocess.DEVNULL, capture_output=True, timeout=15)
        check(result.returncode == wanted.get("code", 0) and not result.stderr
              and len(result.stdout.splitlines()) == 1 and HIDDEN.encode() not in result.stdout,
              (command, "exit status or envelope", result.returncode))
        doc = json.loads(result.stdout)
        check(json.dumps(doc, sort_keys=True) == json.dumps(wanted, sort_keys=True),
              (command, "response differs from expected record"))
        if not writable:
            check(snapshot(root) == before, (command, "copy or timestamps changed"))
        report["commands"] += 1
        key = "offline_checks" if local is not None else "archived_success" if wanted["ok"] else "archived_errors"
        report[key] += 1
        return doc

    root = work / "copy"
    write(root, STATE, dict(version=1, workspaces={}))
    write(root, LIMITS, b"RESERVED_PORTS=6775,6768\n")
    call(root, "host-status")  # no file, no inventory, group zero
    for raw in ({}, {"portgroup": 2}, {"other": HIDDEN, "nested": {"portGroup": 2}}):
        write(root, CONFIG, raw)
        call(root, "host-status")
    for group in range(4):
        first = 6768 + group * 1000
        write(root, CONFIG, dict(portGroup=group, marker=HIDDEN))
        write(root, STATE, dict(version=1, workspaces={}))
        write(root, LIMITS, f"RESERVED_PORTS={first+7}, {first}\r\nRESERVED_PORTS={first}\n".encode())
        call(root, "host-status")
        # A whole previous group can remain recorded until migration.
        write(root, STATE, dict(version=1, workspaces=records()))
        call(root, "host-status")
        call(root, "status ws01")
        write(root, LIMITS, f"RESERVED_PORTS={first},{first+8}\n".encode())
        call(root, "host-status")

    for raw in (b"", b"{", b"[]", b"null", b"{}{}", b"42",
                *(json.dumps(dict(other=HIDDEN, portGroup=v)).encode()
                  for v in (None, "2", -1, 4, 0.0, 2.5, [], {}, True, False))):
        write(root, CONFIG, raw)
        check(call(root, "host-status") == BAD, "unexpected diagnostic")
    for command in (
        "files-list", "status ws01", "wxbridge-status ws02", "compute status ws01",
        "set-contacts ws02", "compute set ws01", "compute stations ws01", "set-resources ws01",
        "set-component ws02 wxbridge off", "set-component ws01 desktop on", "wxbridge-mode ws02 manual",
        "fw-compat", "status ws00", "files-list ws01", "compute status", "wxbridge-mode ws02 bad",
    ):
        call(root, command)
    for raw in (b'{"portGroup":0,"portGroup":1}', b"\xff", b"{}" + b" " * (1 << 20)):
        write(root, CONFIG, raw)
        call(root, "wxbridge-mode ws02 manual", local=BAD)
    check(not (root / MODE).exists(), "invalid config left a mode request")

    write(root, CONFIG, dict(portGroup=0, other=HIDDEN))
    original = snapshot(root)
    call(root, "wxbridge-mode ws02 manual", local=dict(ok=True, data=dict(id="ws02", mode="manual")), writable=True)
    mode = json.loads((root / MODE).read_bytes())
    check(set(mode) == {"mode", "seq"} and mode["mode"] == "manual" and type(mode["seq"]) is int
          and mode["seq"] > 0 and all(snapshot(root)[Path(name)] == original[Path(name)]
                                     for name in (STATE, CONFIG, LIMITS)), "mode recovery changed the inputs")
    if station:
        indexed(station, work, call, report, expected)
    check(report["commands"] == sum(report[k] for k in ("archived_success", "archived_errors", "offline_checks")),
          "incorrect comparison totals")
    return report


def indexed(station, work, call, report, expected):
    def run(*args, event=None):
        data = b"" if event is None else json.dumps(event).encode() + b"\n"
        proc = subprocess.run([station, *args], cwd=work, input=data, capture_output=True, timeout=30)
        check(not proc.returncode and not proc.stderr and len(proc.stdout.splitlines()) == 1, args[0])
        report["station_calls"] += 1
        return json.loads(proc.stdout)

    store, original, overlay, again = (work / name for name in ("empty-store", "export", "overlay", "again"))
    event = dict(op="admin", admin=dict(argv=["port-group"], payload=dict(portGroup=2, reservedPorts=[8768, 8775])))
    reply = run("-offline-zones-empty-store", store, event=event)
    check(reply["ok"] and reply["data"]["group"] == 2, "station fixture")
    exported = run("-offline-host-export", store, original)
    before = snapshot(original)
    check(not exported["history"] and Path(CONFIG) not in before
          and json.loads(before[Path("study/host.json")][1])["empty_port_group"] == 2, "unexpected indexed fixture")
    # A station export doesn't carry a manager file. Its explicit index
    # fallback is local compatibility, outside the deployment's read_group.
    wanted = expected(["host-status"], b'{"portGroup":2}', {}, before[Path(LIMITS)][1])
    call(original, "host-status", local=wanted)
    shutil.copytree(original, overlay)
    write(overlay, CONFIG, dict(portGroup=2, other=HIDDEN))
    call(overlay, "host-status")
    write(overlay, CONFIG, dict(portGroup=0))
    call(overlay, "host-status", local=BAD)
    loaded = run("-offline-host-import", original, again)
    check(loaded["files"] == exported["files"] and snapshot(original) == before, "changed station export")
    admin = run("-offline-zones-store", again, event=dict(op="admin", admin=dict(argv=["host-status"])))
    check(admin["ok"] and admin["data"]["capacity"]["reservedPorts"] == [8768, 8775], "lost indexed group")


def exercise(roundtrip=False):
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="workspace-group-") as tmp:
        def build(name):
            binary = Path(tmp).resolve() / (name + (".exe" if os.name == "nt" else ""))
            subprocess.run(["go", "build", "-o", binary, "./cmd/" + name], cwd=ROOT, env=env, check=True)
            return binary

        return compare(build("workspace-ctl"), build("station") if roundtrip else None)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    parser.add_argument("--roundtrip", action="store_true", help="also reopen an indexed station export")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise(args.roundtrip)
    print(json.dumps(result) if args.json else
          f"端口组对照通过，{result['commands']} 次副本命令，其中原文成功 {result['archived_success']} 次、"
          f"原文报错 {result['archived_errors']} 次、离线边界 {result['offline_checks']} 次，"
          f"另有 {result['station_calls']} 次站端调用。")
