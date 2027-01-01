"""Compare saved component choices against archived components.run on synthetic records."""

import argparse
from contextlib import nullcontext
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from types import SimpleNamespace

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from workspace_compute_status_compare import ROOT, check, selected, snapshot
from workspace_record_status_compare import STATE, query, records, reference as status_reference, write


class Rejected(Exception):
    pass


def reference():
    # selected verifies archive hashes and exposes only explicit dependencies.
    # The unused derive_for result is a placeholder. No service functions,
    # account resolver, filesystem runner or network primitives are installed.
    state = selected("state.py", "_components COMPONENTS _COMPONENTS_BEFORE_WXBRIDGE")
    lifecycle = selected("lifecycle.py", "_has_desktop component_on")
    errors = selected("errors.py", "PRECONDITION NOT_FOUND")
    run = selected("components.py", "_ALLOWED run", errors=errors, CtlError=Rejected,
                   _has_desktop=lifecycle._has_desktop, component_on=lifecycle.component_on,
                   derive_for=lambda ctx, ws_id: None).run

    def saved(rows, ws_id, component):
        check(component in ("desktop", "rdp", "files") and
              rows.get(ws_id, {}).get("state") in (None, "stopped", "failed"), "unexpected reference branch")

        def save(key, name, on):
            # In-memory substitute for the original store transaction.
            row = rows[key]
            row["components"] = dict(state._components(row), **{name: on})
            return row

        store = SimpleNamespace(get=rows.get, id_lock=lambda key: nullcontext(), set_component=save)
        cmd = SimpleNamespace(ws_id=ws_id, component=component, option="on")
        try:
            return dict(ok=True, data=run(cmd, SimpleNamespace(store=store)))
        except Rejected as exc:
            code, step, message = exc.args
            return dict(ok=False, code=code, step=step, message=message)

    return saved


def compare(binary, station=None):
    expected, project = reference(), status_reference()
    root = binary.parent / "source"
    rows = records()
    rows["ws01"].update(state="stopped", components=dict(desktop=False, rdp=False, files=False))
    rows["ws02"].update(state="failed", failedStep="环境安装",
                        components=dict(desktop=False, rdp=False, files=False, wxbridge=True))
    write(root, STATE, dict(version=1, workspaces=rows))
    write(root, "etc/workspace-mgr/limits.conf", b"COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=3\n")
    control = "etc/workspace-mgr/wxbridge/ws02/"
    write(root, control + "contacts.json", dict(contacts=[dict(name=rows["ws02"]["contact"], agent="claude")]))
    write(root, control + "target-home", b"/home/lab_work\n")
    report = dict(archived_cases=0, saved=0, rejected=0, queries=0, station_calls=0)

    def invoke(path, ws_id, component, option="on", blocked=0):
        before = snapshot(path)
        wanted = None if blocked else expected(rows, ws_id, component)
        code = blocked or wanted.get("code", 0)
        args = [binary, "--offline-root", path, "--", "set-component", ws_id, component, option]
        p = subprocess.run(args, cwd=binary.parent, stdin=subprocess.DEVNULL, capture_output=True, timeout=15)
        check(p.returncode == code and not p.stderr and len(p.stdout.splitlines()) == 1, (args[-3:], p.returncode))
        result = json.loads(p.stdout)
        if blocked:
            check(result.get("ok") is False and result.get("code") == blocked, result)
        else:
            check(json.dumps(result, sort_keys=True) == json.dumps(wanted, sort_keys=True), (result, wanted))
            report["archived_cases"] += 1
        after = snapshot(path)
        # Taking the writer lock can update the state directory timestamp.
        for sample in (before, after):
            sample.pop(Path(STATE).parent)
            if not code:
                sample.pop(Path(STATE))
        check(before == after, "unexpected changes outside the selected record")
        if code:
            report["rejected"] += 1
        else:
            check(result["data"]["applied"] is False, result)
            report["saved"] += 1

    def verify(path):
        for key, row in rows.items():
            query(binary, path, key, project(key, row, {}))
            report["queries"] += 1

    for key, name in (("ws03", "files"), ("ws02", "desktop"), ("ws02", "rdp"), ("ws01", "rdp"),
                      ("ws01", "desktop"), ("ws01", "rdp"), ("ws01", "files"), ("ws02", "files"),
                      ("ws02", "files")):
        invoke(root, key, name)
    for name in ("desktop", "rdp", "files"):
        invoke(root, "ws01", name, "off", blocked=2)
    verify(root)
    if station is None:
        return report

    def transfer(action, source, destination):
        p = subprocess.run([station, "-offline-host-" + action, source, destination], cwd=binary.parent,
                           stdin=subprocess.DEVNULL, capture_output=True, timeout=30)
        check(not p.returncode and not p.stderr and len(p.stdout.splitlines()) == 1, (action, p.returncode))
        info = json.loads(p.stdout)
        check(info["work"] == "ws01" and info["comm"] == "ws02" and info["routes"] == 1
              and not info["history"] and info["files"] > 0, info)
        report["station_calls"] += 1
        return info["files"]

    counts = []
    for step in ("one", "two"):
        store, exported = binary.parent / ("store-" + step), binary.parent / ("export-" + step)
        counts.append(transfer("import", root, store))
        counts.append(transfer("export", store, exported))
        before = snapshot(exported)
        check(Path("study/host.json") in before, "missing export index")
        verify(exported)
        invoke(exported, "ws01", "desktop", blocked=3)
        check(before == snapshot(exported), "indexed export changed")
        root = exported
    check(counts[1] == counts[2] == counts[3], counts)
    report.update(roundtrip_files=counts, index_unchanged=True)
    return report


def exercise(roundtrip=False):
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="workspace-components-") as tmp:
        def build(name):
            binary = Path(tmp).resolve() / (name + (".exe" if os.name == "nt" else ""))
            subprocess.run(["go", "build", "-o", binary, "./cmd/" + name], cwd=ROOT, env=env, check=True)
            return binary

        return compare(build("workspace-ctl"), build("station") if roundtrip else None)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    parser.add_argument("--roundtrip", action="store_true", help="reopen the synthetic host copy twice with station")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise(args.roundtrip)
    print(json.dumps(result) if args.json else f"离线组件选择对照通过，原版分支共 {result['archived_cases']} 项。")
