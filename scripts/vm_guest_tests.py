"""Cross-compile the guest configuration and job tests and run them as UID 1000 in RAM."""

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

MARK = "VM_GUEST_TESTS "
GUEST = r'''import json, os, subprocess
from pathlib import Path

if os.listdir("/sys/class/net") != ["lo"]:
    raise RuntimeError("unexpected network interface")
home = Path("/tmp/test-user")
home.mkdir(mode=0o700)
os.chown(home, 1000, 1000)
run = subprocess.run(["/lab/vmagent.test", "-test.v", "-test.timeout=180s", "-test.shuffle=31",
         "-test.run=^Test.*(APT|ToolProxy|Toolchain|ToolArchive|ToolDownload|ExtractTar|ArchiveMember|Maven|Gradle|Environment|RestoreMarker|ProxyTarget|ProxyRequest)"],
         stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
         cwd=home, env=dict(HOME=str(home), PATH="/usr/bin:/bin", GOMAXPROCS="1", LANG="C.UTF-8"),
         user=1000, group=1000, extra_groups=[], umask=0o077, timeout=210)
out = run.stdout.decode("utf-8","replace")
def cases(prefix):
    return [s.split()[2] for s in out.splitlines() if s.startswith(prefix)]
passed = cases("--- PASS: ")
skipped = cases("--- SKIP: ")
expected = {"TestToolProxyReference", "TestAPTInstallSequence", "TestGuestEnvironmentQuery",
            "TestAPTRecoveryStateAndOwnerEvents", "TestAPTRecoveryDecodeGuards", "TestAPTRecoveryReopen",
            "TestAPTRecoveryRetry", "TestAPTRecoverySaveFailure", "TestAPTRecoveryRejectsUnsafeFiles",
            "TestAPTRecoveryProcessLock",
            "TestToolProxyGuardedUpdate","TestGuestToolProxySetup","TestAPTPendingFailureRetryAndReopen",
            "TestToolDownloadTransport", "TestToolArchivePublish", "TestLinuxToolchainRunnerAcceptsXZCatalogPin",
            "TestToolArchiveLinksForwardExtraction", "TestToolArchiveLinksRejectZip",
            "TestToolArchiveAtomicPublish", "TestToolArchiveLockedInstall", "TestToolArchiveIndexRepair",
            "TestToolArchiveRemoveCommitAndReopen", "TestToolArchiveRemoveConcurrent", "TestToolArchiveRemoveRollback"}
if run.returncode or expected.difference(passed) or not out.rstrip().endswith("PASS"):
    print("\n".join(s for s in out.splitlines() if not s.strip().startswith(("===", "--- PASS: "))))
    raise RuntimeError(("guest regression failed",run.returncode,sorted(expected.difference(passed))))
if any(line.strip().startswith("--- SKIP: ") for line in out.splitlines()):
    raise RuntimeError(("guest cases were skipped", [s.strip() for s in out.splitlines() if "--- SKIP: " in s]))
print("VM_GUEST_TESTS " + json.dumps(dict(no_nic=True, uid=1000, umask="0077",
    passed=len(passed), skipped_tests=skipped, guard_links=True)),flush=True)
'''.encode()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runtime")
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    runtime = find_runtime(args.runtime)
    if runtime is None:
        print(json.dumps({"skipped": True, "reason": "QEMU Linux runtime not found"}))
        return int(bool(args.runtime))
    with tempfile.TemporaryDirectory(prefix="vm-guest-tests-") as temp:
        binary = Path(temp) / "vmagent.test"
        subprocess.run([args.go, "test", "-c", "-o", str(binary), "./vmagent"], cwd=ROOT,
                       check=True, env=build_environment())
        payload = binary.read_bytes()
    result = run_guest(runtime, args.go, (), GUEST, MARK, executables={"vmagent.test": payload}, timeout=240)
    result["test_sha256"] = hashlib.sha256(payload).hexdigest()
    print(json.dumps(result, indent=2))
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, subprocess.SubprocessError, ValueError, RuntimeError) as exc:
        raise SystemExit(f"VM guest tests failed: {exc}") from None
