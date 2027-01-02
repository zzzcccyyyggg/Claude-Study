"""Compare direct pc put/get with the archived file commands in a no-NIC guest.

Only the disposable guest runs the archived functions. Both clients receive
independent, identical fixtures and a fresh three-daemon offline stack.
"""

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


MARK = "PC_TRANSFER_QEMU_SMOKE "
PROGRAMS = ("pc", "compute-gate", "station", "vm-agent")


WORKSPACE = ROOT / "recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl"
WS_STATUS = {
    "compute.py": "64a56d81ca42b173f0b072c7fbb41d94e7ea488abe61ab35b141bcefe08597db",
    "computeproto.py": "55e14ba35a508805dc68467c9f4e3c90d431ca3acd91e9b85e1d643f607854b5",
}


def definitions(source: Path, digest: str, wanted: set[str], imports: bytes) -> bytes:
    if source.is_symlink() or not source.is_file():
        raise ValueError("unexpected archived source")
    raw = source.read_bytes()
    if hashlib.sha256(raw).hexdigest() != digest:
        raise ValueError("changed archived source")
    wanted = wanted.copy()
    lines = raw.splitlines(keepends=True)
    parts = [imports]
    for node in ast.parse(raw).body:
        if isinstance(node, (ast.FunctionDef, ast.ClassDef)):
            name = node.name
        elif isinstance(node, ast.Assign) and len(node.targets) == 1 and isinstance(node.targets[0], ast.Name):
            name = node.targets[0].id
        else:
            continue
        if name in wanted:
            wanted.remove(name)
            if getattr(node, "decorator_list", None) or any(isinstance(n, (ast.Import, ast.ImportFrom)) for n in ast.walk(node)):
                raise ValueError(f"unexpected decorator or import in {name}")
            parts.append(b"".join(lines[node.lineno - 1:node.end_lineno]))
    if wanted:
        raise ValueError(f"missing archived definitions: {sorted(wanted)}")
    return b"\n".join(parts)


def reference_files() -> dict[str, bytes]:
    # Only these pinned functions run, in the disposable no-NIC guest.
    # Host account lookup, credential files and service setup are excluded.
    wanted = set("""
        ProtoError Offline Failed safe encode _read_exact read_msg request ask norm show human_size
        JOB_STATES job_line cmd_jobs
        parse fail_usage run_file file_sha256 n_chunks chunk_len from_ranges to_ranges Progress
        open_stream stream_error read_reply run_streams many cmd_put put_single zlib_chunk unzlib_chunk
        precheck_room put_one upload_chunks walk_local Tally put_tree cmd_get get_single GetBudget
        get_one name_ok walk_remote get_tree MAX_FRAME TIMEOUT FILE_TIMEOUT NO_COMPUTE NOT_ONLINE
        _UNSAFE INLINE_MAX CHUNK_MAX GET_MAX STREAM_IDLE PROGRESS_EVERY PART ZLIB_SAMPLE
        PRECHECK_MIN MAX_TREE _BAD_NAME cmd_vm_file vm_guest_path valid_sync_text native_request
        native_check native_status tier_line windows_file_ok rel_ok
    """.split())
    cli = definitions(SOURCE, DIGEST, wanted,
                      b"import base64, hashlib, json, os, re, secrets, shutil, socket, stat, struct, sys, threading, time, zlib\n")
    frames = definitions(WORKSPACE / "computeproto.py", WS_STATUS["computeproto.py"],
                         set("MAX_FRAME ProtoError encode _read_exact read_msg request".split()),
                         b"import json, socket, struct\n")
    status = definitions(WORKSPACE / "compute.py", WS_STATUS["compute.py"], {"_query_gate", "_gate_body"},
                         b"import archived_frames as computeproto\n")
    return {"reference.py": cli, "archived_frames.py": frames, "archived_status.py": status,
            "four_process_smoke.py": (ROOT / "scripts/four_process_smoke.py").read_bytes()}


GUEST = r'''import contextlib, ctypes, hashlib, io, json, os, re, socket, socketserver, struct, subprocess, sys, threading, time, zlib
from collections import Counter
from pathlib import Path
from tempfile import TemporaryDirectory

LAB = Path("/lab")
ROOT = Path("/tmp/transfer")
BIN = {name.replace("-","_"):LAB/name for name in ("pc","compute-gate","station","vm-agent")}
CHUNK, BUDGET = 8 << 20, 100_000_000
LARGE = CHUNK + (96 << 10) + 17

def check(ok, message):
    if not ok:
        raise RuntimeError(message)

if len(sys.argv) == 1:
    # initramfs rootfs may report zero available blocks. Use an actual
    # bounded RAM filesystem so both clients exercise their statfs reserve.
    ROOT.mkdir()
    libc = ctypes.CDLL(None, use_errno=True)
    if libc.mount(b"tmpfs", bytes(ROOT), b"tmpfs", ctypes.c_ulong(14),
                  b"size=384m,mode=0700,uid=1000,gid=1000") != 0:
        raise OSError(ctypes.get_errno(), "guest tmpfs mount")
    p = subprocess.run([sys.executable,"-IB","-X","utf8",__file__,"exercise"], cwd=ROOT,
                       stdin=subprocess.DEVNULL, user=1000, group=1000, extra_groups=[],
                       umask=0o077, env=dict(os.environ, HOME=str(ROOT), GOMAXPROCS="1", GOMEMLIMIT="72MiB"))
    raise SystemExit(p.returncode)

def process_uid(pid):
    fields = dict(line.split(":",1) for line in Path(f"/proc/{pid}/status").read_text().splitlines())
    for key in ("Uid","Gid"):
        check(fields[key].split() == ["1000"]*4, ("wrong guest identity",key))
    check(not fields["Groups"].split() and int(fields["CapEff"],16) == 0, "unexpected guest privilege")
    return int(fields["Uid"].split()[0])

uid = process_uid(os.getpid())
check(os.listdir("/sys/class/net") == ["lo"] and ROOT.stat().st_uid == uid, "guest isolation")
endpoints = set()
def restrict(event, args):
    if event == "subprocess.Popen":
        check(args[0] in set(map(str,BIN.values())), "unexpected executable")
    elif event in ("os.system","os.exec","os.spawn","socket.getaddrinfo"):
        raise RuntimeError("unexpected host operation")
    elif event == "socket.__new__":
        check(args[1] == socket.AF_UNIX, "expected a local socket")
    elif event in ("socket.bind","socket.connect"):
        check(args[1] in endpoints, "unapproved socket")

sys.addaudithook(restrict)
sys.path.insert(0, str(LAB))
import four_process_smoke as wiring
import reference, archived_status
from types import SimpleNamespace

def digest(data):
    return hashlib.sha256(data).hexdigest()

def file_digest(path):
    with path.open("rb") as f:
        return hashlib.file_digest(f, "sha256").hexdigest()

def exact(src, n, eof=False):
    data = bytearray()
    while len(data) < n:
        part = src.recv(n-len(data))
        if not part and eof and not data:
            return None
        check(part, "short frame")
        data.extend(part)
    return data

def read_message(src, eof=False):
    head = exact(src, 4, eof)
    if head is None:
        return None
    size, = struct.unpack(">I", head)
    check(0 < size <= (1 << 20), "invalid frame size")
    raw = exact(src, size)
    msg = json.loads(raw)
    return head + raw, msg["t"], msg.get("body") or {}

def block(src, head):
    i = head["i"]
    check(i in (0,1) and head.get("z") == "zlib", ("unexpected block or codec",i))
    expected = min(CHUNK, LARGE-i*CHUNK)
    check(0 < head["n"] < expected, "unexpected wire size")
    raw = exact(src, head["n"])
    decoder = zlib.decompressobj()
    data = decoder.decompress(raw, expected+1)
    check(len(data) == expected and decoder.eof and not decoder.unused_data and
          digest(data) == head["sha256"], "block digest or zlib framing")
    return raw

class Observer(socketserver.BaseRequestHandler):
    """Forward original bytes, including the raw payload after a chunk header."""
    def handle(self):
        with self.server.wait:
            self.server.active += 1
        try:
            self.forward()
        finally:
            with self.server.wait:
                self.server.active -= 1
                self.server.wait.notify_all()

    def forward(self):
        client, tap = self.request, self.server
        _, user, group = struct.unpack("3i",client.getsockopt(socket.SOL_SOCKET,socket.SO_PEERCRED,12))
        check((user,group) == (1000,1000), "unexpected client identity")
        tap.peers.add(user)
        client.settimeout(150)
        with socket.socket(socket.AF_UNIX,socket.SOCK_STREAM) as gate:
            gate.settimeout(150)
            gate.connect(tap.gate)
            while (req := read_message(client, True)) is not None:
                frame, op, body = req
                check(op in ("put","get","ls","xfer.pc","chunk","want","commit","sum","status",
                             "vm.files.put","vm.files.get"), ("unexpected request",op))
                row = {"op":op}
                if op == "get":
                    row["max"] = body.get("max",0)
                if op == "xfer.pc":
                    row["lane"] = body["n"]
                    tap.rows.append(row)
                    gate.sendall(frame)
                    continue
                gate.sendall(frame)
                if op == "chunk":
                    packed = block(client, body)
                    row.update(i=body["i"], wire=len(packed), sha256=body["sha256"])
                    gate.sendall(packed)
                while True:
                    answer, status, result = read_message(gate)
                    if status != "progress":
                        break
                    client.sendall(answer)
                row["reply"] = status
                if status == "error":
                    row["code"] = result.get("code")
                elif op == "status":
                    check(result.get("online") is True and result.get("vm_state")=="running"
                          and result.get("vm_files_supported") is True and "native" in result.get("effective",[]),
                          "VM copy not available")
                elif op in ("vm.files.put","vm.files.get"):
                    token=body.get("id")
                    check(isinstance(token,str) and len(token)==32 and set(token)<=set("0123456789abcdef")
                          and token not in tap.copy_ids,"invalid or reused file ID")
                    tap.copy_ids.add(token)
                    row.update(source=body.get("path",""), guest=body["guest"], yes=body.get("yes",False),
                               path=result["path"], size=result["bytes"], renamed=bool(result.get("renamed")))
                elif op == "ls":
                    files = [e for e in result["entries"] if not e.get("dir") and not e.get("other")]
                    row["empty"] = sum(e.get("size") == 0 for e in files)
                    row["unsized"] = sum("size" not in e for e in files)
                elif op in ("put","get"):
                    if result.get("xfer"):
                        check(result["chunk"] == CHUNK and result["conns"] == 2 and "zlib" in result["z"],
                              "missing two-lane zlib grant")
                        row["grant"] = result["conns"]
                    if op == "put":
                        row["same"] = bool(result.get("same"))
                        if "from" in result:
                            row.update(source=result["from"], done=result.get("done"))
                    elif not result.get("size"):
                        check(result.get("data") == "", "missing inline empty data")
                elif op == "want":
                    check(status == "chunk" and body["i"] == result["i"] and body["z"] == "zlib", "bad want")
                    packed = block(gate, result)
                    row.update(i=result["i"], wire=len(packed), sha256=result["sha256"])
                elif op == "sum":
                    check(result["size"] == LARGE, "wrong committed size")
                    row["sha256"] = result["sha256"]
                # The optional fault is local to the synthetic stream. The
                # original server answer and the direct baseline are intact.
                if (tap.fault == "second" and op == "want" and body["i"] == 1 or
                        tap.fault == "sum" and op == "sum"):
                    if op == "want":
                        # Allow block zero to be flushed whichever lane ran first.
                        until = time.monotonic() + 45
                        while time.monotonic() < until:
                            if tap.side.exists() and json.loads(tap.side.read_bytes()).get("done") == [[0,0]]:
                                break
                            time.sleep(.03)
                        else:
                            raise RuntimeError("first block did not reach disk")
                    row["fault"] = tap.fault
                    tap.rows.append(row)
                    client.sendall(wiring.frame({"t":"error","id":0,
                                     "body":{"code":"test_interruption","msg":"offline fixture interruption"}}))
                    return
                tap.rows.append(row)
                client.sendall(answer)
                if op == "want" and status == "chunk":
                    client.sendall(packed)
                if op in ("commit","sum") or status == "error":
                    return

class Tap(socketserver.ThreadingUnixStreamServer):
    def handle_error(self, request, address):
        self.errors.append(str(sys.exc_info()[1]))

@contextlib.contextmanager
def observe(path, gate):
    path.parent.mkdir()
    with Tap(str(path), Observer) as tap:
        tap.rows, tap.errors, tap.peers, tap.gate = [], [], set(), str(gate)
        tap.copy_ids = set()
        tap.fault, tap.active, tap.wait = None, 0, threading.Condition()
        thread = threading.Thread(target=tap.serve_forever, args=(.05,))
        thread.start()
        try:
            yield tap
        finally:
            tap.shutdown()
            thread.join(timeout=3)
            path.unlink()
    check(not thread.is_alive() and not path.exists() and not tap.errors, ("observer cleanup",tap.errors))

def vm_marker(gate):
    with socket.socket(socket.AF_UNIX,socket.SOCK_STREAM) as s:
        s.connect(str(gate))
        s.sendall(wiring.frame({"t":"jobs","id":1,"body":{}}))
        reply = wiring.read_frame(s, timeout=20)
        check(reply.get("body") == {"jobs":wiring.VM_JOBS}, "vm-agent marker did not reach gate")
        return wiring.VM_JOBS[0]["id"]

def exercise(root, client, endpoint, tap):
    reference.SOCKET = str(endpoint)
    home = root / "local"
    share = root / "station-home/.pc/offline-station"
    home.mkdir()
    env = dict(os.environ, HOME=str(home), PC_SOCKET=str(endpoint))
    calls = 0
    def pc(*args, code=0, runner=client):
        nonlocal calls
        calls += 1
        start = len(tap.rows)
        if runner == "go":
            flags = [] if args[0]=="vm" else ["--json"]
            p = subprocess.run([str(BIN["pc"]),*flags,*args], stdin=subprocess.DEVNULL,
                               cwd=home, env=env, capture_output=True, timeout=180)
            rc, stdout, stderr = p.returncode, p.stdout.decode(), p.stderr.decode()
        else:
            output, errors = io.StringIO(), io.StringIO()
            command = {"put":reference.cmd_put,"get":reference.cmd_get,"vm":reference.cmd_vm_file}[args[0]]
            with contextlib.redirect_stdout(output), contextlib.redirect_stderr(errors):
                rc = command(list(args[1:]))
            stdout, stderr = output.getvalue(), errors.getvalue()
        with tap.wait:
            check(tap.wait.wait_for(lambda: tap.active == 0, timeout=15), "observer still active")
        check(not tap.errors and rc == code, (runner,args[0],calls,rc,tap.errors,stdout[-250:],stderr[-250:]))
        return tap.rows[start:], stdout, stderr

    def put(name, data):
        path = home / name
        path.parent.mkdir(parents=True,exist_ok=True)
        path.write_bytes(data)
        return str(path)

    token = b"offline-only-0123456789abcdef\n"
    large = put("two.bin", (token * (LARGE // len(token)+1))[:LARGE])
    small, empty = put("报告.txt","合成数据\n".encode()), put("zero.dat",b"")
    sources = [large,small,empty]
    names = [Path(name).name for name in sources]
    remote = ["素材/batch/"+name for name in names]
    hashes = {name:file_digest(home/name) for name in names}
    sizes = [(home/name).stat().st_size for name in names]
    wires = {}
    for verb, body, end in (("put","chunk","commit"), ("get","want","sum")):
        if verb == "put":
            rows, out, _ = pc(verb,*sources,"素材/batch/")
            dest = share / "素材/batch"
        else:
            dest = home / "received"
            dest.mkdir()
            rows, out, _ = pc(verb,*remote,str(dest))
            limits = [r["max"] for r in rows if r["op"]=="get"]
            check(limits == [BUDGET,BUDGET-LARGE,BUDGET-sum(sizes[:2])], ("shared get budget",limits))
        check(all(file_digest(dest/name) == hashes[name] for name in names), ("multi-file digest",verb))
        check(sorted(r["lane"] for r in rows if r["op"]=="xfer.pc") == [0,1]
              and [r["grant"] for r in rows if "grant" in r] == [2], ("attachment count",verb))
        blocks = sorted((r for r in rows if r["op"]==body),key=lambda r:r["i"])
        check([r["i"] for r in blocks] == [0,1] and len([r for r in rows if r["op"]==verb]) == 3,
              ("two block transfer",verb))
        with open(large,"rb") as expected:
            for r in blocks:
                check(digest(expected.read(CHUNK)) == r["sha256"], "source block mismatch")
        done = [r for r in rows if r["op"]==end]
        check(len(done)==1 and done[0]["reply"]=="ok" and
              (verb=="put" or done[0]["sha256"]==hashes[names[0]]), ("commit/sum",verb))
        wires[verb] = [r["wire"] for r in blocks]
        if client == "go":
            receipts = [json.loads(line) for line in out.splitlines()]
            check([v["size"] for v in receipts] == sizes and [v["sha256"] for v in receipts] == list(hashes.values()),
                  ("client receipts",verb))
    rows, _, _ = pc("put",*sources,"素材/batch/")
    check(len(rows)==3 and all(r.get("same") for r in rows), "duplicate upload sent blocks")
    rows, _, _ = pc("get",remote[1],str(dest),code=1)
    check(not rows and file_digest(dest/names[1]) == hashes[names[1]], "overwrote existing local file")

    tree = home / "source"
    put("source/keep.txt",b"origin")
    put("source/sub/empty.txt",b"")
    put("source/sub/图 1.bin",bytes(range(256))*13)
    (tree / "empty-dir").mkdir()
    (tree / "skip-link").symlink_to("keep.txt")
    files = ("keep.txt","sub/empty.txt","sub/图 1.bin")
    remote_tree = "素材/tree"
    for repeat in (False, True):
        rows, out, _ = pc("put","-r",str(tree),remote_tree)
        check(len(rows)==3 and all(r["same"] == repeat for r in rows), "unexpected recursive put")
        if client=="go":
            info = json.loads(out)
            check(info["skipped"]==1 and info["same" if repeat else "done"]==3, "recursive put counters")
    shared = share / remote_tree
    check(not (shared/"skip-link").exists() and not (shared/"empty-dir").exists() and
          all(file_digest(shared/key)==file_digest(tree/key) for key in files), "recursive upload contents")
    local = home / "restored"
    put("restored/keep.txt",b"local")
    put("restored/unrelated",b"protected")
    rows, out, _ = pc("get","-r",remote_tree,str(local))
    check((local/"keep.txt").read_bytes()==b"local", "recursive download overwrote an existing file")
    # Python walk_remote skips an unsized file, while a Go int64 defaults
    # to zero. Require size:0 on the wire as well as a real empty file.
    empty = sum(r.get("empty",0) for r in rows)
    check(empty == 1 and not any(r.get("unsized") for r in rows),
          ("ls did not report an explicit zero-byte regular file",client,rows))
    check(len([r for r in rows if r["op"]=="get"])==2 and (local/"sub/empty.txt").stat().st_size==0,
          ("unexpected recursive get count",client,rows))
    if client=="go":
        check(json.loads(out)["kept"]==1, "kept file count")
    rows, _, _ = pc("get","-rf","--yes",remote_tree,str(local))
    check([r["max"] for r in rows if r["op"]=="get"] == [0]*3, "unlimited get max")
    check(all(file_digest(local/key)==file_digest(tree/key) for key in files)
          and (local/"unrelated").read_bytes()==b"protected", "recursive download contents")

    # Use metadata on tmpfs to test the refusal, not a 100 MB payload.
    quota = share / "素材/quota"
    quota.mkdir()
    (quota/"first").write_bytes(b"abc")
    with (quota/"sparse").open("xb") as f:
        f.truncate(BUDGET)
    limited = home / "limited"
    rows, _, err = pc("get","-r","素材/quota",str(limited),code=1)
    check("--yes" in err and not limited.exists() and not any(r["op"]=="get" for r in rows), "tree budget")
    limited.mkdir()
    rows, _, err = pc("get","素材/quota/first","素材/quota/sparse",str(limited),code=1)
    check("--yes" in err and [r.get("max") for r in rows]==[BUDGET,BUDGET-3] and
          rows[-1].get("code")=="toolarge" and (limited/"first").read_bytes()==b"abc" and
          not (limited/"sparse").exists(), "aggregate budget")
    check(not list((root/"station-home/.pc/offline-parts").iterdir()) and
          not list(home.rglob("*.传输中*")), "successful transfer left partial data")
    direct_calls, direct_end = calls, len(tap.rows)
    other = "archived" if client == "go" else "go"
    cross = home / "cross.bin"
    cross.write_bytes(b"retain")
    tap.side = home / "cross.bin.传输中.json"
    part = home / "cross.bin.传输中"
    wanted = []
    for runner, fault, expected in ((client,"second",[0,1]), (other,"sum",[1]), (client,None,[])):
        tap.fault = fault
        events, _, err = pc("get","-f",remote[0],str(cross),code=1 if fault else 0,runner=runner)
        asks = sorted(r["i"] for r in events if r["op"] == "want")
        check(asks == expected and sorted(r["lane"] for r in events if r["op"]=="xfer.pc")==[0,1],
              ("unexpected cross-client download",runner,fault,asks))
        check(sum(r["op"]=="sum" for r in events)==int(fault!="second"), "unexpected sum count")
        wanted.append(asks)
        if fault:
            check([r["fault"] for r in events if "fault" in r]==[fault] and
                  "offline fixture interruption" in err, ("lost interruption",fault,err[-200:]))
            check(cross.read_bytes()==b"retain" and part.exists(), "partial was published")
            meta = json.loads(tap.side.read_bytes())
            check(meta["path"]==remote[0] and meta["size"]==LARGE and meta["chunk"]==CHUNK
                  and meta["done"]==[[0,int(fault=="sum")]] and bool(meta["mtime"]),
                  ("bad cross-client checkpoint",meta))
    check(file_digest(cross)==hashes[names[0]] and not part.exists() and not tap.side.exists(), "resume result")
    cross_calls, cross_end = calls-direct_calls, len(tap.rows)
    # Re-use the same process stack after both interrupted downloads. Each
    # VM operation must preflight its own station and return a bound receipt.
    # The two workstation paths are read back independently of stdout.
    vm_steps=[]
    copied=root/"vm-home/回传/two.bin"
    def copy(op, *args, size, renamed=False):
        events, out, err = pc("vm",op,*args)
        kind="vm.files.put" if op=="放" else "vm.files.get"
        check([e["op"] for e in events]==["status",kind] and not err,("vm order",op,events,err))
        step=events[-1]
        check(step["guest"]=="/home/dev/回传/two.bin" and step["renamed"]==renamed and
              step["size"]==size and step["yes"]==("--yes" in args),("vm receipt",step))
        if op=="放":
            check(step["path"]==step["guest"] and step["source"]==args[0],("put route",step))
        else:
            check(step["path"].startswith("成果/") and step["path"].count("/")==1,("get route",step))
        step["stdout"]=out
        vm_steps.append(step)
        return step
    copy("放",remote[0],"回传/",size=LARGE)
    check(file_digest(copied)==hashes[names[0]],"mux put mismatch")
    first=copy("取","回传/two.bin",size=LARGE)
    check(file_digest(share/first["path"])==hashes[names[0]],"mux get mismatch")
    copy("放",remote[1],"/home/dev/回传/two.bin","--yes",size=Path(small).stat().st_size)
    check(file_digest(copied)==hashes[names[1]],"mux overwrite mismatch")
    second=copy("取","--yes","/home/dev/回传/two.bin",size=Path(small).stat().st_size,renamed=True)
    check(second["path"]!=first["path"] and file_digest(share/first["path"])==hashes[names[0]] and
          file_digest(share/second["path"])==hashes[names[1]],"mux conflict or lost original")
    check(len(tap.copy_ids)==4,"missing copy ID")
    # ResultCandidate reserves a fresh 12-character base32 suffix for the
    # second file. Check both paths on disk and in the CLI before comparing
    # independent station runs, normalizing only those twelve characters.
    conflict=second["path"]
    check(first["path"]=="成果/two.bin" and re.fullmatch(r"成果/two-[A-Z2-7]{12}\.bin",conflict)
          and second["stdout"].count(conflict)==1,("unexpected conflict receipt",second))
    alias="成果/two-<12-base32>.bin"
    vm_steps[-1]=dict(second,path=alias,stdout=second["stdout"].replace(conflict,alias))
    return dict(calls=direct_calls, sha256=hashes, batch_bytes=sizes, get_max=limits, zlib_payload_bytes=wires,
                vm_calls=calls-cross_calls-direct_calls, vm_steps=vm_steps, vm_conflict=conflict,
                vm_frames=dict(Counter(r["op"] for r in tap.rows[cross_end:])),
                cross_calls=cross_calls, cross_wants=wanted,
                cross_frames=dict(Counter(r["op"] for r in tap.rows[direct_end:cross_end])),
                duplicate_batch=len(sources), tree_files=len(files), tree_kept=1, tree_empty=empty,
                sparse_budget_refused=True, sparse_get_max=[r["max"] for r in rows],
                frames=dict(Counter(r["op"] for r in tap.rows[:direct_end])), client_uids=sorted(tap.peers))

def compare_live_jobs(gate, home, env):
    # Both pc clients query the same completed jobs, once after a successful
    # self-check and once after a deliberately missing synthetic ZIP input.
    reference.SOCKET = str(gate)
    expected = [dict(wiring.VM_JOBS[0])]
    lines = [reference.job_line(expected[0])]
    observed = []
    def command(*args, code=0):
        p = subprocess.run([str(BIN["pc"]), *args], cwd=home, env=env, stdin=subprocess.DEVNULL,
                           capture_output=True, timeout=35)
        check(p.returncode == code, ("job client", args[0], p.returncode, p.stderr[-160:]))
        return p.stdout.decode("utf-8")
    for task, args, failed, message in (
            ("自检", [], False, "离线任务目录读写校验通过"),
            ("ZIP打包", ["素材/不存在.txt"], True, "找不到输入文件")):
        result = json.loads(command("--json", "run", task, *args, code=int(failed)))
        check(result.get("state") == ("failed" if failed else "done") and result.get("task") == task and
              result.get("message") == message and result.get("id") not in {r["id"] for r in expected},
              ("unexpected completed task", task, result.get("state"), result.get("message")))
        expected.insert(1, {k: result[k] for k in ("id", "task", "state")})
        lines.insert(1, reference.job_line(result))
        actual = command("jobs")
        compact = json.loads(command("jobs", "--json"))
        out, err = io.StringIO(), io.StringIO()
        with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
            rc = reference.cmd_jobs([])
        check(rc == 0 and not err.getvalue() and actual == out.getvalue() == "\n".join(lines)+"\n",
              "job card text differs between clients")
        check(compact == expected, "detailed task fields leaked into compact list")
        observed.append(len(compact))
    return dict(go_calls=6, archived_calls=2, rows=observed)

def reopened_usage():
    # Keep only the file area between three independent launches. Each
    # launch uses a new Unix socket, audit file and pair of peer processes.
    with TemporaryDirectory(dir=ROOT) as tmp:
        root = Path(tmp)
        local = root / "local"
        local.mkdir()
        content = {"one.bin": b"A" * (1 << 20), "extra.bin": b"B"}
        for name, data in content.items():
            (local / name).write_bytes(data)
        samples, counts, calls = [], [], 0
        archived_mb, absent = [], 0
        ctx = SimpleNamespace(files=SimpleNamespace(exists=os.path.exists))
        previous, tasks = None, None
        reused = []
        for index in range(3):
            stage = root / str(index)
            stage.mkdir()
            station_home = stage / "station-home"
            if previous is not None:
                previous.rename(station_home)
            previous = station_home
            gate = stage / "gate.sock"
            endpoints.clear()
            endpoints.add(str(gate))
            # Only replace socket discovery. Both archived functions and
            # the frame reader see the same real socket as the Go CLI.
            def paths(ws, slot):
                check((ws, slot) == ("ws01", 1), "unexpected workspace route")
                return {"sock": str(gate)}
            archived_status.paths = paths
            check(not gate.exists() and archived_status._gate_body(ctx, "ws01") is None, "unexpected pre-start status")
            absent += 1
            env = dict(os.environ, HOME=str(local), PC_SOCKET=str(gate))
            with wiring.running_stack(stage, BIN, gate, cwd=stage) as (vm, station, gateway, cleanup):
                check(all(process_uid(p.pid) == uid for p in (vm,station,gateway)), "unexpected owner")
                vm_marker(gate)
                def cli(*args):
                    nonlocal calls
                    calls += 1
                    p = subprocess.run([str(BIN["pc"]), "--json", *args], cwd=local, env=env,
                                       stdin=subprocess.DEVNULL, capture_output=True, timeout=40)
                    check(not p.returncode, ("reopen", index, args[0], p.returncode, p.stderr[-160:]))
                    return json.loads(p.stdout)

                def observe_space():
                    area = station_home / ".pc/offline-station/素材"
                    check({p.name: file_digest(p) for p in area.iterdir()} ==
                          {name: digest(data) for name, data in content.items()}, "changed published files")
                    du, status = cli("du", "素材"), cli("status")
                    size, mb = du["bytes"], status.get("used_mb", 0)
                    check(du["path"] == "素材" and du["files"] == len(content)
                          and not du.get("truncated") and size == sum(map(len, content.values())), ("du",du))
                    check(status["online"] and status["limit_mb"] == 4096 and mb == (size + (1<<20)-1) >> 20,
                          ("reopened usage", index, size, mb, status.get("limit_mb")))
                    body = archived_status._gate_body(ctx, "ws01")
                    fields = ("online", "version", "vm_state", "effective", "workload", "queue", "limit_mb", "used_mb")
                    check(isinstance(body, dict) and body.get("online") is True and
                          body.get("version") == "offline-station" and body.get("vm_state") == "running" and
                          all(body.get(k) == status.get(k) for k in fields), "workspace and pc status differ")
                    samples.append(size)
                    counts.append(mb)
                    archived_mb.append(body.get("used_mb", 0))

                if index == 0:
                    for name, data in content.items():
                        reply = cli("put", str(local/name), "素材/"+name)
                        check(reply["size"] == len(data) and reply["sha256"] == digest(data), "wrong put receipt")
                observe_space()
                if index == 0:
                    tasks = compare_live_jobs(gate, local, env)
                if index:
                    # The old stack is gone. The two independent clients must
                    # each obtain a fresh path with just one control request.
                    endpoint = stage / "copy-observer/gate.sock"
                    endpoints.add(str(endpoint))
                    old_name, new_name = "素材/one.bin", "素材/副本.bin"
                    source = str(local / "one.bin")
                    with observe(endpoint, gate) as tap:
                        calls += 1
                        if index == 1:
                            child = subprocess.run([str(BIN["pc"]), "--json", "put", source, new_name],
                                                   cwd=local, env=dict(env, PC_SOCKET=str(endpoint)),
                                                   stdin=subprocess.DEVNULL, capture_output=True, timeout=60)
                            check(not child.returncode, ("reopened put", child.stderr[-160:]))
                            reply = json.loads(child.stdout)
                            check(reply["path"] == new_name and reply["same"] is True and reply["from"] == old_name
                                  and reply["size"] == 1<<20 and reply["sha256"] == digest(content["one.bin"]),
                                  ("wrong reuse receipt",reply))
                        else:
                            reference.SOCKET = str(endpoint)
                            out, err = io.StringIO(), io.StringIO()
                            with contextlib.redirect_stdout(out), contextlib.redirect_stderr(err):
                                rc = reference.cmd_put([source, new_name])
                            check(rc == 0 and all(v in out.getvalue() for v in (old_name, new_name, "没有再传")),
                                  ("wrong archived reuse receipt",rc,out.getvalue()[-220:],err.getvalue()[-120:]))
                        with tap.wait:
                            check(tap.wait.wait_for(lambda: tap.active == 0, timeout=15), "reuse still active")
                        check(not tap.errors and len(tap.rows)==1 and tap.rows[0]["op"]=="put"
                              and tap.rows[0].get("done") is True and tap.rows[0].get("source")==old_name
                              and not tap.rows[0].get("same") and "grant" not in tap.rows[0],
                              ("reuse requested upload or wrong source",tap.rows[:3],tap.errors))
                        reused.append(len(tap.rows))
                    endpoints.remove(str(endpoint))
                    area = station_home / ".pc/offline-station"
                    check(not os.path.samefile(area / old_name, area / new_name), "shared hard link used as a copy")
                    content["副本.bin"] = content["one.bin"]
                    observe_space()
                    check(cli("rm", new_name)["removed"] == 1, "could not remove independent copy")
                    del content["副本.bin"]
                    name = "extra.bin" if index == 1 else "one.bin"
                    check(cli("rm", "素材/"+name)["removed"] == 1, "unexpected removal count")
                    del content[name]
                    observe_space()
            check(not gate.exists() and archived_status._gate_body(ctx, "ws01") is None, "stale status after exit")
            absent += 1
        check(absent == 6 and archived_mb == counts, "incomplete workspace relay check")
        check(calls == 22 and samples == [1048577,1048577,2097153,1048576,1048576,2097152,0]
              and reused == [1,1] and counts == [2,2,3,1,1,2,0], "incomplete disk observations")
        return dict(launches=3, calls=calls, bytes=samples, used_mb=counts,
                    workspace_mb=archived_mb, absent=absent, jobs=tasks, reuse_frames=reused)

def run(client):
    with TemporaryDirectory(dir=ROOT) as tmp:
        root = Path(tmp)
        gate, endpoint = root/"gate.sock", root/"observed/gate.sock"
        endpoints.clear()
        endpoints.update((str(gate),str(endpoint)))
        with wiring.running_stack(root,BIN,gate,cwd=root) as (vm, station, gateway, cleanup):
            users = {key:process_uid(p.pid) for key,p in (("vm-agent",vm),("station",station),("compute-gate",gateway))}
            marker = vm_marker(gate)
            with observe(endpoint,gate) as tap:
                result = exercise(root,client,endpoint,tap)
        audit = [json.loads(line) for line in (root/"gate-audit.jsonl").read_text().splitlines()]
        attached = sorted((v["op"],v["lane"]) for v in audit
                          if v["request"]=="xfer.pc" and v["response"]=="attached")
        check(attached==[("get",0)]*4+[("get",1)]*4+[("put",0),("put",1)], ("gate attachments",attached))
        result.update(daemon_uids=users, vm_marker=marker, gate_attachments=attached,
                      cleanup=dict(cleanup,observer_closed=True))
        return result

go, archived = run("go"), run("archived")
compare = ("calls","vm_calls","vm_steps","vm_frames","cross_calls","cross_frames","cross_wants","sha256","batch_bytes","get_max","duplicate_batch","tree_files","tree_kept",
           "tree_empty","frames","sparse_get_max","sparse_budget_refused")
for key in compare:
    left, right = go[key], archived[key]
    if left != right and isinstance(left,list) and isinstance(right,list) and len(left)==len(right):
        for i,(a,b) in enumerate(zip(left,right)):
            check(a==b, ("client mismatch",key,i,a,b))
    check(left==right, ("client mismatch",key,left,right))
print("PC_TRANSFER_QEMU_SMOKE "+json.dumps(dict(uid=uid,no_nic=True,go=go,archived=archived,
      reopened=reopened_usage(),reference_match=True),ensure_ascii=False,separators=(",",":")),flush=True)
'''.encode()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runtime", help="existing local QEMU, kernel, firmware and base.cpio.gz directory")
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    runtime = find_runtime(args.runtime)
    if runtime is None:
        print(json.dumps({"skipped": True, "reason": "QEMU Linux runtime not found"}))
        return 1 if args.runtime else 0
    result = run_guest(runtime, args.go, PROGRAMS, GUEST, MARK, files=reference_files(), timeout=540)
    result["reference_sha256"] = DIGEST
    result["workspace_sources"] = WS_STATUS
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return 0 if result["uid"] == 1000 and result["no_nic"] and result["reference_match"] else 1


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, RuntimeError, subprocess.SubprocessError, ValueError) as exc:
        raise SystemExit(f"pc transfer QEMU smoke failed: {exc}") from None
