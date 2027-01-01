"""Compare the two local station controllers using only disposable state.

--source optionally verifies the recovered Go files against a retained source
tree. External source is read as bytes only. Only repository binaries are built.
"""

from __future__ import annotations

import argparse
from datetime import datetime
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile


ROOT = Path(__file__).resolve().parents[1]
COMMANDS = ("compute-station-live", "compute-station")
IMPORTS = re.compile(rb"^import \(\n(.*?)^\)\n", re.M | re.S)
AUDIT = re.compile(rb'{"action":"(pause|resume|stop)","at":"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ)"}\n')


def check(condition, reason):
    if not condition:
        raise RuntimeError(reason)


def sources(folder):
    check(folder.is_dir(), f"missing source directory: {folder}")
    return {p.relative_to(folder).as_posix(): p.read_bytes() for p in folder.rglob("*.go")}


def related_mains(source):
    # Source provenance only. Neither the gateway nor pc is built or invoked.
    hashes = {}
    for name in ("compute-gate", "pc"):
        for scope, main in (("source", source / "cmd" / name / "main.go"),
                            ("repository", ROOT / "cmd" / name / "main.go"),
                            ("repository", ROOT / "cmd" / (name + "-live") / "main.go")):
            if main.is_file():
                hashes[f"{scope}/{main.parent.name}"] = hashlib.sha256(main.read_bytes()).hexdigest()
    return hashes


def verify_sources(source):
    original = sources(source / "cmd/compute-station")
    live = sources(ROOT / "cmd/compute-station-live")
    check(len(original) == 19 and original.keys() == live.keys(), "station command file set changed")
    moved, sorted_imports = [], []
    for name in sorted(original):
        before, after = original[name], live[name]
        if before == after:
            continue
        # Compare every byte outside import blocks, including build tags.
        remapped = IMPORTS.sub(lambda m: m[0].replace(b'"compute-station/internal/',
                                                     b'"wscompute/internal/recoveredstation/'), before)
        if remapped == after:
            moved.append(name)
        else:
            ordered = IMPORTS.sub(lambda m: b"import (\n" + b"".join(sorted(m[1].splitlines(True))) + b")\n",
                                  remapped)
            check(ordered == after, f"non-import difference: {name}")
            sorted_imports.append(name)
    check(moved == ["cedar.go", "jobs.go", "main.go"] and
          sorted_imports == ["cedar_test.go", "d30_test.go", "junction_windows_test.go"],
          "unexpected import changes")
    internal = sources(source / "internal")
    recovered = sources(ROOT / "internal/recoveredstation")
    packages = sorted({name.split("/")[0] for name in recovered})
    check(packages == ["cedarcsv", "cedarquant", "cmdguard", "fence", "mcpauth", "proto", "spool"]
          and len(recovered) == 16 and internal.keys() == recovered.keys(),
          "internal package set changed")
    for name, data in recovered.items():
        check(internal.get(name) == data, f"internal mismatch: {name}")
    offline = sources(ROOT / "cmd/compute-station")
    for data in (*original.values(), *live.values(), *offline.values(), *recovered.values()):
        check(b'"compute-station/internal/cmdguard"' not in data and
              b'"wscompute/internal/recoveredstation/cmdguard"' not in data,
              "station cmdguard dependency changed")
    return {"command_identical": len(live) - len(moved) - len(sorted_imports),
            "imports_only": moved, "imports_and_sort": sorted_imports,
            "internal_identical": len(recovered), "internal_packages": packages,
            "internal_omitted": sorted(internal.keys() - recovered.keys()),
            "related_main_sha256": related_mains(source),
            "source_main_sha256": hashlib.sha256(original["main.go"]).hexdigest(),
            "live_main_sha256": hashlib.sha256(live["main.go"]).hexdigest()}


def exercise(binary, root):
    # The child inherits no station settings, SSH agent or user profile.
    env = {key: str(root) for key in ("HOME", "USERPROFILE", "LOCALAPPDATA", "APPDATA",
                                      "XDG_CACHE_HOME", "TMP", "TEMP", "TMPDIR")}
    if os.name == "nt":
        env["SystemRoot"] = os.environ["SystemRoot"]
    root.mkdir()
    steps = []

    def sequence(name, seed, actions, *, invalid=False, block_audit=False):
        state = root / name
        control, audit = state / "control.json", state / "audit-human.jsonl"
        if seed is not None:
            state.mkdir()
            control.write_bytes(seed)
        if block_audit:
            audit.mkdir(parents=True)
        history = b""
        for action in actions:
            check(action in ("pause", "resume", "stop"), "non-control command")
            result = subprocess.run([binary, action], cwd=root, stdin=subprocess.DEVNULL,
                                    env=dict(env, COMPUTE_STATION_STATE_DIR=str(state)),
                                    capture_output=True, timeout=10)
            context = f"{binary.name} {name} {action}"
            failed = invalid or block_audit
            check(result.returncode == int(failed) and not result.stdout, context + " exit or output")
            check(result.stderr.startswith(b"compute-station: ") if failed else not result.stderr,
                  context + " diagnostic")
            check(b"INPUT_MARKER" not in result.stderr, context + " echoed input")
            data = control.read_bytes()
            check(set(state.iterdir()) == ({control} if invalid else {control, audit}),
                  context + " unexpected files")
            if invalid:
                check(data == seed, context + " changed invalid state")
            elif block_audit:
                check(data == b'{"paused":false,"stopped":true}\n', context + " uncommitted stop")
                audit.rmdir()  # retry the same action with audit storage restored
                block_audit = False
            else:
                current = audit.read_bytes()
                entry = AUDIT.fullmatch(current[len(history):])
                check(current.startswith(history) and entry and entry[1] == action.encode(),
                      context + " audit append or format")
                datetime.strptime(entry[2].decode(), "%Y-%m-%dT%H:%M:%SZ")
                history = current
            # Time varies between processes. Each audit append was checked above.
            steps.append((name, action, result.returncode, data))

    sequence("repeat", None, ("pause", "pause", "stop", "stop", "resume", "resume", "pause"))
    sequence("new-resume", None, ("resume",))
    sequence("new-stop", None, ("stop",))
    sequence("unknown", b'{"paused":true,"extra":{"old":1}}', ("stop", "resume"))
    sequence("partial", b'{"Stopped":true,"paused":null}', ("resume",))
    sequence("duplicate", b'{"paused":false,"paused":true}', ("stop",))
    sequence("null", b'null', ("pause",))
    for i, bad in enumerate((b'', b'{}{}', b'{"paused":"INPUT_MARKER"}', b'{"stopped":1}', b'[]')):
        sequence(f"invalid-{i}", bad, ("stop",), invalid=True)
    sequence("audit-failure", None, ("stop", "stop"), block_audit=True)
    return steps


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--source", type=Path, help="retained netns-egress-infra/compute-station directory")
    parser.add_argument("--go", default="go", help="local Go compiler")
    args = parser.parse_args()
    evidence = verify_sources(args.source) if args.source else "skipped (no --source)"
    build_env = dict(os.environ, GOENV="off", GOWORK="off", GOTOOLCHAIN="local", GOPROXY="off",
                     GOSUMDB="off", GOVCS="*:off", CGO_ENABLED="0", GOFLAGS="")
    for key in ("GOOS", "GOARCH"):
        build_env.pop(key, None)  # build runnable host binaries even in a cross-build shell
    with tempfile.TemporaryDirectory(prefix="station-compare-") as tmp:
        base = Path(tmp).resolve()
        results = []
        for name in COMMANDS:
            binary = base / (name + (".exe" if os.name == "nt" else ""))
            subprocess.run([args.go, "build", "-mod=readonly", "-buildvcs=false", "-trimpath",
                            "-o", binary, "./cmd/" + name], cwd=ROOT, env=build_env, check=True)
            results.append(exercise(binary, base / (name + "-cases")))
        for a, b in zip(*results, strict=True):
            check(a == b, f"control mismatch for {a[0]} {a[1]}")
    print(json.dumps({"source": evidence, "controllers": COMMANDS, "steps_per_controller": len(results[0]),
                      "matched": True}, indent=2))


if __name__ == "__main__":
    main()
