"""Exercise Linux pc, gate, agent lifecycle and disk-folder tests as UID 1000."""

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

MARK = "PC_GUEST_TESTS "
PROGRAMS = {"pc": "./cmd/pc", "station": "./station", "vmagent": "./vmagent",
            "desktop": "./cmd/vm-agent", "gate": "./gate", "pcagent": "./pcagent"}
GUEST = r'''import ctypes, json, os, subprocess
from pathlib import Path

if os.listdir("/sys/class/net") != ["lo"]:
    raise RuntimeError("unexpected network interface")
# Use a fixed-size tmpfs with a real free-space count for GetReq.free.
libc = ctypes.CDLL(None, use_errno=True)
if libc.mount(b"tmpfs",b"/tmp",b"tmpfs",ctypes.c_ulong(6),b"size=320m,mode=0700,uid=1000,gid=1000"):
    raise OSError(ctypes.get_errno(),"mount private temporary directory")
os.setgroups([])
os.setgid(1000)
os.setuid(1000)
os.umask(0o077)
os.chdir("/tmp")
if os.getuid()!=1000 or os.getgid()!=1000 or os.getgroups() or any(
        int(line.split()[1],16) for line in Path("/proc/self/status").read_text().splitlines()
        if line.startswith("CapEff:")):
    raise RuntimeError("unexpected test identity")
env = dict(HOME="/tmp",TMPDIR="/tmp",PATH="/usr/bin:/bin",GOMAXPROCS="2",
           LANG="C.UTF-8",GOMEMLIMIT="128MiB",PC_SYNC_RAM_TEST="1")
tests = [
    ("station","^Test(PowerObserved(DesktopBoots|PendingManual|AllocationUntilRestart|UnconfirmedStop|ManualCancellation|ConfirmedStopCancelledRestart)|PowerReservationRollback|PowerReservationIntegerThresholds|FixedOutputFormats|FolderSizeInListings|StationRelAndRanges|ProjectUploadVerifiedBytes|CheckBeforeDelivery|ExactFrameAndReceiverError)$",
        {"TestPowerReservationRollback","TestPowerReservationIntegerThresholds",
         "TestPowerObservedDesktopBoots","TestPowerObservedPendingManual","TestPowerObservedAllocationUntilRestart",
         "TestPowerObservedUnconfirmedStop","TestPowerObservedManualCancellation","TestPowerObservedConfirmedStopCancelledRestart",
         "TestFixedOutputFormats","TestFolderSizeInListings","TestStationRelAndRanges","TestProjectUploadVerifiedBytes",
         "TestCheckBeforeDelivery","TestExactFrameAndReceiverError"}),
    ("gate","^Test",
        {"TestCommitAuditFields","TestFolderAccountingResume","TestFolderAccountingCompressedPut","TestFolderAccountingCompressedGet",
         "TestFolderAccountingConcurrent","TestFolderAccountingIdleAndEmpty","TestFolderAccountingInterrupted",
         "TestFolderAccountingShortWrite","TestFolderAccountingLocalUpload",
         "TestFolderAccountingUploadShortWrite","TestFolderAccountingUploadCancelledWrite","TestFolderAccountingUploadCutoff",
         "TestFolderAccountingUploadRecovery","TestFolderAccountingUploadReceipt",
         "TestFolderCheckDeadlines","TestFolderProgressDoesNotConsumeFinalReply","TestLocalFolderExchangeConsumesProgress",
         "TestPCLongControlReply","TestPCLongControlDisconnect","TestPCControlIdleDeadline",
         "TestPCLargePutWait","TestPCLargePutConcurrent","TestPCLargePutDisconnect",
         "TestPCLargePutClassifier","TestPCShortPutIdle","TestProjectCommitProgress",
         "TestValidatePairRecordPathRejectsSymlinkAncestor","TestSocketOldClosePreservesNewListener",
         "TestSocketSlotLock","TestSocketLockValidation","TestSocketRefusesUnexpectedPath"}),
    ("pcagent","^Test(Active|Activity|Agent|Blocked|Cancelled|Deployment|Dial|ELF|Handshake|Independent|Listener|LoadDeployment|LocalPort|Missing|Offline|ParseListen|Reservation|Retry|RunWith|Slot|Stream|Unix|Valid)",
        {"TestListenerHoldsProcessAcrossIdle","TestReservationExpiresDuringPartialFrame",
         "TestListenerBadDataDoesNotEndOtherStreams","TestRetryCapAndSuccessfulReconnect",
         "TestBlockedHandshakeAndReplyCancellation","TestUnixGateStreamIntegration",
         "TestDeploymentIdentityRejectsInsecureFile","TestValidateGatePathRejectsSymlinkedAncestor",
         "TestValidateGateSocketRejectsWrongMode"}),
    ("desktop","^TestDesktop(GuestBudget|GuestInitialBudget|GuestRevokesUnchargedStartup|GuestWaitsForHiddenWorker|FixedQueueStatus|PowerPublication|JobListDetails|RecountStatus)$",
        {"TestDesktopGuestBudget", "TestDesktopGuestInitialBudget", "TestDesktopGuestRevokesUnchargedStartup",
         "TestDesktopGuestWaitsForHiddenWorker", "TestDesktopFixedQueueStatus", "TestDesktopPowerPublication", "TestDesktopJobListDetails", "TestDesktopRecountStatus"}),
    ("vmagent","^Test(DiskProject|GuestReplacementReleasesProject$|GuestProjectSyncRequiresSetup$|DiskMetadataOnlyChange$|DiskRestartAndLocalChange$|DiskSessionExpiryAndMarker$|LinkPlan$|LocalMarkerCannotBeReused$|GuestReservation|NativeJob(ExitMessages|SummaryScope)|TableCalendar|FixedTable(Admission|TerminalMessage|RecheckAfterAdmission|HistoryCapacity|BusyLaneAndCancellation|PublishFailure)$|Folder|FixedJobSummaries|FileAreaRecount|FixedZIP|FixedFile|QueryCells|QueryExtrema)",
        {"TestDiskProjectRetryControl","TestDiskProjectRetryDeadline","TestDiskProjectRetryRace",
         "TestDiskProjectRetryAfterDetach","TestGuestReplacementReleasesProject","TestGuestProjectSyncRequiresSetup",
         "TestDiskMetadataOnlyChange","TestDiskRestartAndLocalChange","TestLinkPlan",
         "TestLocalMarkerCannotBeReused","TestDiskSessionExpiryAndMarker","TestDiskProjectSelectiveCommit",
         "TestDiskProjectUnchangedMetadata","TestDiskProjectWriteConflict","TestDiskProjectDirectoryChanges",
         "TestDiskProjectRollbackPreservesFiles","TestDiskProjectInterruptedPublish","TestDiskProjectCaseDistinctOutput",
         "TestDiskProjectManifestBudget","TestDiskProjectSingleSource","TestDiskProjectDonorChangeDuringPlan",
         "TestDiskProjectLinuxOutputAndModes","TestDiskProjectLinuxLinkParentChange","TestDiskProjectLinuxLinkResolution",
         "TestFolderReuseIndexRecovery","TestFolderReuseIndexBound","TestFolderReuseReadOnlyDownload",
         "TestFolderReuseConcurrentClose","TestFolderReuseSortedAndRevalidated",
         "TestFolderReuseQuotaOverwriteAndInline","TestFolderReusePartialAndCopyBudget",
         "TestFixedTableAdmission","TestFixedTableTerminalMessage","TestFixedTableRecheckAfterAdmission",
         "TestFixedTableHistoryCapacity","TestFixedTableBusyLaneAndCancellation","TestFixedTablePublishFailure",
         "TestNativeJobExitMessages","TestNativeJobSummaryScope","TestTableCalendarFixedSample",
         "TestTableCalendarPrecision","TestTableCalendarStrictTypes","TestTableCalendarLongColumns",
         "TestGuestReservationRejectsRunningAndDuplicate","TestGuestReservationDivisionAndDrain",
         "TestGuestReservationRevocationAndCancel","TestFixedFileCompletion","TestFixedFileMismatchSource","TestFixedFileCancellationMessage",
         "TestQueryExtremaTextAndDates","TestQueryExtremaWholeColumn","TestQueryExtremaJSONCells","TestQueryExtremaJSONNUL",
         "TestQueryExtremaJoinSources","TestQueryExtremaGuards","TestQueryExtremaDesktopPlan",
         "TestQueryExtremaWaitReceipt","TestQueryExtremaPreserveCSV",
         "TestQueryCellsJSON","TestQueryCellsJoin","TestQueryCellsAliases","TestQueryCellsPreviewPlan",
         "TestQueryCellsCSVCompatibility","TestQueryCellsLimits","TestQueryCellsWideJoin","TestQueryCellsFixedReceipt",
         "TestFixedZIPHeaderAndBytes","TestFixedZIPRejectBeforeEnqueue","TestFixedZIPTooDeepCannotRoundTrip",
         "TestFixedZIPMemberLimits","TestFixedZIPBoundaryRoundTrip","TestFixedZIPLegacyTimestamps","TestFixedZIPStagedPreflight",
         "TestFileAreaRecountRestart","TestFileAreaRecountLowerQuota","TestFileAreaRecountPublishedOnly",
         "TestFileAreaRecountArchiveName","TestFileAreaRecountHardLinks","TestFileAreaRecountSymlinks",
         "TestFileAreaRecountTree","TestFixedJobSummaries","TestFolderRestartAndChecksum","TestFolderResumePrivateFiles",
                             "TestFolderUploadResumeRecord", "TestFolderUploadResumeSparse", "TestFolderUploadResumeParts",
                             "TestFolderRetryAfterLostAck", "TestFolderSameRechecksCurrentName",
                             "TestFolderCheckReportsActualReadCounts","TestFolderCheckDropPreventsPublication"}),
    ("pc","^Test",{"TestSyncGuestFilesAcrossPlans","TestSyncCommitWireReceipts","TestSyncCommitWrongEnvelope","TestTransferPipeReuseAcrossRestart","TestPCTableQueueReplies","TestPCNativeJobSummaries","TestPCFolderRejectsBeforeDial","TestPCFolderReceipts","TestPCFolderDiskLifecycle",
        "TestPCStationSwitchJobBudget","TestPCStationSwitchJobScope",
        "TestPCStatusDirectory","TestPCStatusCheckOrder","TestPCJobsDetailsAndCompactJSON",
        "TestPCArchiveResults","TestPCArchiveExpectedDigest","TestPCArchiveRejectsInvalidResult",
        "TestPCArchiveOtherStates","TestPCArchiveReceiptOrder","TestPCArchiveBadFinalPoll",
        "TestFixedTableSource","TestFixedTableLimits","TestFixedTableWire","TestFixedTableScope",
        "TestPCImageBatchFirstResult","TestPCOutputResultModes","TestPCOutputValidation","TestPCOutputPollAndBackground",
        "TestPCToolchainAdmission","TestPCToolchainBootAndStream","TestPCToolchainStationTypes",
        "TestPCToolchainNeverResubmit","TestPCToolchainInterruptStopsReadOnly","TestPCToolchainMalformedExit",
        "TestPCOutputCursorRestart","TestPCOutputCursorScopeAndStaleReader","TestPCOutputCursorRejectsInvalidFiles",
        "TestPCOutputCursorInterrupt","TestSafeExecRejectsIncompleteExitAndOutput","TestSafeExecFailureIsNotSuccessWithJSON",
        "TestPCVMConnectSelection","TestPCVMConnectFreshStatus","TestPCVMConnectRejectsWrongRoute",
        "TestPCVMConnectDeadline","TestPCPortOwnerBeforeTarget","TestPCPortOnlyOwnerQueriesMayChangeStation",
        "TestPCPortDoesNotExpandUntrustedRoutes","TestPCPortSkipsExpiredAndUnpairedStations","TestPCPortRejectsWrongControlRoute",
        "TestPCVMCommandAdmission","TestPCVMFileInterruptPinned","TestPCVMFileInterruptReplies",
        "TestVMFileSizeAndDestination","TestVMFileDirectoryRoundTrip","TestVMFileGuestPathByteLimits",
        "TestTransferPipeLostAck","TestTransferPipeRoundTrip","TestTransferPipeViaGuest",
        "TestTransferPythonRecordNeedsFinalSum","TestTransferPartialRestartAndLock",
        "TestTransferReplyValidation","TestTransferProgressBounds",
        "TestTransferControlNextFile","TestTransferControlProjectCommit","TestTransferControlNeedsConfirmedData",
        "TestTransferControlDeadline","TestTransferControlFailClosed","TestTransferControlInterrupt",
        "TestTransferControlInjectedIsolation",
        "TestTransferScanProject","TestTransferScanLocalTree","TestTransferScanQuotaDigest",
        "TestTransferScanDoesNotRetryUnknownOutcome","TestTransferScanOperationScope",
        "TestTransferScanBeforeDial","TestTransferScanUnconfirmedCommitKeepsTransaction",
        "TestSyncPlanReplyRejectsMalformedPages","TestSyncPlanReplyAcceptsOmissions","TestSyncPlanReplyRetainsUnconfirmedAbort",
        "TestSyncPlanReplyPageShape","TestSyncPlanReplyInvalidItem",
        "TestPCSyncAdmissionFailure","TestPCSyncAdmissionOrder","TestPCSyncAdmissionLockOrder",
        "TestPCSyncAdmissionWrongRoute","TestPCSyncAdmissionStationSelection",
        "TestTransferBudgetAndList","TestTransferSetupFailureReturnsLease","TestTransferPartialConflicts","TestTransferZlibExactPayload",
        "TestTransferRecursiveAndMany","TestRunSyncSmallFileTransaction","TestSyncLinuxPinnedRoute",
        "TestPCActionSearchStaysWithinPairedScope","TestPCImageBatchFIFOAndJSON"}),
]
report = {}
for name,pattern,required in tests:
    run = subprocess.run(["/lab/"+name+".test","-test.v","-test.count=1","-test.run="+pattern,
                          "-test.shuffle=31","-test.timeout=360s"],env=env,stdin=subprocess.DEVNULL,
                         capture_output=True,timeout=380)
    text = run.stdout.decode("utf-8","replace")
    passed = [row.split()[2] for row in text.splitlines() if row.startswith("--- PASS: ")]
    missing = sorted(required.difference(passed))
    if missing or run.returncode or "--- SKIP: " in text or not text.rstrip().endswith("PASS"):
        print("\n".join(row for row in text.splitlines()
                        if not row.strip().startswith(("===", "--- PASS: ")))[-1800:])
        print(run.stderr.decode("utf-8","replace")[-500:])
        skipped = [s.strip() for s in text.splitlines() if "--- SKIP: " in s]
        raise RuntimeError((name,run.returncode,missing,skipped))
    report[name] = {"passed":len(passed),"skipped":0}
print("PC_GUEST_TESTS "+json.dumps(dict(uid=os.getuid(),no_nic=True,packages=report)),flush=True)
'''.encode()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runtime", help="existing local Linux QEMU runtime")
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    runtime = find_runtime(args.runtime)
    if runtime is None:
        print(json.dumps({"skipped": True, "reason": "QEMU Linux runtime not found"}))
        return 1 if args.runtime else 0
    with tempfile.TemporaryDirectory(prefix="pc-unit-") as temp:
        executables = {}
        for name, pkg in PROGRAMS.items():
            path = Path(temp) / (name + ".test")
            subprocess.run([args.go, "test", "-c", "-o", str(path), pkg], cwd=ROOT, check=True,
                           stdin=subprocess.DEVNULL, timeout=240, env=build_environment())
            executables[path.name] = path.read_bytes()
    result = run_guest(runtime, args.go, (), GUEST, MARK, executables=executables, timeout=620)
    result["tests_sha256"] = {key: hashlib.sha256(data).hexdigest() for key, data in executables.items()}
    print(json.dumps(result, indent=2))
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, RuntimeError, subprocess.SubprocessError, ValueError) as exc:
        raise SystemExit(f"pc Linux guest tests failed: {exc}") from None
