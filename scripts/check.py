"""Run offline checks from any directory. Requires Python 3.10+ and Go 1.26+."""

import argparse
import os
from pathlib import Path
import subprocess
import sys
import tempfile

ROOT = Path(__file__).resolve().parents[1]
PACKAGES = "cmd gate internal mux pcagent proto station vmagent vmproto workspace wxbridge orca xfer".split()
PORTABLE = ("compute-gate", "station", "vm-agent")
TARGETS = {
    ("windows", "amd64"): PORTABLE,
    ("linux", "amd64"): (*PORTABLE, "pc-agent", "pc"),
    ("linux", "arm64"): (*PORTABLE, "pc-agent", "pc"),
}


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--quick", action="store_true", help="Skip cross-builds.")
    args = parser.parse_args()
    env = dict(os.environ)
    for key in ("GOOS", "GOARCH", "WSCOMPUTE_PDF_TEST_TOOLS", "WSCOMPUTE_DOC_TOOLS"):
        env.pop(key, None)
    env.update(
        CGO_ENABLED="0", GOENV="off", GOWORK="off", GOTOOLCHAIN="local",
        GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
        GOTELEMETRY="off", GOFLAGS="-buildvcs=false -trimpath -mod=readonly",
    )

    def run(*command, capture=False, **target):
        print("+", *target.values(), *command, flush=True)
        return subprocess.run(
            command, cwd=ROOT, env=env | target, check=True,
            stdout=subprocess.PIPE if capture else None,
        ).stdout

    pending = run("gofmt", "-l", *PACKAGES, "scripts/testdata/orca", capture=True)
    if pending:
        raise SystemExit("Run gofmt on these files\n" + os.fsdecode(pending))
    run(sys.executable, "-B", "scripts/orca_tool_test.py")
    run("go", "test", "-count=1", "./...")
    run("go", "vet", "./...", "./scripts/testdata/orca")
    if not args.quick:
        with tempfile.TemporaryDirectory(prefix="wscompute-build-") as tmp:
            for (system, arch), names in TARGETS.items():
                output = Path(tmp) / f"{system}-{arch}"
                output.mkdir()
                run("go", "build", "-o", str(output), *(f"./cmd/{n}" for n in names),
                    GOOS=system, GOARCH=arch)
    print("Checks passed.")


if __name__ == "__main__":
    try:
        main()
    except (OSError, subprocess.CalledProcessError) as exc:
        raise SystemExit(str(exc)) from None
