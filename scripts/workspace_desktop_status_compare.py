"""Compare static desktop choices and unit samples with archived Python."""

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
from workspace_file_unit_compare import UNITS, reference as unit_reference
from workspace_files_list_compare import reference as files_reference
from workspace_record_status_compare import SCOPE, STATE, query, records, reference as record_reference, write


def reference():
    cfg = selected("config.py", "IDS USER_NAME_RE USER_LIKE_ID_RE RESERVED_USERS RDP_PORT_BASE NOVNC_PORT_BASE "
                   "ETC_DIR RDP_DIR_NAME RDP_DIR FILES_USER_SUFFIX FILES_HOME_DIR SSH_DIR EGRESS_USER_SUFFIX "
                   "EGRESS_DIR MIHOMO_USER_SUFFIX MIHOMO_PORT_BASE IDENTITY_DIR SYSTEMD_DIR RDP_NS_PORT",
                   tuple=tuple, range=range, frozenset=frozenset, re=re)
    state = selected("state.py", "valid_user derive _components COMPONENTS _COMPONENTS_BEFORE_WXBRIDGE", config=cfg)
    # No runner, filesystem or socket API is available to the extracted code.
    # Both live observations return empty values and have no part in the comparison.
    lifecycle = selected("lifecycle.py", "_has_desktop component_on _is_simple_running _desktop_status _novnc_status",
                         config=cfg, systemctl_show=lambda runner, name: {}, _listen_strings=lambda *a, **kw: [])
    check(cfg.SYSTEMD_DIR == "/" + UNITS, "unexpected unit directory")

    def project(ws_id, row, sample):
        info = state.derive(ws_id, row.get("user"))
        visits = []

        def regular(path):
            visits.append(path)
            entry = sample.get(Path(path[1:]))
            return entry is not None and entry[1] is not None

        ctx = SimpleNamespace(files=SimpleNamespace(is_regular_file=regular), runner=None)
        rec = dict(row, components=state._components(row))
        result = lifecycle._desktop_status(ctx, rec, info)
        keys = ("desktopUnit", "xrdpUnit", "rdpUnit", "novncUnit")
        wanted = [cfg.SYSTEMD_DIR + "/" + info[k] for k in keys] if result["installed"] else []
        check(visits == wanted, (ws_id, "unexpected unit selectors"))
        return dict(installed=result["installed"], on=result["on"], rdpOn=result["rdpOn"],
                    units=[dict(name=u["name"], present=u["present"]) for u in result["units"]],
                    novnc=dict(deployed=result["novnc"]["deployed"]))

    return project


def compare(binary):
    root = binary.parent / "copy"
    desktop, record = reference(), record_reference()
    files, unit = files_reference(), unit_reference()
    rows = records()
    rows["ws01"].update(id="ws02", units={"desktop": "ws02-desktop.service"})
    paired, compatibility = [], []

    def run(case, ws_id, with_desktop):
        write(root, STATE, dict(version=1, workspaces=rows))
        sample = snapshot(root)
        row = rows[ws_id]
        expected = record(ws_id, row, {})
        if Path(UNITS) in sample:
            channel = next(w["files"] for w in files(rows)["workspaces"] if w["id"] == ws_id)
            channel["unit"]["present"] = unit(channel["unit"]["name"], sample)
            expected["files"] = {k: channel[k] for k in ("unit", "port", "syncDir")}
        static = desktop(ws_id, row, sample)
        if with_desktop:
            expected["desktop"] = static
            paired.append(case)
        else:
            check(not static["novnc"]["deployed"] and not any(u["present"] for u in static["units"]), case)
            compatibility.append(case)
        query(binary, root, ws_id, expected)

    run("no_directory", "ws01", False)
    write(root, UNITS + "/ws01-files.service", b"")
    run("files_only", "ws01", False)
    write(root, UNITS + "/ws02-novnc.service", b"\xff\x00")
    run("other_id", "ws01", False)
    run("before_setup", "ws02", False)
    rows["ws02"]["setupVersion"] = 1
    run("comm_defaults_novnc_only", "ws02", True)
    write(root, UNITS + "/ws01-desktop.service", b"")
    run("desktop_only", "ws01", True)
    write(root, UNITS + "/ws01-xrdp.service", b"inert")
    write(root, UNITS + "/ws01-rdp.service", b"\x00")
    rows["ws01"].update(setupVersion=2, state="stopped")
    rows["ws01"]["components"]["desktop"] = True
    run("before_novnc", "ws01", True)
    (root / UNITS / "ws01-novnc.service").mkdir()
    run("novnc_is_directory", "ws01", True)
    (root / UNITS / "ws01-novnc.service").rmdir()
    write(root, UNITS + "/ws01-novnc.service", b"")
    rows["ws01"]["state"] = "running"
    for on in (False, True):
        for rdp in (False, True):
            rows["ws01"]["components"].update(desktop=on, rdp=rdp)
            run(f"desktop_{int(on)}_rdp_{int(rdp)}", "ws01", True)
    rows["ws02"].update(state="failed", failedStep="环境安装")
    run("failed_comm", "ws02", True)
    return dict(scope=SCOPE, queries=len(paired) + len(compatibility), paired=paired,
                compatibility=compatibility, read_only=True)


def exercise():
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="desktop-status-") as tmp:
        binary = Path(tmp).resolve() / ("workspace-ctl.exe" if os.name == "nt" else "workspace-ctl")
        subprocess.run(["go", "build", "-o", binary, "./cmd/workspace-ctl"], cwd=ROOT, env=env,
                       stdin=subprocess.DEVNULL, check=True)
        return compare(binary)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise()
    print(json.dumps(result) if args.json else
          f"桌面状态对照通过。原文静态字段 {len(result['paired'])} 组，旧输出 {len(result['compatibility'])} 组，均未改写副本。")
