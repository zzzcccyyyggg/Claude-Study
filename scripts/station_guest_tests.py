"""Check the offline three-zone station as UID 1000 in an isolated Linux guest."""

from __future__ import annotations

import argparse
import hashlib
import json
from pathlib import Path
import subprocess
import sys
import tempfile

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from qemu_lab import ROOT, build_environment, find_runtime, run_guest
from wechat_archive_collision import expected_failures
from wechat_session_interrupt import write_overlay

REQUIRED = set("""
TestPanelStationEditObservation TestPanelStationEditReconnect
TestRecoveryHintGroup TestRecoveryHintPrivate TestRecoveryHintBinding
TestRecoveryHintRevocation TestRecoveryHintOldFailure TestRecoveryHintUncertain
TestRecoveryHintScope TestPanelStationEditHTTP TestPanelStationEditConcurrent
TestPanelStationEditReselection TestPanelStationEditReallocation TestPanelStationEditActivity
TestPanelStationEditBadge TestPanelStationEditReopen
TestNativeArchiveCollision TestNativeArchiveShortWrite
TestNativePrivateNoticeReplay TestNativePrivateNoticeStageExpiry TestNativePrivateNoticeWithdraw
TestNativePrivateNoticeBindings TestNativePrivateNoticeScope TestNativePrivateNoticeLegacyBackup
TestLocalSlotChunkDedupAndGrant TestLocalSlotReuseBatchScope TestLocalSlotReuseWorkspaceScope
TestZoneSyncCommitReceipt
TestPausedOutputClocks TestPausedOutputBoundaries TestPausedOutputFetchRetry TestPausedOutputGrantAfterStaging
TestPausedOutputPermissions TestPausedOutputOwnership TestPausedOutputReplay
TestPCTableAdmission TestPCTableMessageHistory
TestUnicodeEchoSelection TestUnicodeEchoGracePeriod TestUnicodeEchoFixture TestUnicodeEchoHistory44
TestOwnerHTTPSettingsAndPower TestOwnerHTTPDemoIsolationAndCleanup TestOwnerHTTPPendingEvents
TestOwnerHTTPConcurrentReceipt TestOwnerHTTPStaticAndRoutes TestOwnerHTTPPostBoundary TestOwnerHTTPDemoLinks
TestModelStatusSwitch TestModelStatusSeparateThreads TestModelStatusLegacyReceipts
TestGroupHintFailure TestGroupHintBeforeAnswerAck TestGroupHintTransfer TestGroupHintRevocation
TestGroupHintPendingChange TestGroupHintRejectDetached TestGroupHintHostAndLegacyIndex TestGroupHintPreservesWaitingBytes
TestNativeGroupNotice TestNativeGroupNoticeHistory TestNativeGroupNoticeEvidence TestNativeGroupNoticeRevocation
TestNativeGroupNoticeIndex TestNativeGroupNoticeChannel TestNativeGroupNoticePreservesQueue
TestGroupMentionOffscreen TestGroupMentionConditions TestGroupMentionHistory TestGroupMentionNativeBinding TestGroupMentionWrongWindow
TestFileServiceStartRecovery TestFileServiceStartWithGroupNotice
TestAssistantNativeJobMessages TestAssistantNativeExitEvidence
TestNativeGroupInflightProblem TestNativeGroupInflightHistory TestNativeGroupInflightBounds TestNativeGroupInflightIndexes
TestPCArchiveReceipts TestPCArchiveFailedChecksum TestPCArchiveMemberBudget TestPCArchiveRetryAfterOverlongMember
TestPanelHostCapacityAdmission TestPanelHostStorageRead TestPanelHostStorageDisplayLimits TestPanelHostStorageNoInventory TestPanelHostStorageDemo
TestUnsentMissingNotice TestUnsentMissingNoticeTransfer TestUnsentMissingNoticeSecondContact TestUnsentMissingNoticeRejectDetached TestUnsentMissingNoticeNoArchive
TestObservedIncomingDrop TestObservedIncomingDropClock TestObservedIncomingDropDirect TestObservedIncomingDropOldHistory
TestPanelWorkspaceDetailLifecycle TestPanelWorkspaceDetailIdentity TestPanelWorkspaceDetailDisplayRules
TestPanelWorkspaceDetailCaches TestPanelWorkspaceDetailIsolated TestPanelWorkspaceDetailStored
TestPrivateLostAlignment TestPrivateLostAlignmentPanel TestPrivateLostAlignmentVisit TestPrivateLostAlignmentGroup TestPrivateLostAlignmentOldHistory
TestStationRecountStatus TestStationJobListDetails TestStationGuestJobListDetails
TestStationJobSnapshotHandoff TestStationJobSnapshotRows TestStationJobSnapshotVisibleQueue TestStationJobSnapshotRecoveryRoom
TestGuestCapacityRelease TestPreferenceStationGuestPolicy TestPCExecLiveRevoke
TestMissingChannelPrivate TestMissingChannelRevoke TestMissingChannelScope
TestMissingChannelTwoRoutes TestMissingChannelHostMigration TestMissingChannelHistory44
TestStationJobRegrantSelection TestStationJobRegrantRetiredOwner TestStationJobRegrantFile
TestStationJobRegrantQueued TestStationJobRegrantEviction
TestPanelTargetAllocationHTTP TestPanelTargetAllocationReopen
TestPanelGroupStationChangedDuringRun TestPanelTrialExclusions
TestConfirmationClockBoundaries TestConfirmationClockMigration TestConfirmationClockAfterFile TestConfirmationClockLegacy
TestGroupClockStableRead TestGroupClockSameFrame TestGroupClockLegacy
TestNoticeClockStableRead TestNoticeClockManual TestNoticeClockLegacy
TestAssistantJobsDetailFields TestAssistantJobsFailureBeforeCollection TestAssistantJobsOnlyCurrentTurn TestAssistantJobsSelectedStation
TestAssistantJobsImportedFilePermissions TestAssistantJobsRejectMalformed TestAssistantJobsAfterWorkspaceRestart TestAssistantJobsColdStartRetiresLostReceipt
TestFixedOutputRepeatedProgress TestFixedOutputIdentity TestObservedCLIRateRetry TestObservedCLISingleImage TestObservedCLIQueryPreview TestObservedCLIV39Replay
TestSessionInterruptIncomingBeforeRename TestSessionInterruptCommittedAck
TestHostTaskPolicyFirstImport TestHostTaskPolicyDisabledBeforePairing
TestHostTaskPolicyRefusesAmbiguousSeed TestHostTaskPolicyNeverRepairsHistory
TestHostTaskPolicyResourceLimits TestHostTaskPolicyResourceLegacy TestHostTaskPolicyResourcePortGroup
TestHostTaskPolicyResourceEmptyGroup TestHostTaskPolicyResourceInterruptedGroup
TestGroupWaitingOrdinary TestGroupWaitingRevocation TestGroupWaitingInvalidBindings
TestGroupWaitingSameTextDifferentMember TestGroupWaitingV38Replay TestGroupWaitingUnindexedText TestGroupWaitingHostIndex
TestOperatorSessionBoundaries TestOperatorSessionDesktop TestOperatorSessionReconnect
TestOperatorSessionReconnectInvalid TestOperatorSessionReconnectUnpaired TestOperatorSessionReconnectPairSwitch
TestAnswerSourceHiddenFile TestAnswerSourceScreenAndMissing TestAnswerSourceV37History
TestAnswerSourcePrivateModelHint TestAnswerSourceHintIdentity TestAnswerSourceProgressFailure
TestAnswerSourceProgressV37Retry TestAnswerSourceProgressBoundaries
""".split())

MARK = "STATION_GUEST_TESTS "
GUEST = r'''import os, subprocess, json, time
from pathlib import Path

if os.listdir("/sys/class/net") != ["lo"]:
    raise RuntimeError("network device present")
os.setgroups([])
os.setgid(1000)
os.setuid(1000)
os.umask(0o077)
if os.getuid() != 1000 or os.getgid() != 1000 or os.getgroups() or any(
        int(line.split()[1],16) for line in Path("/proc/self/status").read_text().splitlines()
        if line.startswith("CapEff:")):
    raise RuntimeError("unexpected test identity")
env = dict(HOME="/tmp", TMPDIR="/tmp", PATH="/usr/bin:/bin", GOMAXPROCS="2", LANG="C.UTF-8", GOMEMLIMIT="128MiB")
# This is one deadline for the entire emulated suite, including the
# repeated private-notice cold starts. Match the PC suite's wall budget.
start = time.monotonic()
run = subprocess.run(["/lab/station.test", "-test.v", "-test.count=1",
                      "-test.run=^(__STATION_TESTS__)$", "-test.timeout=360s"],
                     env=env, stdin=subprocess.DEVNULL, capture_output=True, timeout=380)
text = run.stdout.decode("utf-8", "replace")
if run.returncode or "--- SKIP: " in text or not text.rstrip().endswith("PASS"):
    print("\n".join(line for line in text.splitlines() if line.lstrip().startswith(("--- SKIP: ", "--- FAIL: ")))[:1200])
    print("\n".join(line for line in text.splitlines() if not line.strip().startswith(("===", "--- PASS: ", "zones_native_archive_collision_test.go:")))[-1900:])
    running = [v for v in text.splitlines() if v.startswith("=== RUN ")]
    raise RuntimeError(("failed", run.returncode, running[-1:], run.stderr[:440], run.stderr[-180:]))
passed = [line.split()[2] for line in text.splitlines() if line.startswith("--- PASS: ")]
rows = [json.loads(line.partition("archive-short ")[2]) for line in text.splitlines() if "archive-short " in line]
print("STATION_GUEST_TESTS " + json.dumps(dict(uid=os.getuid(), no_nic=True, passed=passed, rows=rows,
                                              suite_seconds=round(time.monotonic()-start, 2))), flush=True)
'''.encode()
# Keep the guest selection and post-run validation identical. Prefixes such
# as Reopen also match ReopenedDraft, a separate Node.js browser fixture.
if not all(name.startswith("Test") and name.isascii() and name.isalnum() for name in REQUIRED):
    raise ValueError("invalid station test name")
GUEST = GUEST.replace(b"__STATION_TESTS__", "|".join(sorted(REQUIRED)).encode("ascii"))


def verify(result):
    passed, rows = result["passed"], result.pop("rows")
    missing = REQUIRED.difference(passed)
    if not result["no_nic"] or result["uid"] != 1000 or missing or len(passed) != len(REQUIRED):
        raise RuntimeError(f"incomplete station tests, missing {sorted(missing)}")
    # Four private/group replies. Each live observation is followed by a
    # separate assertion that the prior durable snapshot survived unchanged.
    expected = list(expected_failures(short_write=True).values())
    if rows[::2] != expected or len(rows) != 2 * len(expected) or not all(x is True for x in rows[1::2]):
        raise RuntimeError("wrong archive failure behavior")
    result.update(reference_match=True, short_writes=len(expected), stored_rollbacks=len(expected),
                  skipped_tests=[], test_count=len(passed))
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runtime", help="existing Windows QEMU runtime")
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    runtime = find_runtime(args.runtime)
    if runtime is None:
        print(json.dumps({"skipped": True, "reason": "QEMU Linux runtime not found"}))
        return 2
    with tempfile.TemporaryDirectory(prefix="station-guest-") as temp:
        binary = Path(temp) / "station.test"
        overlay = write_overlay(Path(temp))
        subprocess.run([args.go, "test", "-c", "-overlay", str(overlay), "-o", str(binary), "./cmd/station"], cwd=ROOT,
                       check=True, env=build_environment(), stdin=subprocess.DEVNULL, timeout=240)
        payload = binary.read_bytes()
    result = run_guest(runtime, args.go, (), GUEST, MARK, executables={"station.test": payload}, timeout=440)
    result["test_sha256"] = hashlib.sha256(payload).hexdigest()
    print(json.dumps(verify(result), indent=2))
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, RuntimeError, subprocess.SubprocessError, ValueError) as exc:
        raise SystemExit(f"station guest tests failed: {exc}") from None
