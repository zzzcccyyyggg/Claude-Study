"""Verify both offline packages against this checkout and optionally rebuild in a clean directory."""

import argparse
from contextlib import redirect_stdout
import hashlib
import io
import json
import os
from pathlib import Path
import stat
import subprocess
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from package_source import ARCHIVE, DIST, REQUIRED, ROOT, sources
from package_windows import EXAMPLES, NAME, PROGRAMS, assemble

# Expected actions are deliberately independent of each demo's input.
# Include denials and retries so an all-success response cannot pass.
ACTIONS = {
    "archives": "forward assistant completed assistant outbox drained drained archive-list unsent notice "
                "ack advanced bridge-tick archive-list status",
    "runtime": "seen-load seen-load bridge-tick seen-export flushed assistant notice ack runtime-status "
               "completed runtime-status assistant flushed outbox ack runtime-status status",
    "cycle": "bridge-tick bridge-tick bridge-tick bridge-tick assistant-status notice bridge-tick "
             "completed bridge-tick outbox bridge-tick status",
    "inbound": "buffer buffer buffer flushed assistant notice ack completed assistant flushed outbox ack reply status",
    "terminal": "reply reply forward assistant reply reply reply assistant reply",
    "lifecycle": "admin admin admin panel-api admin panel-api admin",
}


def need(ok, what):
    if not ok:
        raise ValueError(what)


def sha(data):
    return hashlib.sha256(data).hexdigest()


def file_digest(path):
    digest = hashlib.sha256()
    with path.open("rb") as src:
        for chunk in iter(lambda: src.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def checked_package(name):
    digest = file_digest(DIST / name)
    need((DIST / (name + ".sha256")).read_bytes() == f"{digest}  {name}\n".encode("ascii"),
         f"checksum mismatch for {name}")
    return digest


def check_members(z, names):
    members = z.infolist()
    # Exact names and order also reject duplicates, absolute paths and traversal.
    need([m.filename for m in members] == ["Claude-Study/" + n for n in names],
         "archive contents or order differ from the package manifest")
    for m in members:
        need(m.create_system == 3 and m.external_attr >> 16 == (stat.S_IFREG | 0o644)
             and m.date_time == (1980, 1, 1, 0, 0, 0) and not (m.flag_bits & 1),
             f"unexpected archive entry metadata for {m.filename}")


def git_blobs(names):
    # Compare the raw bytes, including line endings. Git diff may hide CRLF
    # changes due to text attributes even though ZIP payloads would differ.
    records = subprocess.check_output(["git", "ls-files", "--stage", "-z", "--"], cwd=ROOT)
    index = {}
    for rec in records.rstrip(b"\0").split(b"\0"):
        header, path = rec.split(b"\t", 1)
        mode, oid, stage = header.decode("ascii").split()
        name = path.decode("utf-8")
        need(stage == "0" and name not in index, f"unresolved Git index entry for {name}")
        need(mode == "100644" and len(oid) in (40, 64), f"unexpected Git entry for {name}")
        index[name] = oid
    need(names == sorted(index), "source archive membership differs from Git index")
    return index


def check_source(names, dest, index=None):
    with zipfile.ZipFile(DIST / ARCHIVE) as z:
        check_members(z, names)
        for name in names:
            data = (ROOT / name).read_bytes()
            if index is not None:
                object_id = index[name]
                kind = "sha1" if len(object_id) == 40 else "sha256"
                h = hashlib.new(kind, usedforsecurity=False)
                h.update(f"blob {len(data)}\0".encode("ascii"))
                h.update(data)
                need(h.hexdigest() == object_id, f"source bytes differ from Git index for {name}")
            member = "Claude-Study/" + name
            need(z.getinfo(member).file_size == len(data) and z.read(member) == data,
                 f"source differs from checkout for {name}")
            if dest is not None:
                target = dest / name
                target.parent.mkdir(parents=True, exist_ok=True)
                with target.open("xb") as stream:
                    stream.write(data)


def check_windows(source_digest):
    with zipfile.ZipFile(DIST / NAME) as z:
        # Constrain the entry list and sizes before inspecting any packaged data.
        expected = assemble({p: b"" for p in PROGRAMS}, source_digest)
        check_members(z, expected)
        for m in z.infolist():
            need(0 < m.file_size <= 128 << 20, f"invalid size for {m.filename}")
        programs = {p: z.read(f"Claude-Study/{p}.exe") for p in PROGRAMS}
        for name, data in programs.items():
            need(data[:2] == b"MZ" and len(data) >= 64, f"missing executable for {name}")
            offset = int.from_bytes(data[60:64], "little")
            need(data[offset:offset + 6] == b"PE\x00\x00\x64\x86", f"expected x64 PE for {name}")
        for name, data in assemble(programs, source_digest).items():
            need(z.read("Claude-Study/" + name) == data, f"Windows payload mismatch for {name}")
        return len(expected)


def smoke_windows(path):
    # Called only after byte-identical rebuild from the checked local sources.
    root = path / "portable"
    root.mkdir()
    with zipfile.ZipFile(path / "dist" / NAME) as z:
        for name in PROGRAMS:
            (root / (name + ".exe")).write_bytes(z.read("Claude-Study/" + name + ".exe"))
        need(ACTIONS.keys() == EXAMPLES.keys(), "example checks out of date")
        samples = {label: z.read("Claude-Study/" + label + ".jsonl") for label in EXAMPLES}

    def run(name, *args, stdin=b""):
        return subprocess.run([root / (name + ".exe"), *args], cwd=root, check=True, input=stdin,
                              stdout=subprocess.PIPE, timeout=90).stdout.decode("utf-8").strip()

    plan = json.loads(run("workspace-ctl", "--offline", "compute", "status", "ws02"))
    need(plan["ok"] and plan["mode"] == "offline-plan" and plan["hostEffects"] == "none",
         "workspace plan check failed")
    need(run("wxbridge", "--home", str(root / "wx"), "version").startswith("wxbridge "), "bridge check failed")
    need(run("compute-station", "--version").startswith("compute-station "), "station control check failed")
    counts = {}
    for label, sample in samples.items():
        replies = run("station", "-offline-zones", stdin=sample)
        events = [json.loads(line) for line in replies.splitlines()]
        need(len(events) == len(sample.splitlines()) and all(isinstance(e, dict) and "error" not in e for e in events),
             f"invalid station replies for {label}")
        need([e.get("action") for e in events] == ACTIONS[label].split(), f"unexpected actions for {label}")
        if label == "archives":
            need([e.get("status") for e in events if e["action"] == "drained"] == ["retry", "failed"],
                 "archive retry sequence changed")
        if label == "lifecycle":
            need([e.get("ok") for e in events] == [True, False, True, True, True, True, True]
                 and events[1].get("code") == 6 and events[3].get("status") == events[5].get("status") == 200,
                 "lifecycle failure or recovery changed")
        counts[label] = len(events)
    return counts


def check_portable_sessions(root):
    # Reuse only the exact station.exe extracted from the checked rebuild.
    # These flows need mutable stores and several fresh processes, unlike
    # the six single-process JSONL samples included in the Windows package.
    from assistant_file_results import exercise as file_results
    from wechat_comm_profiles import exercise as comm_profiles
    from assistant_query_extrema import exercise as query_extrema
    from assistant_vm_capacity import exercise as vm_capacity
    from assistant_lost_jobs import exercise as lost_jobs
    from wechat_missing_channel import exercise as missing_channel
    from wechat_group_restart import exercise as group_restart
    from wechat_group_mention import exercise as group_mention
    from workspace_file_service_replay import exercise as file_service
    from wechat_group_delivery import exercise as group_delivery
    from assistant_table_calendar import exercise as table_calendar
    from wechat_echo_compare import exercise as echo
    from assistant_table_receipts import exercise as table_receipts
    from wechat_private_notices import exercise as private_notices
    from wechat_paused_outputs import exercise as paused_outputs
    from wechat_recovery_hints import exercise as recovery_hints

    checks = {}
    for label, exercise, expected in (("file_results", file_results, (84, 7)),
                                      ("comm_profiles", comm_profiles, (77, 5)),
                                      ("query_extrema", query_extrema, (56, 3)),
                                      ("vm_capacity", vm_capacity, (247, 6)),
                                      ("lost_jobs", lost_jobs, (184, 10)),
                                      ("missing_channel", missing_channel, (109, 6)),
                                      ("group_restart", group_restart, (103, 15)),
                                      ("group_mention", group_mention, (136, 18)),
                                      ("file_service", file_service, (93, 8)),
                                      ("group_delivery", group_delivery, (185, 23)),
                                      ("table_calendar", table_calendar, (33, 3)),
                                      ("echo", echo, (191, 29)),
                                      ("table_receipts", table_receipts, (76, 6)),
                                      ("private_notices", private_notices, (303, 33)),
                                      ("paused_outputs", paused_outputs, (138, 14)),
                                      ("recovery_hints", recovery_hints, (91, 18))):
        folder = root / label
        folder.mkdir()
        with redirect_stdout(io.StringIO()):
            actual = exercise(root / "station.exe", folder)
        need(actual == expected, f"unexpected portable flow counts for {label}")
        checks[label] = dict(events=actual[0], sessions=actual[1])
    return checks


def main():
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("--rebuild", action="store_true",
                   help="Build both packages in a temporary source tree. Also smoke-test rebuilt programs on Windows.")
    p.add_argument("--git", action="store_true", help="Require the exact paths and bytes staged in the local Git index.")
    args = p.parse_args()
    from verify_scenarios import verify as verify_scenarios
    scenarios = verify_scenarios()
    names = sorted(sources(ROOT))
    need(REQUIRED.issubset(names), "required source files missing")
    index = git_blobs(names) if args.git else None
    digests = {name: checked_package(name) for name in (ARCHIVE, NAME)}
    summary = dict(sha256=digests, source_files=len(names), scenario_manifest=scenarios, git=args.git, rebuilt=False, windows_smoke=False)
    with tempfile.TemporaryDirectory(prefix="verify-study-") as tmp:
        root = Path(tmp).resolve() / "Claude-Study"
        check_source(names, root if args.rebuild else None, index)
        summary["windows_files"] = check_windows(digests[ARCHIVE])
        if args.rebuild:
            subprocess.run([sys.executable, "-B", "-X", "utf8", "scripts/package_windows.py"], cwd=root,
                           check=True, stdout=sys.stderr, timeout=900)
            for name, digest in digests.items():
                need(file_digest(root / "dist" / name) == digest, f"rebuild differs for {name}")
            summary["rebuilt"] = True
            if os.name == "nt":
                summary["scenarios"] = smoke_windows(root)
                summary["station_replies"] = sum(summary["scenarios"].values())
                summary["portable_sessions"] = check_portable_sessions(root / "portable")
                from owner_http_smoke import exercise as owner_smoke
                owner = owner_smoke(root / "portable" / "station.exe")
                need(owner["ok"] and owner["processes"] == owner["cleaned"] == 3 and owner["pages"] == 4
                     and owner["original_paths"] == 18, "owner HTTP checks incomplete")
                summary["owner_http"] = owner
                summary["windows_smoke"] = True
    print(json.dumps(summary, indent=2))


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError, KeyError, subprocess.SubprocessError, zipfile.BadZipFile) as exc:
        raise SystemExit(f"Release verification failed: {exc}") from None
