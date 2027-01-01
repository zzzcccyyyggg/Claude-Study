"""Interrupt an offline session writer at two verified commit boundaries."""

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile


ROOT = Path(__file__).resolve().parents[1]
TESTS = {
    "TestSessionInterruptIncomingBeforeRename": "incoming",
    "TestSessionInterruptCommittedAck": "ack",
}


def write_overlay(work):
    """Return an overlay for a local or guest go test build. Keep work alive until it finishes."""
    source = ROOT / "wxbridge/store.go"
    fixture = ROOT / "cmd/station/testdata/session_interrupt_test.go"
    virtual = ROOT / "cmd/station/zz_session_interrupt_test.go"
    if source.is_symlink() or fixture.is_symlink() or virtual.exists():
        raise RuntimeError("unexpected session probe inputs")
    text = source.read_text(encoding="utf-8")
    entry = "func (s *Store) replace(name string, raw []byte) error {"
    create = "if err := s.create(s.tmp, raw); err != nil {"
    rename = "\tif err := s.root.Rename(s.tmp, name); err != nil {"
    if (any(text.count(part) != 1 for part in (entry, create, rename))
            or not text.index(entry) < text.index(create) < text.index(rename)
            or "SessionTestBeforeRename" in text):
        raise RuntimeError("store replacement path changed, review the probe position")
    # Inject only a callback into this temporary test build. A regular
    # station binary has no extra environment options, phases or controls.
    gate = ('\tif name == "session.json" && SessionTestBeforeRename != nil {\n'
            '\t\tSessionTestBeforeRename(raw)\n'
            '\t}\n')
    text = text.replace(rename, gate + rename) + "\nvar SessionTestBeforeRename func([]byte)\n"
    work = Path(work).resolve()
    instrumented = work / "store_probe.go"
    overlay = work / "session_overlay.json"
    instrumented.write_text(text, encoding="utf-8")
    overlay.write_text(json.dumps({"Replace": {
        str(source): str(instrumented), str(virtual): str(fixture)
    }}), encoding="utf-8")
    return overlay


def exercise(go="go", check_linux=False):
    env = dict(os.environ)
    for name in ("GOOS", "GOARCH", "WSCOMPUTE_SESSION_INTERRUPT_CHILD"):
        env.pop(name, None)
    env.update(CGO_ENABLED="0", GOENV="off", GOWORK="off", GOTOOLCHAIN="local", GOPROXY="off",
               GONOPROXY="none", GOSUMDB="off", GOVCS="*:off", GOTELEMETRY="off",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    with tempfile.TemporaryDirectory(prefix="session-cut-") as tmp:
        work = Path(tmp)
        overlay = write_overlay(work)
        cmd = [go, "test", "-overlay", str(overlay)]
        proc = subprocess.run([*cmd, "-count=1", "-timeout=120s", "-run", "^TestSessionInterrupt",
                               "-json", "./cmd/station"], cwd=ROOT, env=env, stdout=subprocess.PIPE)
        if proc.returncode:
            sys.stderr.buffer.write(proc.stdout)
            proc.check_returncode()
        passed, verified = [], []
        for event in map(json.loads, proc.stdout.splitlines()):
            name = event.get("Test")
            if not name:
                continue
            if event["Action"] == "pass":
                passed.append(name)
            if event["Action"] == "output" and name in TESTS:
                if event["Output"].rstrip().endswith(f"session-interrupt {TESTS[name]} verified"):
                    verified.append(name)
        if sorted(TESTS) != sorted(passed) or sorted(passed) != sorted(verified):
            raise RuntimeError("missing, skipped or duplicate interruption test")
        if check_linux:
            subprocess.run([*cmd, "-c", "-o", str(work / "station.test"), "./cmd/station"], cwd=ROOT,
                           env=dict(env, GOOS="linux", GOARCH="amd64"), check=True)
    return dict(verified=len(verified), phases=sorted(TESTS.values()), linux_amd64_compiled=check_linux)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go")
    parser.add_argument("--check-linux", action="store_true", help="also compile the Linux amd64 test binary")
    args = parser.parse_args()
    print(json.dumps(exercise(args.go, args.check_linux)))
