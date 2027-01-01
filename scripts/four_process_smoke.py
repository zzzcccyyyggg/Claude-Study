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
change deployment state.  The separate ``pc_agent_qemu_smoke.py`` harness
uses the same stack inside a disposable no-NIC guest with two distinct UIDs.
"""

from __future__ import annotations

import argparse
from contextlib import contextmanager, ExitStack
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
# Only vm-agent gets this recorded row. A local gate or station fallback
# returning an empty list must not pass a forwarding test.
VM_JOBS = [{"id": "smoke-vm-only", "task": "smoke-fixture", "state": "running"}]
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


def write_fixture(path: Path, *, vm_jobs: list[dict] | None = None) -> None:
    # Only the outer replay fixture lacks tags. StationStatus, Workload and
    # HostFacts use the wire spelling, for example VMState is "vm_state".
    workload = {"max_jobs": 2, "cpu_percent": 10, "memory_mb": 2048, "running": []}
    station = {
        "version": "smoke-vm",
        "tiers": ["task", "native"],
        "vm_state": "running",
        "limit_mb": 2048,
        "workload": workload,
    }
    vm_fixture = {
        # station always wraps guest-handles in mux.Session.  The VM side must
        # select the matching control stream, even though this smoke does not
        # open a file stream.
        "FileMux": True,
        "desktop": {
            "host": {"memory_mb": 8192, "cpu_count": 8, "disk_bytes": 0, "free_bytes": 64 * 1024**3, "has_disk": True},
            "region": {"timezone": "Asia/Shanghai", "locale": "zh_CN.UTF-8"},
            "preferences": {},
        },
        "FixtureDesktop": False,
        "Jobs": VM_JOBS if vm_jobs is None else vm_jobs,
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
    """Use the live temporary listener, so a missing file cannot explain a rejection."""
    endpoint = temp / "gate.sock"
    if not endpoint.is_socket():
        raise RuntimeError("missing gate socket during guard probe")
    pid = temp / "pc-agent-test.pid"
    result = subprocess.run(
        [str(binary), "-socket", str(endpoint), "-pid-file", str(pid)],
        cwd=ROOT, capture_output=True, text=True, check=False, timeout=5,
    )
    expected = 2 if os.geteuid() == 0 else 1
    if result.returncode != expected:
        raise RuntimeError(f"unexpected pc-agent guard exit code {result.returncode}, expected {expected}")
    if pid.exists() and not pid.is_file():
        raise RuntimeError("pc-agent guard probe left a non-file PID artifact")
    return {
        "rejected": result.returncode == expected,
        "guard": "root" if expected == 2 else "temporary_path",
        "exit_code": result.returncode,
        "stderr": result.stderr.strip(),
    }


def build_commands(args: argparse.Namespace, temp: Path) -> dict[str, Path]:
    supplied = {name: getattr(args, name) for name in ("compute_gate", "station", "vm_agent")}
    if any(supplied[name] for name in ("compute_gate", "station", "vm_agent")):
        if not all(supplied[name] for name in ("compute_gate", "station", "vm_agent")):
            raise SystemExit("--compute-gate, --station and --vm-agent must be supplied together")
        out = {name: Path(value).resolve() for name, value in supplied.items() if value}
        if args.pc:
            out["pc"] = Path(args.pc).resolve()
        pc_agent = getattr(args, "pc_agent", None)
        if pc_agent:
            out["pc_agent"] = Path(pc_agent).resolve()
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


@contextmanager
def running_stack(temp: Path, binaries: dict[str, Path], gate_socket: Path, *, account: dict | None = None,
                  cwd: Path | None = None, vm_jobs: list[dict] | None = None):
    """Run the same three rebuilt daemons for the POSIX and in-guest probes.

    The CLI always uses its private temporary directory. Only the no-NIC
    guest supervisor supplies a separate gate account and runtime directory.
    Multiple resident slots can each use their own cwd and VM-only marker.
    """
    write_fixture(temp, vm_jobs=vm_jobs)
    account = account or {}
    processes: list[subprocess.Popen[bytes]] = []
    relay = Relay()
    cleanup = {}
    with ExitStack() as handles:
        vm_parent, vm_child = socket.socketpair()
        gate_parent, gate_child = socket.socketpair()
        for sock in (vm_parent, vm_child, gate_parent, gate_child):
            handles.enter_context(sock)
        # station requires inherited pipes. The supervisor relays each end
        # to the Unix socketpair imported by vm-agent.
        def pipe():
            read_fd, write_fd = os.pipe()
            return (handles.enter_context(os.fdopen(read_fd, "rb", buffering=0)),
                    handles.enter_context(os.fdopen(write_fd, "wb", buffering=0)))

        guest_read, guest_write = pipe()
        station_read, station_write = pipe()

        def launch(name, args, fds, stdin, stdout):
            process = subprocess.Popen(
                [str(binaries[name]), *args], cwd=cwd or ROOT, stdin=stdin, stdout=stdout,
                stderr=subprocess.PIPE, close_fds=True, pass_fds=fds, bufsize=0, **account,
            )
            processes.append(process)
            for handle in (process.stdin, process.stdout, process.stderr):
                if handle is not None:
                    handles.enter_context(handle)
            return process

        try:
            vm = launch("vm_agent", ["-replay", str(temp / "vm.json"), "-home", str(temp / "vm-home"),
                                     "-local-fd", str(vm_child.fileno())],
                        (vm_child.fileno(),), subprocess.DEVNULL, subprocess.DEVNULL)
            vm_child.close()

            station_fds = (guest_read.fileno(), station_write.fileno())
            station = launch("station", ["-offline-stdio", str(temp / "station-home"), "-", "-guest-handles",
                                         *map(str, station_fds)], station_fds, subprocess.PIPE, subprocess.PIPE)
            guest_read.close()
            station_write.close()

            # The gate publishes one JSON audit record per request. A file
            # cannot block a status poll on an undrained stdout pipe.
            audit = handles.enter_context((temp / "gate-audit.jsonl").open("xb"))
            gate = launch("compute_gate", ["-replay", str(temp / "gate.json"), "-local-fd",
                                           str(gate_child.fileno()), "-listen", str(gate_socket)],
                          (gate_child.fileno(),), subprocess.PIPE, audit)
            gate_child.close()
            relay.start(vm_parent, guest_write)
            relay.start(station_read, vm_parent)
            relay.start(gate_parent, station.stdin)
            relay.start(station.stdout, gate_parent)
            wait_for_socket(gate_socket, processes, timeout=20)
            yield vm, station, gate, cleanup
        finally:
            # EOF on the gate control pipe cancels ServeLocal and lets it
            # unlink its own socket. SIGTERM would strand the socket.
            if len(processes) == 3:
                processes[-1].stdin.close()
            for process in reversed(processes):
                try:
                    process.wait(timeout=5)
                except subprocess.TimeoutExpired:
                    process.kill()
                    process.wait(timeout=3)
            for sock in (gate_parent, vm_parent):
                try:
                    sock.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass
            relay.close()
            cleanup.update(
                processes_exited=all(process.poll() is not None for process in processes),
                exit_codes=[process.returncode for process in processes],
                socket_removed=not gate_socket.exists(),
                relay_threads_stopped=all(not thread.is_alive() for thread in relay.threads),
            )
        if not all(cleanup[key] for key in ("processes_exited", "socket_removed", "relay_threads_stopped")) or any(cleanup["exit_codes"]):
            errors = [process.stderr.read().decode(errors="replace")[-500:] for process in processes]
            raise RuntimeError(f"process cleanup incomplete: {cleanup!r}, errors={errors!r}")


def run(args: argparse.Namespace) -> dict:
    if os.name != "posix" or not hasattr(socket, "AF_UNIX"):
        return {"skipped": True, "reason": "four-process smoke requires POSIX Unix sockets"}

    with tempfile.TemporaryDirectory(prefix="wscompute-four-process-") as raw:
        temp = Path(raw)
        binaries = build_commands(args, temp)
        gate_socket = temp / "gate.sock"
        extra: dict[str, object] = {}
        with running_stack(temp, binaries, gate_socket) as (vm, station, gate, cleanup):
            # When the Go client is available, run it as a fourth child
            # process.  Explicit binary mode may omit --pc, so the raw client
            # below remains the portable fallback.
            pc_status = None
            if "pc" in binaries:
                pc_env = dict(os.environ)
                pc_env["PC_SOCKET"] = str(gate_socket)
                result = subprocess.run(
                    [str(binaries["pc"]), "--json", "status"], cwd=ROOT,
                    env=pc_env, capture_output=True, text=True, check=False, timeout=10,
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
                if (not isinstance(body, dict) or body.get("online") is not True
                        or body.get("vm_state") != "running" or body.get("stream_supported") is not True):
                    raise RuntimeError(f"gate did not report a running stream-capable station: {body!r}")
                extra["status"] = body
                extra["handshakes"] = ["vm-agent<->station", "station<->compute-gate", "protocol-client<->compute-gate"]
                pc.sendall(frame({"t": "jobs", "id": 2, "body": {}}))
                jobs = read_frame(pc)
                if jobs.get("t") != "reply" or jobs.get("id") != 2 or jobs.get("body") != {"jobs": VM_JOBS}:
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
        return {"skipped": False, "processes": names, **extra, "cleanup": cleanup}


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
    except (OSError, subprocess.CalledProcessError, subprocess.TimeoutExpired, RuntimeError, json.JSONDecodeError) as exc:
        print(f"four-process smoke failed: {exc}", file=sys.stderr)
        raise SystemExit(1) from None
