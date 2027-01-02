"""Run the offline Linux labs and print one machine-readable acceptance report.

The individual scripts own the fixtures, build flags, guest isolation and
operation-specific assertions. This entry point rejects a skip, an incomplete
report, a failed child or a different build of the same program across labs.
"""

from __future__ import annotations

import argparse
from concurrent.futures import ThreadPoolExecutor
import json
from pathlib import Path
import re
import subprocess
import sys
import time

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from pc_agent_qemu_smoke import CHECKS as AGENT_CHECKS
from pc_keep_qemu_smoke import verify_report as verify_keep
from qemu_lab import ROOT, find_runtime
from station_guest_tests import REQUIRED as STATION_TESTS
from wechat_session_enospc import verify as verify_enospc


COMPARE = {
    "client": "pc_source_compare.py",
    "vm-cli": "pc_vm_compare.py",
    "route": "pc_routing_compare.py",
    "tools": "pc_toolchain_compare.py",
}
LABS = {
    **COMPARE,
    "workspace": "workspace_qemu_smoke.py",
    "pc-tests": "pc_guest_tests.py",
    "vm-tests": "vm_guest_tests.py",
    "station-tests": "station_guest_tests.py",
    "wechat-enospc": "wechat_session_enospc.py",
    "sync": "pc_sync_qemu_smoke.py",
    "transfer": "pc_transfer_qemu_smoke.py",
    "agent": "pc_agent_qemu_smoke.py",
    "keep": "pc_keep_qemu_smoke.py",
}
STACK = {"compute-gate", "pc", "station", "vm-agent"}
PROGRAMS = {
    "workspace": {"station", "workspace-ctl", "wxbridge"},
    "wechat-enospc": {"station"},
    "agent": STACK | {"pc-agent"},
    "keep": STACK | {"pc-agent"},
    "sync": STACK,
    "transfer": STACK,
}
PACKAGES = {"pc", "gate", "pcagent", "station", "vmagent", "desktop"}


def require(ok, reason):
    if not ok:
        raise ValueError(reason)


def digest(value):
    require(isinstance(value, str) and re.fullmatch("[0-9a-f]{64}", value), "missing or invalid digest")
    return value


def count(value):
    require(type(value) is int and value > 0, "missing or invalid count")
    return value


def unique_fields(items):
    record = dict(items)
    require(len(items) == len(record), "duplicate result field")
    return record


def verify_host(name, line, cases):
    if name == "client":
        header = line.decode("utf-8") if isinstance(line, bytes) else line
        match = re.fullmatch(
            r"pc source comparison passed: (\d+) command cases, (\d+) fixed-task cases, "
            r"(\d+) retained JSON extensions, (\d+) station/job scenarios, (\d+) folder scenarios "
            r"\((\d+) total\)", header)
        require(match is not None, "missing client summary")
        *groups, total = map(int, match.groups())
        require(sum(groups) == total == cases, "client count mismatch")
        return
    header = json.loads(line, object_pairs_hook=unique_fields)
    groups = header["groups"]
    require(isinstance(groups, dict) and sum(map(count, groups.values())) == count(header["total"]) == cases,
            "host and guest case count mismatch")
    if name == "route":
        require(count(header["corrected_labels"]) == 2 and count(header["exact"]) + 2 == cases,
                "unexpected route corrections")
        differences = header["unexpected_differences"]
    else:
        differences = header["differences"]
    require(type(differences) is int and differences == 0, "unexpected host differences")


def read_result(name, raw):
    # Each comparison emits a host summary, then a compact guest result.
    # The remaining scripts write a single (usually multiline) JSON object.
    if name in COMPARE:
        lines = raw.strip().splitlines()
        require(len(lines) == 2, "expected one host summary and one guest result")
        raw = lines[-1]
    row = json.loads(raw, object_pairs_hook=unique_fields)
    require(isinstance(row, dict), "missing report")
    require(row.get("skipped") is False, "missing or skipped guest")
    for key in ("guest_exit", "qemu_exit"):
        require(type(row.get(key)) is int and row[key] == 0, "bad " + key)
    require(type(row.get("uid")) is int and row["uid"] == 1000, "unexpected user")
    if name in COMPARE:
        require(row.get("interfaces") == ["lo"], "unexpected guest interfaces")
        verify_host(name, lines[0], count(row["cases"]))
    else:
        require(row.get("no_nic") is True, "missing guest isolation")
    bins = row.get("binaries_sha256")
    require(isinstance(bins, dict) and set(bins) == PROGRAMS.get(name, set()), "unexpected program list")
    return dict(image_sha256=digest(row.get("image_sha256")),
                programs={k: digest(v) for k, v in bins.items()}, measurements=metrics(name, row))


def metrics(name, row):
    if name in COMPARE:
        return dict(cases=count(row["cases"]), tests=count(row["tests"]), sha256=digest(row["sha256"]))
    if name == "pc-tests":
        packages = row["packages"]
        require(set(packages) == PACKAGES and set(row["tests_sha256"]) == {p + ".test" for p in PACKAGES},
                "missing test package")
        require(all(type(v["skipped"]) is int and v["skipped"] == 0 for v in packages.values()), "some Go tests skipped")
        return dict(passed={p: count(v["passed"]) for p, v in packages.items()},
                    tests_sha256={p: digest(v) for p, v in row["tests_sha256"].items()})
    if name == "vm-tests":
        require(row["guard_links"] is True and row["skipped_tests"] == [], "incomplete VM tests")
        return dict(passed=count(row["passed"]), test_sha256=digest(row["test_sha256"]))
    if name in ("agent", "keep"):
        checks = row["checks"] if name == "keep" else {key: row[key] for key in AGENT_CHECKS}
        if name == "keep":
            require(checks == verify_keep(row), "inconsistent keeper measurements")
        require(row["gate_uid"] == 1001 and checks and all(v is True for v in checks.values()),
                "agent lifecycle checks failed")
        return dict(checks=sorted(checks))
    if name == "wechat-enospc":
        require(row.get("guest_ran") is True and count(row.get("enospc_count")) == 5,
                "missing ENOSPC experiments")
        try:
            verify_enospc(row, digest(row["binaries_sha256"]["station"]))
        except RuntimeError as exc:
            raise ValueError("invalid ENOSPC observation") from exc
        return dict(capacity=row["capacity"], requests=row["requests"], enospc_count=row["enospc_count"],
                    control_bytes=row["control_bytes"], marker_bytes=row["rows"][3]["saved_bytes"],
                    phases=[r["phase"] for r in row["rows"]])
    require(row["reference_match"] is True, "reference comparison failed")
    if name == "station-tests":
        size = count(row["test_count"])
        require(row["skipped_tests"] == [] and len(row["passed"]) == size == len(STATION_TESTS)
                and set(row["passed"]) == STATION_TESTS, "incomplete station test run")
        require(count(row["short_writes"]) == count(row["stored_rollbacks"]) == 4, "missing archive checks")
        return dict(tests=size, test_sha256=digest(row["test_sha256"]),
                    short_writes=row["short_writes"], stored_rollbacks=row["stored_rollbacks"])
    if name == "workspace":
        checks, tests = row["checks"], row["record_tests"]
        policy, limits = row["component_policy"], row["compute_limits"]
        require(tests["skipped"] == [] and policy["indexed"] is True and policy["paired"] is False,
                "workspace checks failed")
        require(limits["counts"] == [1, 0, 1, 0] and limits["restored_grant"] is False, "unexpected grants")
        bridge = row["bridge_tests"]
        require(len(set(bridge)) == len(bridge) >= 31 and "TestModeTreeLinuxLinksAndPipes" in bridge
                and "TestStoreSymlinks" in bridge and "TestStoreModeWriteRetry" in bridge
                and "TestStoreModePrivateRosterBoundary" in bridge
                and {"TestControlWatchTimeline", "TestControlWatchOwnership", "TestWatchLoopExplicit",
                     "TestWatchLoopReload", "TestWatchLoopInvalid", "TestWatchLoopProcessReopen",
                     "TestControlWatchReopenStore", "TestControlWatchRosterReversion", "TestWatchLoopStoreContention",
                     "TestWatchLoopMovedHome", "TestWatchLoopPartialRosterRecovery", "TestControlWatchPartialRoster",
                     "TestControlWatchTextBoundary", "TestControlWatchModeWriteRetry",
                     "TestControlWatchRosterReadFailure"}.issubset(bridge)
                and count(tests["passed"]) >= 97
                and len(tests["links"]) == len(set(tests["links"])) == 18
                and {"TestOfflineRootRecordStatusFactsLinks/hard-link", "TestOfflineRootRecordStatusFactsLinks/symbolic-links",
                     "TestOfflineRootPortGroupLinks/hard-link", "TestOfflineRootPortGroupLinks/symlinks",
                     "TestOfflineRootHostStatusCommLinks/hard-link", "TestOfflineRootHostStatusCommLinks/symlinks"}.issubset(tests["links"]), "incomplete Linux storage checks")
        handoff = row["watch_handoff"]
        expected = dict(watch=7, pause=7, status=1, applied=4, duplicate_ignored=True,
                        disabled_deferred=True, empty_deferred=True)
        require(checks == {"workspace-ctl":90, "station":15} and handoff == expected
                and all(type(handoff[k]) is type(v) for k, v in expected.items()), "watch handoff incomplete")
        return dict(ctl=count(checks["workspace-ctl"]), station=count(checks["station"]),
                    bridge_tests=len(bridge), bridge_test_sha256=digest(row["wxbridge_test_sha256"]),
                    watch_cli_test_sha256=digest(row["watch-cli_test_sha256"]),
                    watch=handoff["watch"], pause=handoff["pause"], status=handoff["status"],
                    applied=handoff["applied"],
                    tests=count(tests["passed"]), links=count(len(tests["links"])),
                    refresh=limits["counts"], test_sha256=digest(row["workspace_test_sha256"]))
    if name == "transfer":
        result = row["go"]
        report = row.get("reopened")
        require(isinstance(report, dict), "missing directory lifecycle")
        reopened = dict(report)
        jobs = reopened.pop("jobs", None)
        require(jobs == {"go_calls": 6, "archived_calls": 2, "rows": [2, 3]} and
                all(type(v) is int for v in (jobs["go_calls"], jobs["archived_calls"], *jobs["rows"])),
                "incomplete job comparison")
        used = [2, 2, 3, 1, 1, 2, 0]
        expected = {"launches": 3, "calls": 22, "bytes": [1048577, 1048577, 2097153, 1048576, 1048576, 2097152, 0],
                    "used_mb": used, "workspace_mb": used, "absent": 6, "reuse_frames": [1, 1]}
        require(reopened == expected and
                all(type(number) is int for value in reopened.values()
                    for number in (value if isinstance(value, list) else [value])),
                "missing restart, incorrect disk usage or inconsistent workspace status")
        sources = row.get("workspace_sources")
        require(isinstance(sources, dict) and set(sources) == {"compute.py", "computeproto.py"},
                "incomplete workspace source evidence")
        return dict(shared=count(result["calls"]), vm=count(result["vm_calls"]), reopened=report,
                    workspace_sources={k: digest(v) for k, v in sources.items()},
                    cross=count(result["cross_calls"]), reference_sha256=digest(row["reference_sha256"]))
    if name == "sync":
        n = count(len(row["steps"]))
        require(row["statuses"] == [n, n], "missing preflight status")
        receipts = row.get("commit_fields")
        require(receipts == [["empty", "empty", "backup_dir", "empty"]] * 2,
                "incomplete synchronization commit receipts")
        files = check_selective_sync(row.get("selective"))
        progress = row["progress"]
        require(isinstance(progress, list) and len(progress) == 2
                and all(type(x) is int and x >= 0 for x in progress), "invalid progress report")
        return dict(steps_per_run=n, progress=progress, bytes=count(row["large_bytes"]), chunks=count(row["data_chunks"]),
                    commit_fields=receipts, selective=files,
                    vm_frames=count(row["frames"]["xfer.blob"]), reference_sha256=digest(row["reference_sha256"]))
    raise ValueError("unknown lab")


def check_selective_sync(row):
    # Keep the backup path and console text in the per-lab fixture only.
    require(isinstance(row, dict) and row.get("reference_match") is True, "missing selective sync")
    steps = row.get("steps")
    require(isinstance(steps, list) and len(steps) == 3 and
            all(isinstance(step, list) and len(step) == 2 and step[0] == name and
                isinstance(step[1], str) and step[1].strip()
                for step, name in zip(steps, ("initial", "during-edit", "backup"))),
            "unexpected selective sync order")
    result = {}
    for key, expected in (("statuses", [3, 3]), ("manifest_pages", [5, 6, 6]), ("blobs", [4, 2, 0]),
                          ("sent_bytes", [24, 7, 0]), ("post_plan_edits", [1, 1]), ("verified_files", [4, 9, 9])):
        values = row.get(key)
        require(values == expected and all(type(n) is int for n in values), "invalid file observation: " + key)
        result[key] = values
    commits = row.get("commit_fields")
    require(commits == [["empty", "empty", "backup_dir"]] * 2, "unexpected selective commit receipts")
    backup = row.get("backup_sha256")
    require(backup == "76527e8689a12957a986e012fd5bbbdbd0fd9d7b8c6ae820bca33e8c6eb9b2c5" and
            count(row.get("preserved_inodes")) == 6 and count(row.get("backup_bytes")) == 25,
            "missing retained output or backup")
    return dict(result, steps=len(steps), commit_fields=commits, backup_sha256=backup, backup_bytes=25,
                preserved_inodes=6, reference_match=True)


def run_lab(name, runtime, go):
    base = [sys.executable, "-I", "-B", "-X", "utf8", str(ROOT / "scripts" / LABS[name])]
    if name in COMPARE:
        base.append("--qemu")
    print(f"[{name}] {LABS[name]}", file=sys.stderr, flush=True)
    started = time.monotonic()
    try:
        proc = subprocess.run([*base, "--runtime", str(runtime), "--go", go], cwd=ROOT,
                              stdin=subprocess.DEVNULL, capture_output=True)
        if proc.returncode:
            # Keep runner diagnostics and local paths out of the shared JSON.
            if proc.stderr:
                print(proc.stderr[-1800:].decode("utf-8", "replace"), file=sys.stderr, flush=True)
            raise ValueError(f"exit {proc.returncode}")
        details = read_result(name, proc.stdout)
    except (KeyError, IndexError, TypeError, AttributeError, ValueError, OSError, RuntimeError) as exc:
        print(f"[{name}] {exc}", file=sys.stderr, flush=True)
        return {"passed": False, "failure": type(exc).__name__}
    details["elapsed_seconds"] = round(time.monotonic() - started, 2)
    details["passed"] = True
    return details


def summarize(names, results):
    require(len(names) == len(results) and len(set(names)) == len(names) > 0, "missing or duplicate lab")
    rows = dict(zip(names, results))
    hashes, conflicts = {}, set()
    for name, row in rows.items():
        if not row["passed"]:
            continue
        builds = dict(row["programs"])
        if name == "pc-tests":
            builds.update(row["measurements"]["tests_sha256"])
        if name == "vm-tests":
            builds["vmagent.test"] = row["measurements"]["test_sha256"]
        for program, value in builds.items():
            if hashes.setdefault(program, value) != value:
                conflicts.add(program)
    failed = [name for name in names if not rows[name]["passed"]]
    passed = not failed and not conflicts
    return dict(passed=passed, complete=passed and set(names) == set(LABS),
                selected=len(names), succeeded=len(names) - len(failed),
                failed=failed, inconsistent_binaries=sorted(conflicts), labs=rows)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runtime", help="local Windows QEMU runtime directory")
    parser.add_argument("--go", default="go", help="local go executable")
    parser.add_argument("--only", choices=tuple(LABS), nargs="+", help="run named labs only")
    parser.add_argument("--jobs", type=int, choices=(1, 2), default=1, help="maximum simultaneous guests")
    parser.add_argument("--list", action="store_true", help="print the available labs and exit")
    args = parser.parse_args()
    if args.list:
        print(json.dumps(LABS, indent=2))
        return 0
    names = args.only or list(LABS)
    if len(names) != len(set(names)):
        parser.error("select each lab at most once")
    runtime = find_runtime(args.runtime)
    if runtime is None:
        print(json.dumps(dict(passed=False, complete=False, skipped=True, reason="missing QEMU runtime")))
        return 2
    with ThreadPoolExecutor(max_workers=args.jobs) as pool:
        results = list(pool.map(lambda name: run_lab(name, runtime, args.go), names))
    outcome = summarize(names, results)
    print(json.dumps(outcome, indent=2, sort_keys=True))
    return 0 if outcome["passed"] else 1


if __name__ == "__main__":
    raise SystemExit(main())
