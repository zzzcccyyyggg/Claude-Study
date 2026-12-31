"""Run the offline compute-gate/station/vm-agent process wiring smoke test.

The test is deliberately Linux-only.  It creates all transport endpoints in a
temporary directory, passes anonymous file descriptors to the three recovered
programs, and talks to ``gate.sock`` with the same length-prefixed JSON frame
used by ``pc``.  No shell, network address, or existing host directory is
opened.

``pc-agent`` has a deployment-only identity guard.  It accepts only a socket
under ``/run/compute`` (or ``/run/workspace-compute/wsNN``), with a directory
owned by a different non-root account.  A disposable temporary socket cannot
meet that policy.  Therefore this smoke test uses a tiny protocol client for
the PC leg, runs a negative identity probe against a temporary socket, and
reports the guard explicitly.  It never starts ``pc-agent`` against a prepared
deployment socket, because that would consume a real station stream and
change deployment state.  Run the installed ``pc-agent`` separately during
the S1 host test.
"""

from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import socket
import struct
import subprocess
import sys
import tempfile
import threading
import time
from typing import BinaryIO, Iterable


ROOT = Path(__file__).resolve().parents[1]
CAPS = [
    "stream",
    "workspace-region",
    "vm-project-sync",
    "vm-exec",
    "vm-toolchain",
    "vm-port",
    "vm-desktop-open",
    "vm-files",
]


def frame(message: dict) -> bytes:
    """Encode one proto.Msg frame without importing the Go implementation."""
    payload = json.dumps(message, ensure_ascii=False, separators=(",", ":")).encode()
    return struct.pack(">I", len(payload)) + payload


def read_frame(stream: socket.socket, timeout: float = 10.0) -> dict:
    stream.settimeout(timeout)
    header = bytearray()
    while len(header) < 4:
        chunk = stream.recv(4 - len(header))
        if not chunk:
            raise RuntimeError("gate closed before a frame header")
        header.extend(chunk)
    size = struct.unpack(">I", header)[0]
    if size == 0 or size > 1 * 1024 * 1024:
        raise RuntimeError(f"invalid frame length {size}")
    body = bytearray()
    while len(body) < size:
        chunk = stream.recv(size - len(body))
        if not chunk:
            raise RuntimeError("gate closed before a complete frame")
        body.extend(chunk)
    value = json.loads(body)
    if not isinstance(value, dict) or not isinstance(value.get("t"), str):
        raise RuntimeError("gate returned an invalid proto.Msg")
    return value


def copy_stream(source: BinaryIO | socket.socket, target: BinaryIO | socket.socket, *, close_write: bool = True) -> None:
    """Copy one half of a bidirectional relay until its producer closes."""
    try:
        while True:
            if isinstance(source, socket.socket):
                data = source.recv(65536)
            else:
                data = os.read(source.fileno(), 65536)
            if not data:
                return
            if isinstance(target, socket.socket):
                target.sendall(data)
            else:
                view = memoryview(data)
                while view:
                    written = os.write(target.fileno(), view)
                    view = view[written:]
    except (BrokenPipeError, ConnectionResetError, OSError):
        return
    finally:
        if not close_write:
            return
        try:
            if isinstance(target, socket.socket):
                target.shutdown(socket.SHUT_WR)
            else:
                target.close()
        except OSError:
            pass


class Relay:
    """Owns a daemon thread for each direction of one local adapter."""

    def __init__(self) -> None:
        self.threads: list[threading.Thread] = []

    def start(self, source: BinaryIO | socket.socket, target: BinaryIO | socket.socket) -> None:
        thread = threading.Thread(target=copy_stream, args=(source, target), daemon=True)
        thread.start()
        self.threads.append(thread)

    def close(self) -> None:
        for thread in self.threads:
            thread.join(timeout=0.5)


def write_fixture(path: Path) -> None:
    # The recovered fixture structs intentionally have no JSON tags.  Keep
    # their Go field spelling here instead of relying on underscore aliases.
    workload = {"MaxJobs": 2, "CPUPercent": 10, "MemoryMB": 2048, "Running": []}
    station = {
        "Version": "smoke-vm",
        "Tiers": ["task", "native"],
        "VMState": "running",
        "LimitMB": 2048,
        "Workload": workload,
    }
    vm_fixture = {
        # station always wraps guest-handles in mux.Session.  The VM side must
        # select the matching control stream, even though this smoke does not
        # open a file stream.
        "FileMux": True,
        "desktop": {
            "Host": {"MemoryMB": 8192, "CPUCount": 8, "DiskBytes": 0, "FreeBytes": 64 * 1024**3, "HasDisk": True},
            "Region": {"timezone": "Asia/Shanghai", "locale": "zh-CN"},
            "Preferences": {},
        },
        "FixtureDesktop": False,
        "Jobs": [],
        "State": {"Station": station, "Caps": CAPS},
    }
    gate_fixture = {
        "state": {
            "policy": {"server": ["task", "native"], "set": ["task", "native"]},
            "caps": CAPS,
            "paired": True,
        },
        "jobs": [],
    }
    (path / "vm.json").write_text(json.dumps(vm_fixture), encoding="utf-8")
    (path / "gate.json").write_text(json.dumps(gate_fixture), encoding="utf-8")


def wait_for_socket(path: Path, processes: Iterable[subprocess.Popen[bytes]], timeout: float = 10.0) -> None:
    until = time.monotonic() + timeout
    while time.monotonic() < until:
        if path.exists():
            # A listener can publish its pathname just before the accept loop
            # starts.  Probe the endpoint so the caller does not race the
            # first real client connection on a busy host.
            try:
                with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as probe:
                    probe.settimeout(0.1)
                    probe.connect(str(path))
            except OSError:
                pass
            else:
                return
        for process in processes:
            if process.poll() is not None:
                stderr = process.stderr.read().decode(errors="replace") if process.stderr else ""
                raise RuntimeError(f"{process.args[0]} exited with {process.returncode}: {stderr.strip()}")
        time.sleep(0.05)
    raise TimeoutError(f"timed out waiting for {path}")


def probe_pc_agent_guard(binary: Path, temp: Path) -> dict[str, object]:
    """Check that a temporary deployment path is rejected without side effects."""
    socket = temp / "pc-agent-test.sock"
    pid = temp / "pc-agent-test.pid"
    result = subprocess.run(
        [str(binary), "-socket", str(socket), "-pid-file", str(pid)],
        cwd=ROOT, capture_output=True, text=True, check=False, timeout=5,
    )
    if result.returncode == 0:
        raise RuntimeError("pc-agent accepted a temporary deployment path")
    if pid.exists() and not pid.is_file():
        raise RuntimeError("pc-agent guard probe left a non-file PID artifact")
    return {
        "rejected": True,
        "exit_code": result.returncode,
        "stderr": result.stderr.strip(),
    }


def build_commands(args: argparse.Namespace, temp: Path) -> dict[str, Path]:
    supplied = {name: getattr(args, name) for name in ("compute_gate", "station", "vm_agent")}
    if any(supplied[name] for name in ("compute_gate", "station", "vm_agent")):
        if not all(supplied[name] for name in ("compute_gate", "station", "vm_agent")):
            raise SystemExit("--compute-gate, --station and --vm-agent must be supplied together")
        out = {name: Path(value) for name, value in supplied.items() if value}
        if args.pc:
            out["pc"] = Path(args.pc)
        pc_agent = getattr(args, "pc_agent", None)
        if pc_agent:
            out["pc_agent"] = Path(pc_agent)
        return out
    out: dict[str, Path] = {}
    env = dict(os.environ)
    for key in ("GOOS", "GOARCH", "GOWORK", "GOFLAGS", "GOTOOLCHAIN", "GOPROXY"):
        env.pop(key, None)
    env.update(GOENV="off", GOWORK="off", GOTOOLCHAIN="local", GOPROXY="off", CGO_ENABLED="0")
    for name, package in (("compute_gate", "./cmd/compute-gate"), ("station", "./cmd/station"), ("vm_agent", "./cmd/vm-agent"), ("pc_agent", "./cmd/pc-agent"), ("pc", "./cmd/pc")):
        target = temp / name
        subprocess.run([args.go, "build", "-o", str(target), package], cwd=ROOT, env=env, check=True)
        out[name] = target
    return out


def run(args: argparse.Namespace) -> dict:
    if os.name != "posix" or not hasattr(socket, "AF_UNIX"):
        return {"skipped": True, "reason": "four-process smoke requires POSIX Unix sockets"}

    with tempfile.TemporaryDirectory(prefix="wscompute-four-process-") as raw:
        temp = Path(raw)
        write_fixture(temp)
        binaries = build_commands(args, temp)
        root = temp / "vm-home"
        root.mkdir()
        gate_socket = temp / "gate.sock"

        vm_parent, vm_child = socket.socketpair(socket.AF_UNIX, socket.SOCK_STREAM)
        # station expects a read end first (VM -> station) and a write end
        # second (station -> VM).  Keep the opposite ends in the supervisor.
        guest_read, guest_write = os.pipe()
        station_read, station_write = os.pipe()
        gate_parent, gate_child = socket.socketpair(socket.AF_UNIX, socket.SOCK_STREAM)
        processes: list[subprocess.Popen[bytes]] = []
        relay = Relay()
        extra: dict[str, object] = {}
        result: dict[str, object] | None = None
        try:
            vm = subprocess.Popen(
                [str(binaries["vm_agent"]), "-replay", str(temp / "vm.json"), "-home", str(root), "-local-fd", str(vm_child.fileno())],
                cwd=ROOT, stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.PIPE,
                close_fds=True, pass_fds=(vm_child.fileno()),
            )
            processes.append(vm)
            vm_child.close()

            station = subprocess.Popen(
                [str(binaries["station"]), "-offline-stdio", str(root), "-", "-guest-handles", str(guest_read), str(station_write)],
                cwd=ROOT, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                close_fds=True, pass_fds=(guest_read, station_write), bufsize=0,
            )
            processes.append(station)
            os.close(guest_read)
            os.close(station_write)
            relay.start(vm_parent, os.fdopen(guest_write, "wb", closefd=True))
            relay.start(os.fdopen(station_read, "rb", closefd=True), vm_parent)
            relay.start(gate_parent, station.stdin)
            relay.start(station.stdout, gate_parent)

            gate = subprocess.Popen(
                [str(binaries["compute_gate"]), "-replay", str(temp / "gate.json"), "-local-fd", str(gate_child.fileno()), "-listen", str(gate_socket)],
                cwd=ROOT, stdin=subprocess.PIPE, stdout=subprocess.PIPE, stderr=subprocess.PIPE,
                close_fds=True, pass_fds=(gate_child.fileno()), bufsize=0,
            )
            processes.append(gate)
            gate_child.close()
            wait_for_socket(gate_socket, processes)

            # When the Go client is available, run it as a fourth child
            # process.  Explicit binary mode may omit --pc, so the raw client
            # below remains the portable fallback.
            pc_status = None
            if "pc" in binaries:
                pc_env = dict(os.environ)
                pc_env["PC_SOCKET"] = str(gate_socket)
                result = subprocess.run(
                    [str(binaries["pc"]), "--json", "status"], cwd=ROOT,
                    env=pc_env, capture_output=True, text=True, check=False,
                )
                if result.returncode != 0:
                    raise RuntimeError(f"pc status failed ({result.returncode}): {result.stderr.strip()}")
                pc_status = json.loads(result.stdout)
                if not isinstance(pc_status, dict) or pc_status.get("online") is not True:
                    raise RuntimeError(f"pc did not report an online station: {pc_status!r}")
                extra["pc_status"] = pc_status

            with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as pc:
                pc.connect(str(gate_socket))
                pc.sendall(frame({"t": "status", "id": 1, "body": {}}))
                status = read_frame(pc)
                if status.get("t") != "reply" or status.get("id") != 1:
                    raise RuntimeError(f"unexpected status reply: {status!r}")
                body = status.get("body")
                if not isinstance(body, dict) or body.get("online") is not True:
                    raise RuntimeError(f"gate did not report an online station: {body!r}")
                extra["status"] = body
                extra["handshakes"] = ["vm-agent<->station", "station<->compute-gate", "protocol-client<->compute-gate"]
                pc.sendall(frame({"t": "jobs", "id": 2, "body": {}}))
                jobs = read_frame(pc)
                if jobs.get("t") != "reply" or jobs.get("id") != 2:
                    raise RuntimeError(f"unexpected jobs reply: {jobs!r}")
                extra["jobs_reply"] = jobs

            extra["station_connected"] = station.poll() is None
            extra["vm_connected"] = vm.poll() is None
            if "pc_agent" in binaries:
                extra["pc_agent_guard"] = probe_pc_agent_guard(binaries["pc_agent"], temp)
            else:
                extra["pc_agent_guard"] = "not probed: supply --pc-agent with prebuilt binaries"
            names = ["compute-gate", "station", "vm-agent"]
            if pc_status is not None:
                names.append("pc")
            result = {"skipped": False, "processes": names, **extra}
        finally:
            for handle in (gate_parent, vm_parent):
                try:
                    handle.close()
                except OSError:
                    pass
            for handle in (getattr(locals().get("station", None), "stdin", None), getattr(locals().get("gate", None), "stdin", None)):
                if handle:
                    try:
                        handle.close()
                    except OSError:
                        pass
            for process in reversed(processes):
                if process.poll() is None:
                    process.terminate()
            for process in reversed(processes):
                try:
                    process.wait(timeout=3)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=3)
            relay.close()
            # Keep lifecycle evidence in the JSON result.  This is checked
            # before TemporaryDirectory removes the fixture, so a successful
            # run proves that the three children and all relay threads were
            # actually torn down rather than merely losing their temp path.
            if result is not None:
                result["cleanup"] = {
                    "processes_exited": all(process.poll() is not None for process in processes),
                    "exit_codes": [process.returncode for process in processes],
                    "socket_removed": not gate_socket.exists(),
                    "relay_threads_stopped": all(not thread.is_alive() for thread in relay.threads),
                }
        if result is None:
            raise RuntimeError("four-process smoke produced no result")
        cleanup = result.get("cleanup")
        if not isinstance(cleanup, dict) or not all(cleanup.get(key) is True for key in ("processes_exited", "socket_removed", "relay_threads_stopped")):
            raise RuntimeError(f"process cleanup incomplete: {cleanup!r}")
        return result


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go", help="Go tool used when binaries are not supplied")
    parser.add_argument("--compute-gate")
    parser.add_argument("--station")
    parser.add_argument("--vm-agent")
    parser.add_argument("--pc", help="optional cmd/pc executable for a fourth child-process client")
    parser.add_argument("--pc-agent", help="optional pc-agent executable for a temporary-path rejection probe")
    result = run(parser.parse_args())
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return 0


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, subprocess.CalledProcessError, RuntimeError, TimeoutError) as exc:
        print(f"four-process smoke failed: {exc}", file=sys.stderr)
        raise SystemExit(1) from None
