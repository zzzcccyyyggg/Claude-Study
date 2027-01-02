"""Compare static desktop choices and unit samples with archived Python."""

import argparse
import json
import os
from pathlib import Path
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from workspace_compute_status_compare import check, snapshot
from workspace_file_unit_compare import (UNITS, build_and_compare, core_reference,
                                         desktop_reference as reference, reference as unit_reference)
from workspace_files_list_compare import reference as files_reference
from workspace_record_status_compare import SCOPE, STATE, query, records, reference as record_reference, write


def compare(binary):
    root = binary.parent / "copy"
    desktop, record = reference(), record_reference()
    files, unit = files_reference(), unit_reference()
    core = core_reference()
    rows = records()
    rows["ws01"].update(id="ws02", units={"desktop": "ws02-desktop.service"})
    paired, compatibility = [], []
    zero_units, before_setup, shared = [], [], []
    directory = root / UNITS

    def run(case, ws_id, *, ambiguous=False):
        write(root, STATE, dict(version=1, workspaces=rows))
        sample = snapshot(root)
        row = rows[ws_id]
        expected = record(ws_id, row, {})
        unit_dir = sample.get(Path(UNITS))
        if unit_dir is not None and unit_dir[1] is None:
            expected["units"] = core(ws_id, rows, sample)
            check(not any(u["present"] for u in expected["units"]), "desktop unit counted as a core unit")
            channel = next(w["files"] for w in files(rows)["workspaces"] if w["id"] == ws_id)
            channel["unit"]["present"] = unit(channel["unit"]["name"], sample)
            expected["files"] = {k: channel[k] for k in ("unit", "port", "syncDir")}
            static = desktop(ws_id, row, sample)
            any_unit = static["novnc"]["deployed"] or any(u["present"] for u in static["units"])
            if ambiguous:
                # A shared file would count as present in the archived selector.
                # The offline reader must leave this section unknown.
                check(static["installed"] and any_unit, case)
                shared.append(case)
            else:
                expected["desktop"] = static
                paired.append(case)
                if not static["installed"]:
                    check(static == dict(installed=False, on=False, rdpOn=False, units=[],
                                         novnc=dict(deployed=False)), case)
                    before_setup.append(case)
                elif not any_unit:
                    check(len(static["units"]) == 3, case)
                    zero_units.append(case)
        else:
            compatibility.append(case)
        query(binary, root, ws_id, expected)

    run("no_directory", "ws01")
    run("old_backup_no_directory", "ws02")
    write(root, UNITS, b"inert")
    run("not_a_directory", "ws01")
    directory.unlink()
    directory.mkdir()
    run("old_backup_empty", "ws02")
    for on in (False, True):
        for rdp in (False, True):
            rows["ws01"]["components"].update(desktop=on, rdp=rdp)
            run(f"empty_desktop_{int(on)}_rdp_{int(rdp)}", "ws01")
    rows["ws01"]["components"].update(desktop=False, rdp=True)
    write(root, UNITS + "/ws01-files.service", b"")
    run("files_only", "ws01")
    write(root, UNITS + "/ws02-novnc.service", b"\xff\x00")
    run("other_id", "ws01")
    run("before_setup", "ws02")
    rows["ws02"]["setupVersion"] = 0
    alias = root / "second-link"
    os.link(directory / "ws02-novnc.service", alias)
    run("zero_ignores_shared_novnc", "ws02")
    rows["ws02"]["setupVersion"] = 1
    run("after_setup_shared_novnc", "ws02", ambiguous=True)
    alias.unlink()
    run("comm_defaults_novnc_only", "ws02")
    write(root, UNITS + "/ws01-desktop.service", b"")
    run("desktop_only", "ws01")
    write(root, UNITS + "/ws01-xrdp.service", b"inert")
    write(root, UNITS + "/ws01-rdp.service", b"\x00")
    rows["ws01"].update(setupVersion=2, state="stopped")
    rows["ws01"]["components"]["desktop"] = True
    run("before_novnc", "ws01")
    (root / UNITS / "ws01-novnc.service").mkdir()
    run("novnc_is_directory", "ws01")
    (root / UNITS / "ws01-novnc.service").rmdir()
    write(root, UNITS + "/ws01-novnc.service", b"")
    rows["ws01"]["state"] = "running"
    for on in (False, True):
        for rdp in (False, True):
            rows["ws01"]["components"].update(desktop=on, rdp=rdp)
            run(f"desktop_{int(on)}_rdp_{int(rdp)}", "ws01")
    rows["ws02"].update(state="failed", failedStep="环境安装")
    run("failed_comm", "ws02")
    (directory / "ws02-novnc.service").unlink()
    write(root, "study/host.json", b"index sentinel")
    write(root, "study/session.bin", b"history sentinel")
    run("indexed_failed_comm", "ws02")
    run("indexed_reopen", "ws02")
    return dict(scope=SCOPE, queries=len(paired) + len(compatibility) + len(shared),
                paired=paired, zero_units=zero_units, before_setup=before_setup,
                compatibility=compatibility, shared=shared, read_only=True)


def exercise():
    return build_and_compare(compare, "desktop-status-")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise()
    print(json.dumps(result) if args.json else
          f"桌面状态对照通过。原文静态字段 {len(result['paired'])} 组，旧输出 {len(result['compatibility'])} 组，"
          f"共享文件保护 {len(result['shared'])} 组，均未改写副本。")
