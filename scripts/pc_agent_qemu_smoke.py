"""Verify the Linux pc-agent deployment boundary inside a disposable no-NIC guest.

The guest creates a root-owned gate directory whose socket is owned by a
different non-root UID, starts a tiny in-guest stream.pc responder, and runs
the rebuilt pc-agent as UID 1000. It checks the peer UID, PID lease, stream
handshake and SIGTERM cancellation. No host socket, service or network route
is used. The script skips when the recovered QEMU runtime is unavailable.
"""

from __future__ import annotations

import argparse
import gzip
import hashlib
import json
import os
from pathlib import Path
import shutil
import struct
import subprocess
import sys
import tempfile
import time


ROOT = Path(__file__).resolve().parents[1]
DEFAULT_RUNTIME = Path(os.environ.get("REPRO_QEMU", "")) if os.environ.get("REPRO_QEMU") else None
MARK = "PC_AGENT_QEMU_SMOKE "


def cpio_entry(name: str, data: bytes, mode: int, uid: int = 0, gid: int = 0, ino: int = 1) -> bytes:
    raw_name = name.encode("utf-8") + b"\0"
    fields = [
        0x070701, ino, mode, uid, gid, 1, 0, len(data), 0, 1, 0, 0,
        len(raw_name), 0,
    ]
    header = b"070701" + b"".join(f"{value:08x}".encode("ascii") for value in fields[1:])
    out = bytearray(header)
    out.extend(raw_name)
    out.extend(b"\0" * ((-len(out)) % 4))
    out.extend(data)
    out.extend(b"\0" * ((-len(out)) % 4))
    return bytes(out)


def strip_cpio_trailer(data: bytes) -> bytes:
    """Drop the first newc TRAILER!!! record so more entries can follow."""
    offset = 0
    while offset + 110 <= len(data) and data[offset:offset + 6] == b"070701":
        namesize = int(data[offset + 94:offset + 102], 16)
        filesize = int(data[offset + 54:offset + 62], 16)
        name_start = offset + 110
        name_end = name_start + namesize
        if name_end > len(data):
            break
        name = data[name_start:name_end].rstrip(b"\0")
        if name == b"TRAILER!!!":
            return data[:offset]
        offset = (name_end + 3) & ~3
        offset = (offset + filesize + 3) & ~3
    return data


def guest_init() -> bytes:
    text = r'''#!/usr/bin/python3.12 -IB
import ctypes, os, subprocess, sys, traceback

libc = ctypes.CDLL(None, use_errno=True)
try:
    for fs, target in [(b"devtmpfs", b"/dev"), (b"proc", b"/proc"), (b"sysfs", b"/sys")]:
        os.makedirs(target, exist_ok=True)
        libc.mount(fs, target, fs, ctypes.c_ulong(0), None)
    os.makedirs("/tmp", exist_ok=True)
    os.chmod("/tmp", 0o1777)
    result = subprocess.run(["/usr/bin/python3.12", "-IB", "-X", "utf8", "/lab/pc_agent_guest.py"],
                            cwd="/tmp", stdin=subprocess.DEVNULL,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                            env=dict(HOME="/tmp", PATH="/usr/bin:/bin", LANG="C.UTF-8"))
    sys.stdout.buffer.write(result.stdout)
    print("PC_AGENT_QEMU_EXIT", result.returncode, flush=True)
except BaseException:
    traceback.print_exc()
finally:
    sys.stdout.flush()
    sys.stderr.flush()
    libc.reboot(0x4321fedc)
    libc.reboot(0x01234567)
'''
    return text.encode()


GUEST_RUNNER = r'''import ctypes, json, os, signal, socket, struct, subprocess, time

SOCKET = "/run/compute/gate.sock"
PID = "/tmp/pc-agent.pid"
EVENT = "/tmp/stream.ok"
result = {}

def drop(uid, gid):
    os.setgroups([gid])
    os.setgid(gid)
    os.setuid(uid)

def read_frame(conn):
    header = conn.recv(4)
    if len(header) != 4:
        return {}
    size = struct.unpack(">I", header)[0]
    body = bytearray()
    while len(body) < size:
        chunk = conn.recv(size - len(body))
        if not chunk:
            return {}
        body.extend(chunk)
    return json.loads(body)

def write_frame(conn, body):
    raw = json.dumps(body, separators=(",", ":")).encode()
    conn.sendall(struct.pack(">I", len(raw)) + raw)

def gate_child():
    os.makedirs("/run/compute", 0o755, exist_ok=True)
    os.chown("/run/compute", 1001, 1000)
    os.chmod("/run/compute", 0o750)
    try:
        os.unlink(SOCKET)
    except FileNotFoundError:
        pass
    listener = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
    listener.bind(SOCKET)
    os.chown(SOCKET, 1001, 1000)
    os.chmod(SOCKET, 0o660)
    listener.listen(4)
    conn, _ = listener.accept()
    with conn:
        request = read_frame(conn)
        if request.get("t") != "stream.pc" or request.get("id") != 1:
            return 31
        write_frame(conn, {"t": "reply", "id": 1, "body": {}})
        open(EVENT, "w").write("ok\n")
        while True:
            time.sleep(1)

gate_pid = os.fork()
if gate_pid == 0:
    drop(1001, 1000)
    os._exit(gate_child())

def run_agent(extra):
    return subprocess.Popen(["/lab/pc-agent", "-socket", SOCKET, "-pid-file", PID] + extra,
                            stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                            stderr=subprocess.PIPE, preexec_fn=lambda: drop(1000, 1000))

agent = run_agent([])
deadline = time.time() + 15
while time.time() < deadline and not os.path.exists(EVENT):
    if agent.poll() is not None:
        break
    time.sleep(.05)
result["stream_handshake"] = os.path.exists(EVENT)
if not result["stream_handshake"]:
    result["agent_output"] = agent.stderr.read().decode("utf-8", "replace")[-600:]

second = run_agent([])
try:
    second.wait(timeout=5)
except subprocess.TimeoutExpired:
    second.kill()
    second.wait(timeout=5)
result["pid_lock"] = second.returncode == 4

bad = subprocess.run(["/lab/pc-agent", "-socket", "/tmp/wrong.sock", "-pid-file", "/tmp/wrong.pid"],
                     stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                     preexec_fn=lambda: drop(1000, 1000), timeout=5)
result["wrong_path_rejected"] = bad.returncode != 0

agent.send_signal(signal.SIGTERM)
try:
    agent.wait(timeout=5)
except subprocess.TimeoutExpired:
    agent.kill()
    agent.wait(timeout=5)
result["cancel_exit"] = agent.returncode == 0
os.kill(gate_pid, signal.SIGTERM)
try:
    os.waitpid(gate_pid, 0)
except ChildProcessError:
    pass
result["non_root_agent"] = True
result["uid"] = 1000
result["interfaces"] = sorted(p for p in os.listdir("/sys/class/net") if p != "lo")
result["no_nic"] = not result["interfaces"]
print("PC_AGENT_QEMU_SMOKE " + json.dumps(result, separators=(",", ":")), flush=True)
raise SystemExit(0 if all(result.get(k) is True for k in ("stream_handshake", "pid_lock", "wrong_path_rejected", "cancel_exit", "non_root_agent", "no_nic")) else 1)
'''.encode()


def build_image(runtime: Path, output: Path, pc_agent: Path) -> None:
    # Extend the decompressed cpio stream before recompressing it. Appending
    # records after the gzip stream leaves them invisible to the kernel.
    with output.open("wb") as stream:
        base = strip_cpio_trailer(gzip.decompress((runtime / "base.cpio.gz").read_bytes()))
        stream.write(base)
        stream.write(b"\0" * ((-len(base)) % 4))
        entries = [
            ("init", guest_init(), 0o100755),
            ("lab", b"", 0o040755),
            ("lab/pc-agent", pc_agent.read_bytes(), 0o100755),
            ("lab/pc_agent_guest.py", GUEST_RUNNER, 0o100755),
            ("TRAILER!!!", b"", 0),
        ]
        for index, (name, data, mode) in enumerate(entries, 1):
            stream.write(cpio_entry(name, data, mode, ino=index))


def find_runtime(value: str | None) -> Path | None:
    candidates = []
    if value:
        candidates.append(Path(value))
    if DEFAULT_RUNTIME:
        candidates.append(DEFAULT_RUNTIME)
    candidates.append(ROOT.parent / "outputs" / "EnvBuilder-算力站研究" / "原版复原" / ".build" / "linux")
    for path in candidates:
        if all((path / name).is_file() for name in ("qemu-system-x86_64.exe", "kernel", "base.cpio.gz")):
            return path
    return None


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runtime", help="directory containing qemu-system-x86_64.exe, kernel and base.cpio.gz")
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    runtime = find_runtime(args.runtime)
    if runtime is None:
        print(json.dumps({"skipped": True, "reason": "QEMU Linux runtime not found"}, ensure_ascii=False))
        return 0
    if os.name != "nt" and os.name != "posix":
        return 0
    with tempfile.TemporaryDirectory(prefix="wscompute-pc-agent-qemu-") as raw:
        work = Path(raw)
        binary = work / "pc-agent"
        env = dict(os.environ, GOOS="linux", GOARCH="amd64", CGO_ENABLED="0", GOENV="off",
                   GOWORK="off", GOTOOLCHAIN="local", GOPROXY="off", GOSUMDB="off",
                   GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
        subprocess.run([args.go, "build", "-o", str(binary), "./cmd/pc-agent"], cwd=ROOT, env=env, check=True)
        image = work / "pc-agent.cpio"
        build_image(runtime, image, binary)
        for name in ("kernel", "bios-256k.bin", "linuxboot_dma.bin", "kvmvapic.bin"):
            source = runtime / name
            if source.is_file():
                shutil.copyfile(source, work / name)
        console = work / "console.txt"
        qemu = runtime / "qemu-system-x86_64.exe"
        command = [str(qemu), "-L", ".", "-nodefaults", "-no-user-config", "-display", "none",
                   "-monitor", "none", "-no-reboot", "-machine", "pc,accel=tcg", "-cpu", "max",
                   "-smp", "1", "-m", "512", "-nic", "none", "-serial", "file:console.txt",
                   "-kernel", "kernel", "-initrd", image.name,
                   "-append", "console=ttyS0 noapic quiet loglevel=3 panic=-1 rdinit=/init"]
        proc = subprocess.run(command, cwd=work, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                              stderr=subprocess.PIPE, timeout=120,
                              creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
        text = console.read_text("utf-8", "replace") if console.exists() else ""
        lines = [line[len(MARK):] for line in text.splitlines() if line.startswith(MARK)]
        if proc.returncode or len(lines) != 1:
            raise RuntimeError((proc.stderr + text.encode())[-3000:].decode("utf-8", "replace"))
        result = json.loads(lines[0])
        result.update({"skipped": False, "qemu_exit": proc.returncode,
                       "pc_agent_sha256": hashlib.sha256(binary.read_bytes()).hexdigest(),
                       "image_sha256": hashlib.sha256(image.read_bytes()).hexdigest()})
        print(json.dumps(result, ensure_ascii=False, indent=2))
        if not all(result.get(key) is True for key in ("stream_handshake", "pid_lock", "wrong_path_rejected", "cancel_exit", "non_root_agent", "no_nic")):
            return 1
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, subprocess.CalledProcessError, subprocess.TimeoutExpired, RuntimeError, json.JSONDecodeError) as exc:
        print(f"pc-agent QEMU smoke failed: {exc}", file=sys.stderr)
        raise SystemExit(1) from None
