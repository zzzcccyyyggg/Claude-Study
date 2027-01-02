"""Regression checks for the offline lab runner. No guest or external program is used."""

import contextlib
import io
import json
from pathlib import Path
import subprocess
import sys
import unittest
from unittest.mock import patch

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import offline_lab as lab


H = "a" * 64


def guest(**fields):
    row = dict(skipped=False, guest_exit=0, qemu_exit=0, uid=1000, interfaces=["lo"],
               image_sha256=H, binaries_sha256={}, sha256=H, cases=1, tests=1)
    return row | fields


class LabTests(unittest.TestCase):
    def test_compare_report(self):
        header = (b"pc source comparison passed: 1 command cases, 0 fixed-task cases, 0 retained JSON extensions, "
                  b"0 station/job scenarios, 0 folder scenarios (1 total)\n")
        good = json.dumps(guest()).encode()
        self.assertEqual(lab.read_result("client", header + good)["measurements"]["cases"], 1)
        for bad in (good, b"", header + good + b"\n" + good, header + b"null",
                    header + b'{"uid": 1000, ' + good[1:], b"missing\n" + good,
                    header + json.dumps(guest(cases=2)).encode()):
            with self.assertRaises(ValueError):
                lab.read_result("client", bad)

    def test_host_counts(self):
        host = dict(total=3, groups=dict(g=3), exact=1, corrected_labels=2, unexpected_differences=0)
        report = "\n" + json.dumps(guest(cases=3))
        lab.read_result("route", json.dumps(host) + report)
        for bad in (dict(total=1), dict(groups=dict(g=2)), dict(exact=2), dict(corrected_labels=1),
                    dict(unexpected_differences=1)):
            with self.subTest(bad=bad), self.assertRaises(ValueError):
                lab.read_result("route", json.dumps(host | bad) + report)

    def test_reject_incomplete_guest(self):
        for key, value in (("interfaces", []), ("interfaces", ["lo", "eth0"]), ("uid", 0),
                           ("skipped", True), ("guest_exit", False), ("qemu_exit", 1),
                           ("binaries_sha256", {"pc": H}), ("cases", 0), ("tests", True),
                           ("sha256", H[:-1]), ("image_sha256", "x" * 64)):
            with self.subTest(key=key), self.assertRaises(ValueError):
                lab.read_result("vm-cli", '{"total":1,"groups":{"g":1},"differences":0}\n' + json.dumps(guest(**{key: value})))

    def test_skip_within_package(self):
        packages = {p: dict(passed=4, skipped=0) for p in lab.PACKAGES}
        row = guest(no_nic=True, packages=packages, tests_sha256={p + ".test": H for p in lab.PACKAGES})
        lab.read_result("pc-tests", json.dumps(row))
        packages["gate"]["skipped"] = 1
        with self.assertRaises(ValueError):
            lab.read_result("pc-tests", json.dumps(row))

    def test_transfer_reopened_usage(self):
        measured = dict(launches=3, calls=22, bytes=[1048577, 1048577, 2097153, 1048576, 1048576, 2097152, 0],
                        used_mb=[2, 2, 3, 1, 1, 2, 0], workspace_mb=[2, 2, 3, 1, 1, 2, 0], absent=6,
                        reuse_frames=[1, 1],
                        jobs=dict(go_calls=6, archived_calls=2, rows=[2, 3]))
        row = guest(no_nic=True, reference_match=True, go=dict(calls=10, vm_calls=4, cross_calls=3),
                    workspace_sources={"compute.py": H, "computeproto.py": H},
                    reference_sha256=H, binaries_sha256={p: H for p in lab.STACK})

        def read(value):
            return lab.read_result("transfer", json.dumps(row | dict(reopened=value)))
        self.assertEqual(read(measured)["measurements"]["reopened"], measured)
        for wrong in (None, {}, measured | dict(calls=21), measured | dict(launches=2),
                      measured | dict(used_mb=[2, 2, 2, 1, 1, 2, 0]), measured | dict(bytes=[1048577]),
                      measured | dict(workspace_mb=[2, 2, 3, 1, 1, 1, 0]), measured | dict(absent=5),
                      measured | dict(jobs=None), measured | dict(jobs=measured["jobs"] | dict(rows=[2, 2])),
                      measured | dict(reuse_frames=[1, 2]), measured | dict(reuse_frames=[True, 1]),
                      measured | dict(used_mb=[2, 2, 3, 1, 1, 2, False])):
            with self.assertRaises(ValueError):
                read(wrong)
        for sources in (None, {"compute.py": H}, {"compute.py": H, "computeproto.py": "bad"}):
            row["workspace_sources"] = sources
            with self.assertRaises(ValueError):
                read(measured)

    def selective_sample(self):
        return dict(steps=[[k,"text"] for k in ("initial", "during-edit", "backup")],
                    reference_match=True, statuses=[3,3], manifest_pages=[5,6,6], blobs=[4,2,0],
                    sent_bytes=[24,7,0], commit_fields=[["empty","empty","backup_dir"]]*2,
                    post_plan_edits=[1,1], verified_files=[4,9,9], preserved_inodes=6, backup_bytes=25,
                    backup_sha256="76527e8689a12957a986e012fd5bbbdbd0fd9d7b8c6ae820bca33e8c6eb9b2c5")

    def test_selective_sync(self):
        row = self.selective_sample()
        self.assertEqual(lab.check_selective_sync(row), row | {"steps": 3})
        for key in row:
            with self.subTest(missing=key), self.assertRaises(ValueError):
                lab.check_selective_sync({k:v for k, v in row.items() if k != key})
        for wrong in (dict(steps=row["steps"][::-1]), dict(steps=[[]]*3), dict(reference_match=1),
                      dict(blobs=[4,2,False]), dict(sent_bytes=[24,7,1]), dict(post_plan_edits=[1,True]),
                      dict(commit_fields=[["empty","empty","empty"]]*2), dict(backup_sha256=H),
                      dict(preserved_inodes=5), dict(backup_bytes=25.0), dict(verified_files=[4,8,9])):
            with self.subTest(wrong=wrong), self.assertRaises(ValueError):
                lab.check_selective_sync(row | wrong)

    def test_missing_status_or_wrong_binary(self):
        row = guest(no_nic=True, reference_match=True, steps=[1], statuses=[1, 1], progress=[0, 2], large_bytes=25,
                    reference_sha256=H, data_chunks=1, frames={"xfer.blob": 1},
                    commit_fields=[["empty", "empty", "backup_dir", "empty"]] * 2, selective=self.selective_sample(),
                    binaries_sha256={p: H for p in lab.STACK})
        self.assertEqual(lab.read_result("sync", json.dumps(row))["measurements"]["vm_frames"], 1)
        for wrong in (dict(statuses=[0, 1]), dict(no_nic=False), dict(reference_match=False),
                      dict(binaries_sha256={}), dict(steps=[]), dict(progress=[True, 2]),
                      dict(selective=None), dict(commit_fields=None), dict(commit_fields=[["empty"]*4]*2),
                      dict(commit_fields=[["empty","empty","backup_dir","empty"]]),
                      dict(commit_fields=[["done","empty","backup_dir","empty"]]*2)):
            with self.assertRaises(ValueError):
                lab.read_result("sync", json.dumps(row | wrong))

    def test_session_space_and_rollback(self):
        rows = [dict(phase=p, errno=28, free=4096 if p == "incoming" else 0, reserved=1 << 19,
                     exit=int(p != "marker"), prior_bytes=509 if p == "recovery" else 335,
                     saved_bytes=509 if p in ("incoming", "recovery") else 335)
                for p in ("marker", "outbox", "ack", "incoming", "recovery")]
        example = guest(no_nic=True, guest_ran=True, gid=1000, caps=0, capacity=1 << 20, control_bytes=5830,
                        station_sha256=H, binaries_sha256={"station": H}, requests=33, rows=rows,
                        confirmed=["private", "group", "restarted"], enospc_count=5)
        def read(row):
            return lab.read_result("wechat-enospc", json.dumps(row))

        self.assertEqual(read(example)["measurements"]["marker_bytes"], 509)
        for wrong in (dict(guest_ran=False), dict(skipped=True), dict(caps=False), dict(gid=0),
                      dict(capacity=1 << 21), dict(confirmed=["private", "group"]), dict(requests=32),
                      dict(enospc_count=4), dict(control_bytes=4096), dict(no_nic=False),
                      dict(rows=rows[1:]), dict(rows=rows + [rows[-1]]), dict(rows=rows[::-1]),
                      dict(station_sha256="b" * 64), dict(binaries_sha256={}), dict(rows=[None])):
            with self.subTest(wrong=wrong), self.assertRaises(ValueError):
                read(example | wrong)
        for i, patch in [(0, dict(exit=False)), (2, dict(errno=5)), (1, dict(saved_bytes=400)),
                         (3, dict(free=0)), (3, dict(saved_bytes=4097)), (3, dict(saved_bytes=335)),
                         (4, dict(exit=0)), (4, dict(prior_bytes=512, saved_bytes=512))]:
            bad_rows = rows.copy()
            bad_rows[i] = rows[i] | patch
            with self.subTest(phase=i, patch=patch), self.assertRaises(ValueError):
                read(example | dict(rows=bad_rows))

    def test_workspace_watch_handoff(self):
        passed = ["TestModeTreeLinuxLinksAndPipes", "TestStoreSymlinks", "TestStoreModeWriteRetry",
                  "TestStoreModePrivateRosterBoundary", "TestControlWatchTimeline", "TestControlWatchOwnership",
                  "TestWatchLoopExplicit", "TestWatchLoopReload", "TestWatchLoopInvalid", "TestWatchLoopProcessReopen",
                  "TestControlWatchReopenStore", "TestWatchLoopStoreContention", "TestWatchLoopMovedHome",
                  "TestControlWatchRosterReversion", "TestWatchLoopPartialRosterRecovery", "TestControlWatchPartialRoster",
                  "TestControlWatchTextBoundary", "TestControlWatchModeWriteRetry", "TestControlWatchRosterReadFailure"]
        passed.extend("TestStore%d" % i for i in range(12))
        handoff = dict(watch=7, pause=7, status=1, applied=4, duplicate_ignored=True,
                       disabled_deferred=True, empty_deferred=True)
        row = guest(no_nic=True, reference_match=True,
                    binaries_sha256={name:H for name in ("station", "workspace-ctl", "wxbridge")},
                    checks={"workspace-ctl":90, "station":15}, component_policy=dict(indexed=True, paired=False),
                    record_tests=dict(skipped=[], links=list(range(12)) + [
                        "TestOfflineRootRecordStatusFactsLinks/hard-link", "TestOfflineRootRecordStatusFactsLinks/symbolic-links",
                        "TestOfflineRootPortGroupLinks/hard-link", "TestOfflineRootPortGroupLinks/symlinks",
                        "TestOfflineRootHostStatusCommLinks/hard-link", "TestOfflineRootHostStatusCommLinks/symlinks"], passed=97), bridge_tests=passed,
                    compute_limits=dict(counts=[1, 0, 1, 0], restored_grant=False), watch_handoff=handoff,
                    workspace_test_sha256=H, wxbridge_test_sha256=H) | {"watch-cli_test_sha256": H}
        data = lab.read_result("workspace", json.dumps(row))["measurements"]
        self.assertEqual((data["applied"], data["bridge_tests"]), (4, 31))
        for wrong in (dict(bridge_tests=passed[:-1]), dict(bridge_tests=passed+[passed[0]]),
                      dict(bridge_tests=passed[:3]+["TestOther"]+passed[4:]),
                      dict(bridge_tests=passed[1:]+["TestAnother"]), dict(wxbridge_test_sha256=""),
                      dict(record_tests=row["record_tests"] | dict(passed=96)),
                      dict(record_tests=row["record_tests"] | dict(links=list(range(18)))),
                      dict(record_tests=row["record_tests"] | dict(links=row["record_tests"]["links"][:-1])),
                      dict(bridge_tests=passed[:14]+["TestOther"]+passed[15:]),
                      dict(bridge_tests=passed[:18]+["TestOther"]+passed[19:]),
                      dict(bridge_tests=passed[:13]+["TestOther"]+passed[14:]),
                      dict(bridge_tests=passed[:12]+["TestMoved"]+passed[13:]),
                      dict(bridge_tests=passed[:9]+["TestOther"]+passed[10:]),
                      {"watch-cli_test_sha256": ""},
                      dict(watch_handoff=handoff | dict(status=True)),
                      dict(watch_handoff=handoff | dict(empty_deferred=False)),
                      dict(watch_handoff=handoff | dict(applied=3)),
                      dict(watch_handoff=handoff | dict(disabled_deferred=1)),
                      dict(binaries_sha256={"workspace-ctl":H, "station":H})):
            with self.subTest(wrong=wrong), self.assertRaises(ValueError):
                lab.read_result("workspace", json.dumps(row | wrong))

    def test_invalid_archive_observation(self):
        names = sorted(lab.STATION_TESTS)
        self.assertIn("TestNativeArchiveShortWrite", names)
        self.assertIn("TestPanelTargetAllocationReopen", names)
        self.assertNotIn("TestPanelTargetAllocationReopenedDraft", names)
        row = guest(no_nic=True, reference_match=True, test_count=len(names), skipped_tests=[], test_sha256=H,
                    passed=names, short_writes=4, stored_rollbacks=4)
        lab.read_result("station-tests", json.dumps(row))
        for wrong in (dict(skipped_tests=["anything"]), dict(short_writes=0), dict(stored_rollbacks=3),
                      dict(passed=[]), dict(test_count=2), dict(reference_match=False),
                      dict(passed=names[:-1]+[names[0]]), dict(passed=names[:-1]+["TestOther"]),
                      dict(passed=names[1:], test_count=len(names)-1)):
            with self.subTest(wrong=wrong), self.assertRaises(ValueError):
                lab.read_result("station-tests", json.dumps(row | wrong))

    def test_summary(self):
        one = dict(passed=True, programs={"station": H})
        two = dict(passed=True, programs={"station": "b" * 64})
        single = lab.summarize(["sync"], [one])
        self.assertTrue(single["passed"])
        self.assertFalse(single["complete"])
        self.assertFalse(lab.summarize(["sync", "agent"], [one, two])["passed"])
        failed = lab.summarize(["sync", "agent"], [one, dict(passed=False)])
        self.assertFalse(failed["passed"])
        self.assertEqual(failed["failed"], ["agent"])
        all_results = dict.fromkeys(lab.LABS, one)
        all_results["pc-tests"] = one | dict(measurements={"tests_sha256": {"vmagent.test": H}})
        all_results["vm-tests"] = one | dict(measurements={"test_sha256": H})
        self.assertTrue(lab.summarize(list(all_results), list(all_results.values()))["complete"])
        all_results["vm-tests"] = one | dict(measurements={"test_sha256": "b" * 64})
        mismatch = lab.summarize(list(all_results), list(all_results.values()))
        self.assertFalse(mismatch["complete"])
        self.assertEqual(mismatch["inconsistent_binaries"], ["vmagent.test"])
        all_results["vm-tests"] = dict(passed=False)
        self.assertFalse(lab.summarize(list(all_results), list(all_results.values()))["complete"])
        with self.assertRaises(ValueError):
            lab.summarize(["sync", "sync"], [one, one])
        with self.assertRaises(ValueError):
            lab.summarize(["sync", "agent"], [one])

    def test_run_failure_without_private_details(self):
        bad = subprocess.CompletedProcess([], 7, b"untrusted output", b"private path")
        with patch.object(lab.subprocess, "run", return_value=bad) as call, contextlib.redirect_stderr(io.StringIO()):
            result = lab.run_lab("route", Path("runtime"), "go")
        self.assertFalse(result["passed"])
        self.assertNotIn("private", json.dumps(result))
        command = call.call_args.args[0]
        self.assertIn("--qemu", command)
        self.assertIn("--runtime", command)
        self.assertFalse(call.call_args.kwargs.get("shell"))

    def test_missing_runtime(self):
        out = io.StringIO()
        with patch.object(lab, "find_runtime", return_value=None), patch.object(sys, "argv", ["lab"]), \
                contextlib.redirect_stdout(out):
            self.assertEqual(lab.main(), 2)
        self.assertEqual(json.loads(out.getvalue())["skipped"], True)


if __name__ == "__main__":
    unittest.main()
