"""Build a throwaway no-NIC Linux guest from a local QEMU runtime."""

from __future__ import annotations

import gzip
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[1]
DEFAULT_RUNTIME = Path(os.environ.get("REPRO_QEMU", "")) if os.environ.get("REPRO_QEMU") else None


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
        if libc.mount(fs, target, fs, ctypes.c_ulong(0), None) != 0:
            raise OSError(ctypes.get_errno(), "mount failed", target)
    os.makedirs("/tmp", exist_ok=True)
    os.chmod("/tmp", 0o1777)
    result = subprocess.run(["/usr/bin/python3.12", "-IB", "-X", "utf8", "/lab/check.py"],
                            cwd="/tmp", stdin=subprocess.DEVNULL,
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                            env=dict(HOME="/tmp", PATH="/usr/bin:/bin", LANG="C.UTF-8"))
    sys.stdout.buffer.write(result.stdout)
    print("LAB_EXIT", result.returncode, flush=True)
except BaseException:
    traceback.print_exc()
finally:
    sys.stdout.flush()
    sys.stderr.flush()
    libc.reboot(0x4321fedc)
    libc.reboot(0x01234567)
'''
    return text.encode()


def find_runtime(value: str | None) -> Path | None:
    candidates = []
    if value:
        candidates.append(Path(value))
    elif DEFAULT_RUNTIME:
        candidates.append(DEFAULT_RUNTIME)
    else:
        candidates.append(ROOT.parent / "outputs" / "EnvBuilder-算力站研究" / "原版复原" / ".build" / "linux")
    for path in candidates:
        if all((path / name).is_file() for name in ("qemu-system-x86_64.exe", "kernel", "base.cpio.gz")):
            return path.resolve()
    return None


def build_environment() -> dict[str, str]:
    return dict(os.environ, GOOS="linux", GOARCH="amd64", CGO_ENABLED="0", GOENV="off",
                GOWORK="off", GOTOOLCHAIN="local", GOPROXY="off", GOSUMDB="off", GOVCS="*:off",
                GOTELEMETRY="off", GOFLAGS="-buildvcs=false -trimpath -mod=readonly")


def run_guest(runtime: Path, go: str, programs: tuple[str, ...], runner: bytes, mark: str,
              *, files: dict[str, bytes] | None = None, executables: dict[str, bytes] | None = None,
              timeout: int = 120) -> dict:
    """Cross-build fixed programs, boot in RAM, and require a single success record."""
    with tempfile.TemporaryDirectory(prefix="wscompute-lab-") as raw:
        work = Path(raw)
        binaries = {name: work / name for name in programs}
        env = build_environment()
        for name, binary in binaries.items():
            subprocess.run([go, "build", "-o", str(binary), f"./cmd/{name}"], cwd=ROOT, env=env, check=True)
        image = work / "lab.cpio"
        entries = [
            ("init", guest_init(), 0o100755),
            ("lab", b"", 0o040755),
            ("lab/check.py", runner, 0o100644),
            *((f"lab/{n}", path.read_bytes(), 0o100755) for n, path in binaries.items()),
            *((f"lab/{n}", data, 0o100755) for n, data in (executables or {}).items()),
            *((f"lab/{n}", data, 0o100644) for n, data in (files or {}).items()),
            ("TRAILER!!!", b"", 0),
        ]
        with image.open("wb") as stream:
            base = strip_cpio_trailer(gzip.decompress((runtime / "base.cpio.gz").read_bytes()))
            stream.write(base)
            stream.write(b"\0" * ((-len(base)) % 4))
            for index, (name, data, mode) in enumerate(entries, 1):
                stream.write(cpio_entry(name, data, mode, ino=index))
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
                              stderr=subprocess.PIPE, timeout=timeout,
                              creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0))
        text = console.read_text("utf-8", "replace") if console.exists() else ""
        lines = [line[len(mark):] for line in text.splitlines() if line.startswith(mark)]
        exits = [line for line in text.splitlines() if line.startswith("LAB_EXIT ")]
        if proc.returncode or len(lines) != 1 or exits != ["LAB_EXIT 0"]:
            raise RuntimeError((proc.stderr + text.encode())[-3000:].decode("utf-8", "replace"))
        result = json.loads(lines[0])
        hashes = {name: hashlib.sha256(path.read_bytes()).hexdigest() for name, path in binaries.items()}
        result.update({"skipped": False, "qemu_exit": proc.returncode, "guest_exit": int(exits[0].split()[-1]),
                       "binaries_sha256": hashes,
                       "image_sha256": hashlib.sha256(image.read_bytes()).hexdigest()})
        return result
