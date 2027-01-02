"""Exercise the archived pc sync and rebuilt CLI only in a disposable Linux guest."""

from __future__ import annotations

import argparse
import ast
import hashlib
import json
from pathlib import Path
import subprocess
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from pc_source_compare import DIGEST, SOURCE
from qemu_lab import ROOT, find_runtime, run_guest


MARK = "PC_SYNC_QEMU "
PROGRAMS = ("pc", "compute-gate", "station", "vm-agent")


def reference_bytes() -> bytes:
    raw = SOURCE.read_bytes()
    if SOURCE.is_symlink() or hashlib.sha256(raw).hexdigest() != DIGEST:
        raise ValueError("unexpected archived pc source")
    wanted = set("""
        Failed Offline Progress ProtoError _read_exact ask chunk_len cmd_sync digest_blocks encode
        fail_usage from_ranges human_size manifest_pages n_chunks native_cache native_check native_request
        native_status open_stream parse project_name_ok read_cache read_msg read_reply run_file run_streams
        run_sync safe save_cache scan_project send_project stream_error sync_blob sync_dir sync_file
        sync_ignore sync_path_ok sync_stamp tier_line upload_chunks valid_sync_text zlib_chunk
        CHUNK_MAX DIR_FLAGS FILE_TIMEOUT MAX_FRAME NOT_ONLINE NO_COMPUTE PRIVATE_NAMES PROGRESS_EVERY
        STATION STREAM_IDLE SYNC_ENTRIES SYNC_EXCLUDE SYNC_FILE SYNC_INLINE SYNC_PAGE SYNC_TOTAL
        SYNC_USAGE ZLIB_SAMPLE _UNSAFE
    """.split())
    lines = raw.splitlines(keepends=True)
    parts = [b"import base64, contextlib, fcntl, hashlib, json, os, re, secrets, socket, stat, struct",
             b"import sys, tempfile, threading, time, unicodedata, zlib"]
    for node in ast.parse(raw).body:
        start = node.lineno
        if isinstance(node, (ast.FunctionDef, ast.ClassDef)):
            names = {node.name}
            if names & wanted and node.decorator_list:
                decorators = [ast.unparse(x) for x in node.decorator_list]
                if node.name not in ("sync_dir", "sync_file") or decorators != ["contextlib.contextmanager"]:
                    raise ValueError("unexpected decorator in " + node.name)
                start = node.decorator_list[0].lineno
        elif isinstance(node, ast.Assign) and len(node.targets) == 1:
            names = {e.id for e in ast.walk(node.targets[0]) if isinstance(e, ast.Name)}
        else:
            continue
        if not names & wanted:
            continue
        if not names <= wanted or any(isinstance(x, (ast.Import, ast.ImportFrom)) for x in ast.walk(node)):
            raise ValueError("unexpected archived definition")
        wanted.difference_update(names)
        parts.append(b"".join(lines[start-1:node.end_lineno]))
    if wanted:
        raise ValueError("missing definitions " + str(sorted(wanted)))
    return b"\n".join(parts)


GUEST = r'''import contextlib, ctypes, hashlib, io, json, os, socket, subprocess, sys
from collections import Counter
from pathlib import Path

LAB = Path("/lab")
WORK = Path("/tmp/pc-sync")
BIN = {n.replace("-", "_"): LAB / n for n in ("pc", "station", "vm-agent", "compute-gate")}
CHUNK, INLINE = 8 << 20, 192 << 10
LARGE = (8 << 20) + 77

def check(ok, detail):
    if not ok:
        raise RuntimeError(detail)

if len(sys.argv) == 1:
    WORK.mkdir()
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.mount(b"tmpfs", bytes(WORK), b"tmpfs", ctypes.c_ulong(14), b"size=320m,mode=0700,uid=1000,gid=1000"):
        raise OSError(ctypes.get_errno(), "guest tmpfs mount")
    run = subprocess.run([sys.executable, "-IB", "-X", "utf8", __file__, "exercise"], cwd=WORK,
                         stdin=subprocess.DEVNULL, user=1000, group=1000, extra_groups=[],
                         umask=0o077, env=dict(os.environ, HOME=str(WORK), TMPDIR=str(WORK),
                                              GOMAXPROCS="2", GOMEMLIMIT="88MiB"))
    raise SystemExit(run.returncode)

def require_uid(pid):
    status = dict(s.split(":", 1) for s in Path(f"/proc/{pid}/status").read_text().splitlines())
    check(status["Uid"].split() == status["Gid"].split() == ["1000"] * 4 and
          not status["Groups"].split() and int(status["CapEff"], 16) == 0, "unexpected process identity")

require_uid(os.getpid())
check(os.listdir("/sys/class/net") == ["lo"] and WORK.stat().st_uid == 1000, "guest identity or network")
endpoints = set()

def restrict(event, args):
    if event == "subprocess.Popen":
        check(args[0] in set(map(str, BIN.values())), "unexpected program")
    elif event in ("os.system", "os.exec", "os.spawn", "socket.getaddrinfo"):
        raise RuntimeError(event)
    elif event == "socket.__new__":
        check(args[1] == socket.AF_UNIX, "only Unix sockets")
    elif event in ("socket.bind", "socket.connect"):
        check(args[1] in endpoints, "unexpected socket")

sys.addaudithook(restrict)
sys.path.insert(0, str(LAB))
import four_process_smoke as wiring
import sync_reference as original

def digest(path):
    with path.open("rb") as stream:
        return hashlib.file_digest(stream, "sha256").hexdigest()

def tree(base):
    return {p.relative_to(base).as_posix(): digest(p) if p.is_file() else "dir" for p in base.rglob("*")}

def audit_sync(work):
    """Validate each transaction, including the order of status, begin and finish."""
    rows = [json.loads(line) for line in (work / "gate-audit.jsonl").read_text().splitlines()]
    counts = Counter((r["request"], r["response"]) for r in rows)
    project = [r for r in rows if r["request"] == "sync.project"]
    ops = Counter(r["op"] for r in project)
    actions = []
    for row in rows:
        check(row["response"] != "error", ("rejected request", row))
        if row["request"] == "status":
            actions.append("status")
        if row["request"] == "sync.project" and row["op"] in ("begin", "plan", "abort", "commit"):
            actions.append(row["op"])
    endings = ("abort", "commit", "commit", "abort", "commit", "commit")
    expected = [op for end in endings for op in ("status", "begin", "plan", end)]
    check(actions == expected and counts["status", "reply"] == 6, ("command order", actions))
    pages = [r["entries"] for r in project if r["op"] == "manifest"]
    check(pages == [24, 5, 24, 5, 24, 5, 24, 4, 24, 4, 24, 6], ("manifest", pages))
    blocks = (LARGE + CHUNK - 1) // CHUNK
    check(counts["sync.put", "reply"] == 1 and counts["commit", "ok"] == 1
          and counts["chunk", "ok"] == blocks, ("frames", counts))
    check(ops["blob"] == 6 and len(ops) == 7, ("content", ops))
    commits = [r.get("commit_fields") for r in project if r["op"] == "commit"]
    check(commits == ["empty", "empty", "backup_dir", "empty"], ("unexpected commit receipts", commits))
    check(not any("commit_fields" in r for r in rows
                  if r["request"] != "sync.project" or r["op"] != "commit"), "receipt metadata on other operations")
    received = [(r["offset"], r["bytes"], r.get("final", False)) for r in project if r["op"] == "xfer.blob"]
    expected = [(start, min(INLINE, LARGE - start), start + INLINE >= LARGE)
                for start in range(0, LARGE, INLINE)]
    check(received == expected, ("VM content offsets", received))
    return dict(frames=ops, commit_fields=commits, manifest_pages=pages, statuses=counts["status", "reply"],
                data_chunks=blocks, progress=counts["commit", "progress"])


def exercise(client):
    work = WORK / client
    home = work / "local"
    cache = home / ".cache"
    source = home / "demo"
    guest = work / "vm-home/项目/demo"
    endpoint = work / "gate.sock"
    endpoints.add(str(endpoint))
    for path in (work, home, source, source / "文档", source / "dist", source / ".git"):
        path.mkdir()
    original.SOCKET = str(endpoint)
    os.environ.update(HOME=str(home), PC_SOCKET=str(endpoint), XDG_CACHE_HOME=str(cache))
    payload = (bytes(range(251)) * (LARGE // 251 + 1))[:LARGE]
    expected_digest = hashlib.sha256(payload).hexdigest()
    for path in ("a.bin", "文档/b.bin"):
        (source / path).write_bytes(payload)
    (source / "文档/内容.txt").write_text("v1\n")
    (source / ".pcignore").write_text("*.tmp\n!keep.tmp\n")
    (source / "discard.tmp").write_text("ignored")
    (source / "keep.tmp").write_text("keep")
    (source / "dist/generated").write_text("excluded")
    (source / ".git/HEAD").write_text("test-only")
    for i in range(23):
        (source / "文档" / f"p{i:02d}").write_text("repeat\n")
    del payload
    results = []

    def run(label, *args, reader=None):
        binary = reader or client
        if binary == "go":
            result = subprocess.run([str(BIN["pc"]), "sync", *args, str(source)], cwd=home, stdin=subprocess.DEVNULL,
                                    capture_output=True, timeout=220)
            code, output, err = result.returncode, result.stdout.decode(), result.stderr.decode()
        else:
            out, diag = io.StringIO(), io.StringIO()
            with contextlib.redirect_stdout(out), contextlib.redirect_stderr(diag):
                code = original.cmd_sync([*args, str(source)])
            output, err = out.getvalue(), diag.getvalue()
        check(code == 0, (label, binary, code, output, err[-500:]))
        # Only the backup suffix comes from the guest clock and transaction.
        if label == "changed":
            dirs = [s.split("已备份到 ", 1)[1] for s in output.splitlines() if "已备份到 " in s]
            check(len(dirs) == 1 and dirs[0].startswith("/home/dev/.pc/sync/盖掉之前/"), ("backup display", output))
            dest = Path(dirs[0]).relative_to("/home/dev")
            check(".." not in dest.parts and (work / "vm-home" / dest / "文档/内容.txt").read_bytes() == b"guest-edit\n",
                  "missing original content")
            output = output.replace(dirs[0], "<backup>")
        results.append((label, output))
        return output

    with wiring.running_stack(work, BIN, endpoint, cwd=work) as (vm, station, gate, cleanup):
        for program in (vm, station, gate):
            require_uid(program.pid)
        before = tree(guest)
        dry = run("dry", "--试运行")
        check(tree(guest) == before and "试运行" in dry and "5 份不同内容" in dry, ("dry run", dry))
        initial = run("first")
        check("传输 5 份内容" in initial, ("deduplication", initial))
        check(digest(guest / "a.bin") == digest(guest / "文档/b.bin") == expected_digest, "guest content")
        for path in ("discard.tmp", "dist", ".git"):
            check(not (guest / path).exists(), ("exclusion", path))
        check((guest / "keep.tmp").read_bytes() == b"keep", "ignore override")
        stored = tree(guest)
        repeated = run("repeat", reader="archived" if client == "go" else "go")
        check("传输 0 份内容" in repeated and tree(guest) == stored, ("repeat", repeated))
        (source / "文档/内容.txt").write_text("v2\n")
        (source / "keep.tmp").unlink()
        (guest / "文档/内容.txt").write_text("guest-edit\n")
        before = tree(guest)
        plan = run("conflict-plan", "--试运行")
        check(tree(guest) == before and "删除 1 项，备份 1 项" in plan, ("plan", plan))
        changed = run("changed")
        check("传输 1 份内容，删除 1 项" in changed and "  文档/内容.txt\n" in changed, ("changed", changed))
        check(not (guest / "keep.tmp").exists() and (guest / "文档/内容.txt").read_bytes() == b"v2\n", "changed content")
        result = run("git", "--带git")
        check((guest / ".git/HEAD").read_bytes() == b"test-only", ("git inclusion", result))
        final = tree(guest)
    check(cleanup["socket_removed"] and cleanup["relay_threads_stopped"]
          and cleanup["exit_codes"] == [0, 0, 0], cleanup)
    return dict(steps=results, digest=expected_digest, guest_tree=final, **audit_sync(work))


out = [exercise(client) for client in ("go", "archived")]
for name in ("steps", "digest", "guest_tree", "frames", "statuses", "data_chunks", "manifest_pages", "commit_fields"):
    check(out[0][name] == out[1][name], ("comparison", name, out[0][name], out[1][name]))
common = out[0]
report = dict(uid=os.getuid(), no_nic=True, steps=common["steps"], frames=common["frames"],
              manifest_pages=common["manifest_pages"], data_chunks=common["data_chunks"],
              commit_fields=[r["commit_fields"] for r in out],
              statuses=[r["statuses"] for r in out], progress=[r["progress"] for r in out],
              large_bytes=LARGE, sha256=common["digest"], final_entries=len(common["guest_tree"]),
              reference_match=True)
print("PC_SYNC_QEMU " + json.dumps(report, ensure_ascii=False), flush=True)
'''.encode()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runtime")
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    runtime = find_runtime(args.runtime)
    if runtime is None:
        print(json.dumps(dict(skipped=True, reason="QEMU Linux runtime not found")))
        return 1 if args.runtime else 0
    reference = reference_bytes()
    result = run_guest(runtime, args.go, PROGRAMS, GUEST, MARK, timeout=670,
                       files={"sync_reference.py": reference,
                              "four_process_smoke.py": (ROOT / "scripts/four_process_smoke.py").read_bytes()})
    result["source_sha256"] = DIGEST
    result["reference_sha256"] = hashlib.sha256(reference).hexdigest()
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, subprocess.CalledProcessError, subprocess.TimeoutExpired, RuntimeError, ValueError) as exc:
        raise SystemExit(f"pc sync guest failed: {exc}") from None
