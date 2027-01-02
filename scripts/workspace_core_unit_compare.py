"""Compare the core unit rows of offline status with the archived static selectors."""

import argparse
from collections import Counter
import json
import os
from pathlib import Path
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from workspace_compute_status_compare import check, snapshot
from workspace_file_unit_compare import UNITS, build_and_compare, core_reference, desktop_reference, reference as file_reference
from workspace_record_status_compare import SCOPE, STAMP, STATE, query, records, reference as record_reference, write


def compare(binary):
    root = binary.parent / "copy"
    directory = root / UNITS
    core, record, file_present = core_reference(), record_reference(), file_reference()
    desktop = desktop_reference()
    rows = records()
    rows["ws01"].update(state="failed", failedStep="工作区服务", id="ws08",
                        units=["ws02.service", "lab_work.service", "untrusted.service"])
    for n, state in enumerate(("stopped", "allocating", "provisioning", "destroying", "destroyed", "running"), 3):
        rows[f"ws0{n}"] = dict(state=state, port=6767+n, createdAt=STAMP, updatedAt=STAMP)
    rows["ws07"]["homeKept"] = True
    write(root, STATE, dict(version=1, workspaces=rows))
    count, cases = Counter(), []

    def run(case, ws_id, mask=None, shared=None):
        sample = snapshot(root)
        expected = record(ws_id, rows[ws_id], {})
        if mask is None:
            # No usable sample directory. Missing information is not false.
            check(Path(UNITS) not in sample or sample[Path(UNITS)][1] is not None, case)
            count["no_directory"] += 1
        else:
            observed = core(ws_id, rows, sample)
            check([u["present"] for u in observed] == [bool(mask & (1 << i)) for i in range(3)], case)
            for i, unit in enumerate(observed):
                if i == shared:
                    # This is an intentional offline restriction. The original
                    # is_regular_file predicate does not reject hard links.
                    check(unit.pop("present"), "shared file was not a regular sample")
                    count["unknown"] += 1
                else:
                    count["present" if unit["present"] else "absent"] += 1
            expected["units"] = observed
            expected["desktop"] = desktop(ws_id, rows[ws_id], sample)
            name = ws_id + "-files.service"
            expected["files"] = dict(unit=dict(name=name, present=file_present(name, sample)),
                                     port=2222, syncDir="data")
        # Exact JSON and a before/after tree snapshot, including directory mtimes.
        query(binary, root, ws_id, expected)
        cases.append(case)

    run("no_directory", "ws01")
    write(root, UNITS, b"inert")
    run("not_a_directory", "ws01")
    directory.unlink()
    directory.mkdir()
    run("empty_directory", "ws01", 0)
    for name in ("ws02.service", "ws01-files.service", "ws01.slice", "ws01-setup.service", "lab_work.service"):
        write(directory, name, b"other")
    run("comm_main_only", "ws02", 2)
    run("old_record", "ws03", 0)
    for n, mask in ((4, 1), (5, 3), (6, 4), (7, 2), (8, 7)):
        ws_id = f"ws0{n}"
        for i, suffix in enumerate(("-net.service", ".service", "-proxy.service")):
            if mask & (1 << i):
                write(directory, ws_id + suffix, b"inert")
        run(rows[ws_id]["state"], ws_id, mask)

    names = ("ws01-net.service", "ws01.service", "ws01-proxy.service")
    bodies = (b"", b"\xff\x00inert", b"sample\n" * 24000)
    for mask in range(8):
        for i, name in enumerate(names):
            if mask & (1 << i):
                write(directory, name, bodies[i])
            else:
                (directory / name).unlink(missing_ok=True)
        run(f"failed_{mask:03b}", "ws01", mask)
    main = directory / names[1]
    main.unlink()
    main.mkdir()
    run("non_regular_main", "ws01", 5)
    main.rmdir()
    main.write_bytes(bodies[1])
    alias = root / "second-link"
    os.link(main, alias)
    run("shared_main", "ws01", 7, shared=1)
    alias.unlink()
    write(root, "study/host.json", b"index sentinel")
    write(root, "study/session.bin", b"history sentinel")
    run("restored_with_markers", "ws01", 7)
    run("other_id_unchanged", "ws02", 2)
    return dict(scope=SCOPE, queries=len(cases), original_flags=count["present"] + count["absent"],
                **count, read_only=True, cases=cases)


def exercise():
    return build_and_compare(compare, "core-unit-")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise()
    print(json.dumps(result) if args.json else
          f"核心单元对照通过。状态查询 {result['queries']} 次，直接核对原版文件标记 {result['original_flags']} 项，副本未改写。")
