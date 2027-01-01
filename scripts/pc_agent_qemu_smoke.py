"""Exercise the rebuilt Linux pc-agent and compute-gate in a no-NIC guest.

Only this disposable initramfs creates a deployment-shaped /run/compute.
The PC and gate run under distinct non-root UIDs. All interprocess links
are local sockets and pipes. A missing QEMU runtime yields a skip.
"""

from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import subprocess
import sys


sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from qemu_lab import ROOT, find_runtime, run_guest


MARK = "PC_AGENT_QEMU_SMOKE "
PROGRAMS = ("pc-agent", "pc", "compute-gate", "station", "vm-agent")
CHECKS = ("stream_handshake", "pid_lock", "wrong_path_rejected", "cancel_exit", "non_root_agent",
          "no_nic", "gate_peer_verified", "identity_mismatch_rejected", "root_rejected",
          "reconnected", "port_reset", "port_round_trip", "stream_detached", "pid_released", "jobs_forwarded",
          "environment_forwarded", "tool_files_configured", "port_not_ready_rejected",
          "native_port_cli", "port_audit")


GUEST_RUNNER = r'''import fcntl, hashlib, json, os, signal, socket, stat, struct, subprocess, sys, time
from pathlib import Path

LAB = Path("/lab")
sys.path.insert(0, str(LAB))
import four_process_smoke as wiring

SOCKET = Path("/run/compute/gate.sock")
PID = Path("/tmp/pc-agent.pid")
IDENTITY = Path("/tmp/pc-agent-identity.json")
PC = dict(user=1000, group=1000, extra_groups=[])
GATE = dict(user=1001, group=1001, extra_groups=[1000])
BINARIES = {name.replace("-", "_"): LAB / name
            for name in ("pc-agent", "pc", "compute-gate", "station", "vm-agent")}

def check(condition, detail):
    if not condition:
        raise RuntimeError(detail)

def temporary_probe():
    args = [sys.executable, "-IB", str(LAB / "four_process_smoke.py")]
    for key, binary in BINARIES.items():
        args.extend(["--" + key.replace("_", "-"), str(binary)])
    response = subprocess.run(args, stdin=subprocess.DEVNULL, capture_output=True, timeout=45, **PC)
    check(response.returncode == 0, response.stderr.decode("utf-8", "replace"))
    result = json.loads(response.stdout)
    guard = result["pc_agent_guard"]
    check(not result["skipped"] and result["station_connected"] and result["vm_connected"]
          and guard["guard"] == "temporary_path" and guard["exit_code"] == 1, result)
    return result["cleanup"], guard["rejected"]

def process_uid(process, account):
    fields = dict(line.split(":", 1) for line in Path(f"/proc/{process.pid}/status").read_text().splitlines())
    uid = int(fields["Uid"].split()[0])
    check(list(map(int, fields["Uid"].split())) == [account["user"]] * 4
          and list(map(int, fields["Gid"].split())) == [account["group"]] * 4
          and list(map(int, fields["Groups"].split())) == account["extra_groups"]
          and int(fields["CapEff"], 16) == 0, f"unexpected credentials on pid {process.pid}")
    return uid

def check_gate(gate):
    owner = process_uid(gate, GATE)
    for path, kind, mode in [(SOCKET.parent, stat.S_ISDIR, 0o750), (SOCKET, stat.S_ISSOCK, 0o660)]:
        entry = path.lstat()
        check(kind(entry.st_mode) and stat.S_IMODE(entry.st_mode) == mode
              and (entry.st_uid, entry.st_gid) == (owner, PC["group"]), (path, entry))
    check(SOCKET.lstat().st_nlink == 1, "gate socket link count")
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as probe:
        probe.settimeout(5)
        probe.connect(str(SOCKET))
        peer = struct.unpack("3i", probe.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
        check(peer == (gate.pid, owner, GATE["group"]), ("gate peer", peer))
    return owner

def pc(*args):
    response = subprocess.run([BINARIES["pc"], "--json", *args], env=dict(os.environ, PC_SOCKET=str(SOCKET)),
                              stdin=subprocess.DEVNULL, capture_output=True, timeout=10, **PC)
    check(response.returncode == 0, (args, response.stderr.decode("utf-8", "replace")))
    return json.loads(response.stdout)

def port_text(*args, code=0):
    # Only the rebuilt CLI and the fixture's anonymous mux reservations
    # are exercised. The addresses in its display text are never contacted.
    response = subprocess.run([BINARIES["pc"], "port", *args], **PC,
                              env=dict(HOME="/tmp", PATH="/usr/bin:/bin", LANG="C.UTF-8", PC_SOCKET=str(SOCKET)),
                              stdin=subprocess.DEVNULL, capture_output=True, timeout=10)
    check(response.returncode == code and not (response.stdout if code else response.stderr),
          ("pc port", args, response.returncode, response.stdout, response.stderr))
    return (response.stderr if code else response.stdout).decode("utf-8")

def native_port_sequence():
    empty = "当前没有已登记的虚拟机端口\n"
    rows = [port_text(), port_text("18081"), port_text("--列出"), port_text("18081", "--关"), port_text("--列出")]
    check(rows == [empty, "已开启 TCP 转发 127.0.0.1:18081。HTTP 服务可在隔离区访问 http://127.0.0.1:18081/\n",
                   "127.0.0.1:18081\n", "端口 18081 的转发已关闭\n", empty], ("port display", rows))
    check(pc("port", "list") == {"ports": []}, "closed reservation visible through JSON")
    return [line.rstrip("\n") for line in rows]

def expect_stream(connected, agent=None):
    deadline = time.monotonic() + 20
    while True:
        if agent is not None and agent.poll() is not None:
            raise RuntimeError(("pc-agent exited", agent.returncode, agent.stderr.read().decode("utf-8", "replace")))
        status = pc("status")
        check(status.get("online") is True and status.get("stream_supported") is True
              and status.get("vm_port_supported") is True and status.get("vm_state") == "running"
              and "native" in status.get("effective", []), status)
        if status.get("stream_connected", False) is connected:
            return connected
        check(time.monotonic() < deadline, ("stream_connected", connected, status))
        time.sleep(.15)

def locked_by(agent):
    check(agent.poll() is None and PID.read_text().strip() == str(agent.pid), "agent PID changed")
    entry = PID.lstat()
    check(stat.S_ISREG(entry.st_mode) and entry.st_uid == PC["user"]
          and stat.S_IMODE(entry.st_mode) == 0o600, entry)
    return pid_locked()

def pid_locked():
    with PID.open("rb") as handle:
        try:
            fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
        except BlockingIOError:
            return True
        return False

def agent_args(route=SOCKET):
    return [BINARIES["pc_agent"], "--socket", route, "--pid-file", PID, "--identity-file", IDENTITY]

def agent_code(expected, route=SOCKET, account=PC):
    response = subprocess.run(agent_args(route), stdin=subprocess.DEVNULL, capture_output=True,
                              timeout=10, **account)
    check(response.returncode == expected, ("pc-agent code", response.returncode, expected))
    return response.returncode

def exercise():
    interfaces = sorted(os.listdir("/sys/class/net"))
    check(interfaces == ["lo"], interfaces)
    temporary, wrong_path_rejected = temporary_probe()
    SOCKET.parent.mkdir(parents=True, mode=0o750)
    os.chown(SOCKET.parent, GATE["user"], PC["group"])
    os.chmod(SOCKET.parent, 0o750)
    # This synthetic metadata exercises local route preflight only. It is
    # never used to issue credentials, modify policy or make a network call.
    IDENTITY.write_text(json.dumps(dict(v=1, socket=str(SOCKET), pairId="0123456789abcdef",
                    keyFingerprint="SHA256:local-guest-fixture",
                    tokenSha256=hashlib.sha256(b"offline-test-fixture").hexdigest())))
    os.chmod(IDENTITY, 0o600)
    os.chown(IDENTITY, PC["user"], PC["group"])
    root = agent_code(2, account={})
    wrong_identity = agent_code(2, SOCKET.with_name("gate-2.sock"))
    check(not PID.exists(), "preflight rejection touched PID file")

    agent = None
    gate_pids, streams, audit_ids, shutdowns = [], [], [], []
    ports, jobs, query_ids, port_ops = [], [], [], []
    try:
        for attempt in (1, 2):
            work = Path(f"/tmp/stack-{attempt}")
            work.mkdir(mode=0o700)
            os.chown(work, GATE["user"], GATE["group"])
            with wiring.running_stack(work, BINARIES, SOCKET, account=GATE) as (vm, station, gate, shutdown):
                gate_uid = check_gate(gate)
                gate_pids.append(gate.pid)
                if attempt == 1:
                    streams.append(expect_stream(False))
                    refused = port_text("18081", code=1)
                    check(refused == "流连接尚未就绪，请先运行 pc vm connect\n" and not PID.exists(),
                          ("unattached port", refused))
                    agent = subprocess.Popen(agent_args(), stdin=subprocess.DEVNULL,
                                             stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, **PC)
                streams.append(expect_stream(True, agent))
                uid = process_uid(agent, PC)
                check(locked_by(agent), "PID lease lost")
                jobs.append(pc("jobs"))
                check(jobs[-1] == wiring.VM_JOBS, ("missing VM-only job", jobs[-1]))
                env = pc("exec", "--", "printenv", "HOME", "USER", "TZ", "LANG", "LANGUAGE", "HTTP_PROXY")
                check(env["code"] == 0 and env["state"] == "done" and env["stdout"] ==
                      "/home/dev\ndev\nAsia/Shanghai\nzh_CN.UTF-8\nzh_CN:zh\nhttp://127.0.0.1:3128\n",
                      ("unexpected guest environment", env))
                query_ids.append(env["id"])
                for name, token in ((".m2/settings.xml", b"<id>wscompute-https</id>"),
                                    (".gradle/gradle.properties", b"systemProp.http.proxyPort=3128")):
                    target = work / "vm-home" / name
                    info = target.lstat()
                    check(stat.S_ISREG(info.st_mode) and stat.S_IMODE(info.st_mode) == 0o600
                          and info.st_uid == GATE["user"] and token in target.read_bytes(), ("guest setup", name))
                ports.append(pc("port", "list")["ports"])
                check(ports[-1] == [], "stale port after attachment")
                ports.append(pc("port", "open", "18080")["ports"])
                check(ports[-1] == [18080], "mux Open/Accepted failed")
                if attempt == 1:
                    second = agent_code(4)
                    check(locked_by(agent), "duplicate process disturbed PID lease")
                    # Leave the reservation open. Stopping the gate must drop
                    # it and trigger a new stream from this same agent.
                else:
                    ports.append(pc("port", "close", "18080")["ports"])
                    check(ports[-1] == [], "mux Fin failed")
                    native_lines = native_port_sequence()
                    check(locked_by(agent), "port commands changed agent ownership")
                    agent.send_signal(signal.SIGTERM)
                    check(agent.wait(timeout=10) == 0, "SIGTERM did not cancel the agent cleanly")
                    streams.append(expect_stream(False))
                    released = not pid_locked()
                    check(released, "PID lock not released on SIGTERM")
                check(vm.poll() is None and station.poll() is None and gate.poll() is None, "stack exited early")
            shutdowns.append(shutdown)
            records = [json.loads(line) for line in (work / "gate-audit.jsonl").read_text().splitlines()]
            requests = [row for row in records if row.get("request") == "port"]
            check(all(row.get("response") == "reply" and row.get("id") == 2 for row in requests),
                  ("port command bypassed status or failed", requests))
            port_ops.append([row.get("op") for row in requests])
            accepted = [(row.get("id"), row.get("response")) for row in records if row.get("request") == "stream.pc"]
            check(accepted == [(1, "reply")], ("stream.pc audit", accepted))
            audit_ids.append(accepted[0][0])
            if attempt == 1:
                # Leave the route absent beyond the first one-second retry.
                time.sleep(1.25)
                check(not SOCKET.exists() and locked_by(agent), "agent did not survive the outage")
        return dict(temporary=temporary, shutdowns=shutdowns, gate_pids=gate_pids, agent_pid=agent.pid,
                    interfaces=[name for name in interfaces if name != "lo"], no_nic=interfaces == ["lo"],
                    uid=uid, gate_uid=gate_uid, non_root_agent=uid == 1000, gate_peer_verified=gate_uid == 1001,
                    stream_connected=streams, stream_request_ids=audit_ids, stream_handshake=audit_ids == [1, 1],
                    reconnected=gate_pids[0] != gate_pids[1] and streams == [False, True, True, False],
                    cancel_exit=agent.returncode == 0, stream_detached=not streams[-1],
                    identity_mismatch_rejected=wrong_identity == 2, root_rejected=root == 2,
                    wrong_path_rejected=wrong_path_rejected, pid_lock=second == 4, pid_released=released,
                    jobs_forwarded=jobs == [wiring.VM_JOBS, wiring.VM_JOBS],
                    environment_forwarded=len(set(query_ids)) == 2, tool_files_configured=True,
                    port_states=ports, port_reset=ports[1:3] == [[18080], []],
                    port_round_trip=ports[2:] == [[], [18080], []],
                    port_not_ready_rejected=refused == "流连接尚未就绪，请先运行 pc vm connect\n",
                    native_port_lines=native_lines, native_port_cli=len(native_lines) == 5,
                    port_operations=port_ops,
                    port_audit=port_ops == [["list", "open"],
                                            ["list", "open", "close", "list", "open", "list", "close", "list", "list"]])
    finally:
        if agent is not None:
            if agent.poll() is None:
                agent.kill()
                agent.wait(timeout=5)
            agent.stderr.close()

print("PC_AGENT_QEMU_SMOKE " + json.dumps(exercise(), separators=(",", ":")), flush=True)
'''.encode()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runtime", help="directory containing qemu-system-x86_64.exe, kernel and base.cpio.gz")
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    runtime = find_runtime(args.runtime)
    if runtime is None:
        if args.runtime is not None:
            parser.error("the explicitly requested QEMU runtime is unavailable or incomplete")
        print(json.dumps({"skipped": True, "reason": "QEMU Linux runtime not found"}, ensure_ascii=False))
        return 0
    result = run_guest(runtime, args.go, PROGRAMS, GUEST_RUNNER, MARK,
                       files={"four_process_smoke.py": (ROOT / "scripts/four_process_smoke.py").read_bytes()})
    result["pc_agent_sha256"] = result["binaries_sha256"]["pc-agent"]
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return 0 if all(result.get(key) is True for key in CHECKS) else 1


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, subprocess.CalledProcessError, subprocess.TimeoutExpired, RuntimeError, json.JSONDecodeError) as exc:
        print(f"pc-agent QEMU smoke failed: {exc}", file=sys.stderr)
        raise SystemExit(1) from None
