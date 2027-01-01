"""Exercise offline station session saves on a 1 MiB Linux guest tmpfs."""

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

MARK = "WECHAT_SESSION_ENOSPC "
PHASES = ("marker", "outbox", "ack", "incoming", "recovery")

# This is /lab/check.py in the disposable initramfs. Never execute it on the host.
GUEST = r'''import base64, ctypes, errno, hashlib, json, os, stat, subprocess, sys
from pathlib import Path


def need(ok, label):
    if not ok:
        raise RuntimeError(label)


root = Path("/tmp/wx-enospc")
capacity = 1 << 20
page = 4096
need(sys.platform == "linux" and sys.argv == ["/lab/check.py"] and os.getppid() == 1
     and os.getuid() == 0 and os.getcwd() == "/tmp"
     and "rdinit=/init" in Path("/proc/cmdline").read_text().split()
     and os.listdir("/sys/class/net") == ["lo"], "unexpected guest environment")
binary = hashlib.sha256(Path("/lab/station").read_bytes()).hexdigest()
need(Path("/lab/enospc.guard").read_text() == "wx-session-enospc " + binary, "wrong guest payload")
root.mkdir(mode=0o700)
libc = ctypes.CDLL(None, use_errno=True)
if libc.mount(b"wx-enospc", bytes(root), b"tmpfs", ctypes.c_ulong(2 | 4 | 8),
              b"size=1048576,nr_inodes=128,mode=0700,uid=1000,gid=1000"):
    raise OSError(ctypes.get_errno(), "guest tmpfs mount failed")
os.setgroups([])
os.setgid(1000)
os.setuid(1000)
os.umask(0o077)
caps = [int(line.split()[1], 16) for line in Path("/proc/self/status").read_text().splitlines()
        if line.startswith("CapEff:")]
need(os.getresuid() == (1000,)*3 and os.getresgid() == (1000,)*3
     and not os.getgroups() and caps == [0], "expected an unprivileged guest")
mounts = [line.split() for line in Path("/proc/self/mounts").read_text().splitlines()
          if line.split()[1] == str(root)]
need(len(mounts) == 1 and mounts[0][:3] == ["wx-enospc", str(root), "tmpfs"]
     and {"nodev", "noexec", "nosuid"} <= set(mounts[0][3].split(",")), "wrong private mount")
device = root.stat().st_dev
need(device != root.parent.stat().st_dev and root.stat().st_uid == 1000
     and stat.S_IMODE(root.stat().st_mode) == 0o700, "bad tmpfs permissions")


def free():
    info = os.statvfs(root)
    need(root.stat().st_dev == device and info.f_frsize == page
         and info.f_blocks * page == capacity and info.f_favail > 8
         and 0 <= info.f_bavail <= info.f_blocks, "wrong tmpfs capacity or inode shortage")
    return info.f_bavail * page


need(free() == capacity, "guest filesystem is not fresh")
env = dict(PATH="/usr/bin:/bin", HOME="/tmp", TMPDIR="/tmp", LANG="C.UTF-8",
           GOMAXPROCS="2", GOMEMLIMIT="128MiB")
rows = []
calls = 0


def run(folder, event):
    global calls
    calls += 1
    need(calls <= 40, "unexpected extra request")
    return subprocess.run(["/lab/station", "-offline-zones-store", str(folder)],
                          input=(json.dumps(event, ensure_ascii=False) + "\n").encode(),
                          env=env, capture_output=True, timeout=20)


def step(folder, action, **event):
    proc = run(folder, event)
    need(proc.returncode == 0 and not proc.stderr, "station failed at " + event["op"])
    result = json.loads(proc.stdout)
    need(result["action"] == action, "wrong action at " + event["op"] + ": " + result["action"])
    return result


def snapshot(folder):
    entries = list(folder.iterdir())
    need(all(x.is_file() and not x.is_symlink() and not x.name.startswith(".pending-")
             and x.stat().st_dev == device for x in entries), "leftover temporary session file")
    files = {x.name: x.read_bytes() for x in entries}
    value = json.loads(files["session.json"])
    data = base64.b64decode(value["snapshot"], validate=True)
    body = b"offline-zones-store-v2\0\0"
    if "incoming" in value:
        body += b"incoming\0" + json.dumps(value["incoming"], ensure_ascii=False,
                                           separators=(",", ":")).encode() + b"\0"
    need(value["version"] == 2 and "pending" not in value
         and data[:32] == hashlib.sha256(data[32:]).digest()
         and bytes(value["checksum"]) == hashlib.sha256(body + data).digest(),
         "bad history or session checksum")
    return files, value


def pressure(keep):
    # A single write bounded by the verified tmpfs size. No fill-until-error loop.
    reserved = root / "reserve"
    size = free() - keep
    need(keep in (0, page) and 0 < size <= capacity, "invalid reservation")
    with reserved.open("xb", buffering=0) as f:
        need(f.write(bytes(size)) == size, "short reservation")
    need(free() == keep, "wrong available space")
    # Check the actual kernel errno independently of station's user-facing text.
    probe = root / "probe"
    with probe.open("xb", buffering=0) as f:
        if keep:
            need(f.write(bytes(keep)) == keep, "expected one writable page")
        try:
            f.write(b"x")
        except OSError as exc:
            need(exc.errno == errno.ENOSPC, "expected ENOSPC")
            number = exc.errno
        else:
            raise RuntimeError("guest tmpfs did not reject the extra byte")
    probe.unlink()
    need(free() == keep, "probe changed remaining space")
    return reserved, number, size


def reject(phase, folder, event):
    before, old = snapshot(folder)
    keep = page if phase == "incoming" else 0
    reserved, number, size = pressure(keep)
    try:
        proc = run(folder, event)
        if phase == "marker":
            need(proc.returncode == 0 and not proc.stderr, "wrong pre-handler exit")
            reply = json.loads(proc.stdout)
            need(reply["action"] == "error", "failed marker accepted")
            error = reply["error"]
        else:
            need(proc.returncode == 1 and not proc.stdout, "uncommitted operation replied: " + phase)
            error = proc.stderr.decode().strip()
        temporary = ".pending-" + before[".wxbridge-store"].decode().split("\n")[1]
        need(error.startswith("write ") and error.endswith(temporary + ": " + os.strerror(number).lower()),
             "wrong write error: " + phase)
        after, new = snapshot(folder)
        if phase == "incoming":
            mark = new["incoming"]
            message = event["message"]
            need("incoming" not in old and old["snapshot"] == new["snapshot"]
                 and mark["id"] == message["id"] and mark["mark"]["group"] is True
                 and mark["mark"]["peer"] == "项目组" and mark["mark"]["sender"] == "张三"
                 and mark["mark"]["text"] == message["text"][:20] + "…"
                 and len(after["session.json"]) <= page
                 and after == dict(before, **{"session.json": after["session.json"]}),
                 "missing or damaged committed incoming marker")
        else:
            need(before == after and ("incoming" in old) == (phase == "recovery"),
                 "earlier session bytes changed: " + phase)
        need(free() == keep, "failed write leaked tmpfs blocks")
    finally:
        reserved.unlink()
    need(free() == size + keep, "space not returned")
    rows.append(dict(phase=phase, errno=number, free=keep, reserved=size, exit=proc.returncode,
                     prior_bytes=len(before["session.json"]), saved_bytes=len(after["session.json"])))


status = dict(op="status")
peek = dict(op="dispatch-peek")
private = dict(op="message", message=dict(id="first", title="主控", side="L", text="@codex 确认任务"))
group = dict(op="message", message=dict(id="second", title="项目组(3)", side="L", sender="张三",
                                        text="@助手 请检查示例"))

# No durable marker: accepting the private message once after freeing space is correct.
queue = root / "queue"
step(queue, "status", **status)
reject("marker", queue, private)
first = step(queue, "forward", **private)["id"]
need(step(queue, "drop", **private)["reason"] == "duplicate", "private message duplicated")
answer = dict(op="act", id=first, answer="第一份结果")
reject("outbox", queue, answer)
need(step(queue, "status", **status)["pending"] == 1, "lost unanswered request")
step(queue, "error", op="peek")
early = step(queue, "notice", **peek)
need(early["kind"] == "ack" and early["request"] == first and early["to"] == "主控",
     "premature result displaced the saved acknowledgment")
step(queue, "completed", **answer)
second = step(queue, "forward", **group)["id"]
step(queue, "completed", op="act", id=second, answer="第二份结果")
head = step(queue, "outbox", **peek)
need(head["request"] == first and head["to"] == "主控" and len(head["parts"]) == 1
     and head["parts"][0].endswith("第一份结果"), "wrong first recipient")
ack = dict(op="ack", id=head["id"])
reject("ack", queue, ack)
need(step(queue, "outbox", **peek) == head, "ack failure consumed or changed queue head")
step(queue, "ack", **ack)
step(queue, "error", **ack)
tail = step(queue, "outbox", **peek)
need(tail["request"] == second and tail["to"] == "项目组" and tail["id"] != ack["id"]
     and tail["parts"] == ["张三：第二份结果"], "lost or misrouted second reply")
step(queue, "ack", op="ack", id=tail["id"])
step(queue, "error", **peek)

# Positive control: the short preview fits one page, the full committed turn does not.
long = dict(op="message", message=dict(group["message"], text="@助手 请检查示例" + "合成段落" * 320))
control = root / "control"
step(control, "forward", **long)
full = len(snapshot(control)[0]["session.json"])
need(full > page, "control did not require a second page")
incoming = root / "incoming"
step(incoming, "status", **status)
reject("incoming", incoming, long)
reject("recovery", incoming, status)
for _ in range(2):
    state = step(incoming, "status", **status)
    need(state["pending"] == 0 and state["notices"] == 1, "lost or repeated recovery")
need("incoming" not in snapshot(incoming)[1], "recovery did not consume the marker")
need(step(incoming, "drop", **long)["reason"] == "duplicate", "interrupted request accepted again")
notice = step(incoming, "notice", **peek)
need(notice["kind"] == "restarted" and notice["to"] == "主控" and not notice["request"]
     and "[群「项目组」]" in notice["parts"][0] and notice == step(incoming, "notice", **peek),
     "recovery notice changed recipient or identity")
step(incoming, "ack", op="ack", id=notice["id"])
step(incoming, "error", op="ack", id=notice["id"])
step(incoming, "error", **peek)
need(step(incoming, "drop", **long)["reason"] == "duplicate", "consumed identity forgotten")
step(incoming, "error", **peek)

print("WECHAT_SESSION_ENOSPC " + json.dumps(dict(uid=os.getuid(), gid=os.getgid(), caps=caps[0],
      no_nic=True, capacity=capacity, station_sha256=binary, rows=rows, requests=calls,
      control_bytes=full, confirmed=["private", "group", "restarted"])), flush=True)
'''.encode()


def verify(result, digest):
    if any(type(result.get(k)) is not int for k in ("uid", "gid", "caps", "capacity", "control_bytes", "requests")):
        raise RuntimeError("guest counters must be integers")
    if (result.get("station_sha256") != digest or result.get("uid") != 1000 or result.get("gid") != 1000
            or result.get("caps") != 0 or result.get("no_nic") is not True or result.get("capacity") != 1 << 20
            or result.get("confirmed") != ["private", "group", "restarted"] or result.get("requests") != 33
            or not 4096 < result.get("control_bytes", 0) < 1 << 20):
        raise RuntimeError("unexpected guest identity, capacity or station flow")
    rows = result.get("rows", [])
    if not isinstance(rows, list) or any(not isinstance(r, dict) for r in rows):
        raise RuntimeError("invalid ENOSPC rows")
    if [r.get("phase") for r in rows] != list(PHASES):
        raise RuntimeError("incomplete or repeated ENOSPC phases")
    for phase, row in zip(PHASES, rows):
        keep = 4096 if phase == "incoming" else 0
        fields = ("errno", "free", "reserved", "exit", "prior_bytes", "saved_bytes")
        if any(type(row.get(k)) is not int for k in fields):
            raise RuntimeError("ENOSPC counters must be integers")
        size = row["reserved"]
        if (row["errno"] != 28 or row["free"] != keep or row["exit"] != int(phase != "marker")
                or not 0 < size < (1 << 20) - keep or size % 4096
                or not 0 < row["prior_bytes"] <= (1 << 20) - size - keep
                or (not row["prior_bytes"] < row["saved_bytes"] <= 4096 if keep
                    else row["prior_bytes"] != row["saved_bytes"])):
            raise RuntimeError("bad ENOSPC receipt at " + phase)
    if rows[3]["saved_bytes"] != rows[4]["prior_bytes"]:
        raise RuntimeError("different restart marker")
    result.update(guest_ran=True, enospc_count=len(rows))
    return result


def exercise(go="go", runtime=None, compile_only=False):
    compile(GUEST, "/lab/check.py", "exec")
    with tempfile.TemporaryDirectory(prefix="wx-session-build-") as tmp:
        binary = Path(tmp) / "station"
        subprocess.run([go, "build", "-o", str(binary), "./cmd/station"], cwd=ROOT, check=True,
                       env=build_environment(), stdin=subprocess.DEVNULL, timeout=240)
        payload = binary.read_bytes()
    if payload[:6] != b"\x7fELF\x02\x01" or payload[18:20] != b"\x3e\x00":
        raise RuntimeError("expected linux/amd64 ELF")
    digest = hashlib.sha256(payload).hexdigest()
    if compile_only:
        return dict(guest_ran=False, target="linux/amd64", station_sha256=digest)
    if runtime is None:
        raise RuntimeError("QEMU runtime required")
    result = run_guest(runtime, go, (), GUEST, MARK,
                       files={"enospc.guard": ("wx-session-enospc " + digest).encode()},
                       executables={"station": payload}, timeout=250)
    # run_guest builds no programs here. It receives our checked payload as
    # an executable. Expose its hash for cross-lab station comparisons.
    verify(result, digest)
    result["binaries_sha256"] = {"station": digest}
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runtime", help="existing Windows QEMU runtime")
    parser.add_argument("--go", default="go")
    parser.add_argument("--compile-only", action="store_true", help="build only, do not start QEMU")
    args = parser.parse_args()
    runtime = None if args.compile_only else find_runtime(args.runtime)
    if not args.compile_only and runtime is None:
        print(json.dumps({"skipped": True, "reason": "QEMU Linux runtime not found"}))
        return 2
    print(json.dumps(exercise(args.go, runtime, args.compile_only), indent=2))
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, RuntimeError, KeyError, ValueError, subprocess.SubprocessError) as exc:
        raise SystemExit(f"wechat session ENOSPC failed: {exc}") from None
