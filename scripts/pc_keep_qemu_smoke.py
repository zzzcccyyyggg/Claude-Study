"""Exercise pc-agent --keep with three independent gates in a no-NIC RAM guest."""

from __future__ import annotations

import argparse
import json
from pathlib import Path
import subprocess
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from qemu_lab import ROOT, find_runtime, run_guest


MARK = "PC_KEEP_QEMU_SMOKE "
PROGRAMS = ("pc-agent", "pc", "compute-gate", "station", "vm-agent")

# Only the RAM guest runs this supervisor. No host directory is mounted.
GUEST_RUNNER = r'''import ctypes, fcntl, json, os, signal, socket, stat, struct, subprocess, sys, time
from contextlib import contextmanager
from pathlib import Path

LAB = Path("/lab")
sys.path.insert(0, str(LAB))
import four_process_smoke as wiring

RUN = Path("/run/workspace-compute/ws01")
DEFAULT = Path("/run/compute")
HOME = Path("/tmp/keep-home")
CACHE = HOME / ".cache/pc"
PC = dict(user=1000, group=1000, extra_groups=[], umask=0o077)
GATE = dict(user=1001, group=1001, extra_groups=[1000])
BINARIES = {name.replace("-", "_"): LAB / name
            for name in ("pc-agent", "pc", "compute-gate", "station", "vm-agent")}
SLOTS = (1, 2, 3)
FIRST = (1, 3)
ROUTES = {n: RUN / ("gate.sock" if n == 1 else f"gate-{n}.sock") for n in SLOTS}
LOCKS = {n: CACHE / ("pc-agent.pid" if n == 1 else f"pc-agent-{n}.pid") for n in SLOTS}
PC_ENV = dict(HOME=str(HOME), PATH="/usr/bin:/bin", LANG="C.UTF-8")
LABELS = ("甲", "乙", "丙")

def check(condition, detail):
    if not condition:
        raise RuntimeError(detail)

def publish_inventory():
    # Both paths live in this guest's private RAM root. Mirror the deployed
    # workspace bind so the CLI can discover its default gate without a
    # socket override. The keeper keeps using its original service path.
    check(not os.path.lexists("/usr/local/bin/pc-agent"), "unexpected installed agent")
    source = RUN / "stations.json"
    with source.open("x", encoding="utf8") as f:
        json.dump(dict(mode="multi", max=3, stations=[dict(slot=n, label=LABELS[n-1]) for n in SLOTS]), f)
    source.chmod(0o444)
    DEFAULT.mkdir(mode=0o750)
    libc = ctypes.CDLL(None, use_errno=True)
    bind = 4096  # MS_BIND
    if libc.mount(os.fsencode(RUN), os.fsencode(DEFAULT), None, ctypes.c_ulong(bind), None):
        raise OSError(ctypes.get_errno(), "guest workspace bind")
    flags = bind | 32 | 1 | 2 | 4 | 8  # MS_REMOUNT | RDONLY | NOSUID | NODEV | NOEXEC
    if libc.mount(None, os.fsencode(DEFAULT), None, ctypes.c_ulong(flags), None):
        raise OSError(ctypes.get_errno(), "read-only guest workspace bind")
    catalog = DEFAULT / "stations.json"
    info = catalog.lstat()
    check(DEFAULT.samefile(RUN) and catalog.samefile(source) and stat.S_ISREG(info.st_mode)
          and info.st_uid == 0 and stat.S_IMODE(info.st_mode) == 0o444
          and os.statvfs(DEFAULT).f_flag & os.ST_RDONLY, "unexpected guest inventory mount")

def credentials(process, account):
    check(process.poll() is None, ("process exited", process.pid, process.returncode))
    fields = dict(line.split(":", 1) for line in Path(f"/proc/{process.pid}/status").read_text().splitlines())
    for field, key in (("Uid", "user"), ("Gid", "group")):
        check(list(map(int, fields[field].split())) == [account[key]] * 4, (process.pid, field))
    check(list(map(int, fields["Groups"].split())) == account["extra_groups"]
          and int(fields["CapEff"], 16) == 0, ("unexpected privileges", process.pid))
    if "umask" in account:
        check(int(fields["Umask"], 8) == account["umask"], ("umask", process.pid))

def gate_peer(gate, slot):
    credentials(gate, GATE)
    route = ROUTES[slot]
    entry = route.lstat()
    check(stat.S_ISSOCK(entry.st_mode) and stat.S_IMODE(entry.st_mode) == 0o660
          and entry.st_nlink == 1 and (entry.st_uid, entry.st_gid) == (GATE["user"], PC["group"]), (slot, entry))
    with socket.socket(socket.AF_UNIX, socket.SOCK_STREAM) as probe:
        probe.settimeout(5)
        probe.connect(str(route))
        peer = struct.unpack("3i", probe.getsockopt(socket.SOL_SOCKET, socket.SO_PEERCRED, 12))
        check(peer == (gate.pid, GATE["user"], GATE["group"]), (slot, peer, gate.pid))

def pc(slot, *args):
    response = subprocess.run([BINARIES["pc"], "--json", *args], cwd=HOME, **PC,
                              env=dict(PC_ENV, PC_SOCKET=str(ROUTES[slot])),
                              stdin=subprocess.DEVNULL, capture_output=True, timeout=12)
    check(response.returncode == 0, (slot, args, response.returncode, response.stderr.decode("utf8", "replace")))
    return json.loads(response.stdout)

def stream(slot, connected, agent=None):
    deadline = time.monotonic() + 35
    while True:
        if agent is not None and agent.poll() is not None:
            raise RuntimeError(("keeper exited", agent.returncode, agent.stderr.read().decode("utf8", "replace")))
        state = pc(slot, "status")
        check(state.get("online") and state.get("stream_supported") and state.get("vm_port_supported")
              and state.get("vm_state") == "running" and "native" in state.get("effective", []), (slot, state))
        if state.get("stream_connected", False) is connected:
            return
        check(time.monotonic() < deadline, ("stream state timeout", slot, connected, state))
        time.sleep(.35)

def lease(slot, pid, held):
    path = LOCKS[slot]
    entry = path.lstat()
    check(stat.S_ISREG(entry.st_mode) and stat.S_IMODE(entry.st_mode) == 0o600
          and (entry.st_uid, entry.st_gid) == (PC["user"], PC["group"]) and entry.st_nlink == 1
          and path.read_bytes() == f"{pid}\n".encode(), (slot, entry))
    with path.open("rb") as handle:
        try:
            fcntl.flock(handle, fcntl.LOCK_EX | fcntl.LOCK_NB)
            locked = False
        except BlockingIOError:
            locked = True
    check(locked is held, ("flock", slot, locked, held))
    return entry.st_ino

def exercise():
    interfaces = sorted(os.listdir("/sys/class/net"))
    check(interfaces == ["lo"], interfaces)
    RUN.mkdir(parents=True, mode=0o750)
    os.chown(RUN, GATE["user"], PC["group"])
    os.chmod(RUN, 0o750)
    publish_inventory()
    HOME.mkdir(mode=0o700)
    os.chown(HOME, PC["user"], PC["group"])
    epochs, samples, inodes = [], [], {}
    audits, routed = {}, []

    @contextmanager
    def stack(slot, generation=1):
        tag = f"slot-{slot}-round-{generation}"
        work = Path("/tmp") / tag
        work.mkdir(mode=0o700)
        os.chown(work, GATE["user"], GATE["group"])
        jobs = [dict(wiring.VM_JOBS[0], id=tag)]
        account = dict(GATE, env=dict(PC_ENV, HOME=str(work)))
        with wiring.running_stack(work, BINARIES, ROUTES[slot], account=account,
                                  cwd=work, vm_jobs=jobs) as (vm, station, gate, cleanup):
            gate_peer(gate, slot)
            audits[slot] = work / "gate-audit.jsonl"
            for proc in (vm, station, gate):
                credentials(proc, GATE)
                check(Path(f"/proc/{proc.pid}/cwd").resolve() == work, (tag, proc.pid, "cwd"))
            check(pc(slot, "jobs") == jobs, ("VM marker", tag))
            yield gate
        rows = [json.loads(line) for line in (work / "gate-audit.jsonl").read_text().splitlines()]
        streams = [(row.get("id"), row.get("response")) for row in rows if row.get("request") == "stream.pc"]
        check(streams == [(1, "reply")], (tag, "handshakes", streams))
        epochs.append(dict(slot=slot, generation=generation, vm_marker=tag, gate_pid=gate.pid,
                           stream_request_ids=[item[0] for item in streams], **cleanup))

    def snapshot(phase, agent, expected, *, held=True):
        if held:
            credentials(agent, PC)
        actual = {}
        for slot, wanted in expected.items():
            stream(slot, held, agent if held else None)
            actual[slot] = pc(slot, "port", "list")["ports"]
            check(actual[slot] == wanted, (phase, slot, actual, expected))
        for slot in SLOTS:
            if slot in expected or slot in inodes:
                inode = lease(slot, agent.pid, held)
                check(inodes.setdefault(slot, inode) == inode, ("lock replaced", slot))
            else:
                check(not LOCKS[slot].exists(), ("unseen slot locked", slot))
        check(len(set(inodes.values())) == len(inodes), ("shared PID file", inodes))
        samples.append(dict(phase=phase, ports=actual, held=sorted(inodes) if held else []))

    def reserve(slot):
        # The offline port table reserves a mux ID only. It does not bind TCP.
        port = 18080 + slot
        check(pc(slot, "port", "open", str(port))["ports"] == [port], ("reservation", slot))

    def check_routing(phase, agent):
        # The gates log each response before sending it. Compare just the
        # new records for each invocation, preserving station attribution.
        def invoke(args, code, stdout, stderr, expected):
            check(not os.path.lexists("/usr/local/bin/pc-agent"), "unexpected installed agent")
            offsets = {n: audits[n].stat().st_size for n in SLOTS}
            response = subprocess.run([BINARIES["pc"], *args], cwd=HOME, env=PC_ENV, **PC,
                                      stdin=subprocess.DEVNULL, capture_output=True, timeout=15)
            output = response.stdout.decode("utf8")
            error = response.stderr.decode("utf8")
            check((response.returncode, output, error) == (code, stdout, stderr),
                  (phase, args, response.returncode, output, error))
            observed = {}
            for n in SLOTS:
                with audits[n].open("rb") as f:
                    f.seek(offsets[n])
                    rows = [json.loads(line) for line in f]
                check(all(r["id"] == 1 and r["response"] == "reply" for r in rows), (phase, n, rows))
                observed[str(n)] = [r["request"] + (":" + r["op"] if "op" in r else "") for r in rows]
            check(observed == expected, (phase, args, observed, expected))
            return observed

        for n in SLOTS:
            check(ROUTES[n].samefile(DEFAULT / ROUTES[n].name), ("gate alias", n))
            stream(n, True, agent)
        ready = "Linux 虚拟机的隔离区流连接已就绪\n"
        lines = "".join(f"{n} 号算力站（{LABELS[n-1]}）：{ready}" for n in SLOTS)
        all_slots = invoke(["vm", "connect"], 0, lines, "",
                           {"1": ["status"], "2": ["status", "status"], "3": ["status", "status"]})
        chosen = invoke(["--站", "2", "vm", "connect"], 0, ready, "",
                        {"1": [], "2": ["status"], "3": []})
        blocked = invoke(["--站", "2", "port", "18081"], 1, "",
                         "端口 18081 已被 1 号算力站占用：换一个端口，或先关掉那边的（pc --站 1 port 18081 --关）\n",
                         {"1": ["port:list"], "2": [], "3": []})
        check(not (HOME / ".local/state/pc/station").exists(), "one-shot station persisted")
        for n in SLOTS:
            check(lease(n, agent.pid, True) == inodes[n], ("keeper ownership changed", n))
        routed.append(dict(phase=phase, all_slots=all_slots, chosen=chosen, conflict=blocked))

    with stack(1) as first, stack(3) as third:
        for slot in FIRST:
            stream(slot, False)
        agent = subprocess.Popen([BINARIES["pc_agent"], "--keep", "--socket", ROUTES[1]],
                                 cwd=HOME, env=PC_ENV, stdin=subprocess.DEVNULL,
                                 stdout=subprocess.DEVNULL, stderr=subprocess.PIPE, **PC)
        try:
            for slot in FIRST:
                stream(slot, True, agent)
                reserve(slot)
            check(not ROUTES[2].exists(), "second gate started early")
            stable = {1: [18081], 3: [18083]}
            snapshot("before_join", agent, stable)
            with stack(2) as middle:
                stream(2, True, agent)
                reserve(2)
                snapshot("joined", agent, {**stable, 2: [18082]})
                check_routing("joined", agent)
                duplicate = subprocess.run([BINARIES["pc_agent"], "--socket", ROUTES[2]],
                                           cwd=HOME, env=PC_ENV, stdin=subprocess.DEVNULL,
                                           capture_output=True, timeout=10, **PC)
                check(duplicate.returncode == 4, ("duplicate lock", duplicate.returncode))
            # Leave slot 2 absent beyond the first one-second stream retry.
            time.sleep(1.25)
            check(not ROUTES[2].exists(), "slot 2 socket survived shutdown")
            snapshot("second_offline", agent, stable)
            with stack(2, 2) as replacement:
                check(replacement.pid != middle.pid, "slot 2 did not restart")
                snapshot("second_reconnected", agent, {**stable, 2: []})
                reserve(2)
                snapshot("second_reopened", agent, {**stable, 2: [18082]})
                check_routing("second_reopened", agent)
                gate_peer(first, 1)
                gate_peer(third, 3)
                agent.send_signal(signal.SIGTERM)
                check(agent.wait(timeout=12) == 0, ("SIGTERM", agent.returncode))
                snapshot("agent_stopped", agent, {n: [] for n in SLOTS}, held=False)
        finally:
            if agent.poll() is None:
                agent.kill()
                agent.wait(timeout=5)
            agent.stderr.close()
    check(not any(route.exists() for route in ROUTES.values()), "gate socket leaked")
    return dict(no_nic=interfaces == ["lo"], interfaces=interfaces, uid=PC["user"], gate_uid=GATE["user"],
                agent_pid=agent.pid, agent_exit=agent.returncode, duplicate_exit=duplicate.returncode,
                pid_files=[LOCKS[n].name for n in SLOTS], lock_inodes=[inodes[n] for n in SLOTS],
                samples=samples, routed=routed,
                epochs=sorted(epochs, key=lambda item: (item["slot"], item["generation"])))

print("PC_KEEP_QEMU_SMOKE " + json.dumps(exercise(), separators=(",", ":")), flush=True)
'''.encode()


def verify_report(result: dict) -> dict[str, bool]:
    """Check the complete sequence as well as each guest-side assertion."""
    phases = ("before_join", "joined", "second_offline", "second_reconnected", "second_reopened", "agent_stopped")
    samples = result["samples"]
    if [row["phase"] for row in samples] != list(phases):
        raise RuntimeError("incomplete pc-agent --keep sequence")
    stable = {"1": [18081], "3": [18083]}
    joined = {**stable, "2": [18082]}
    held = [row["held"] for row in samples]
    epochs = result["epochs"]
    routed = result["routed"]
    if [row["phase"] for row in routed] != ["joined", "second_reopened"]:
        raise RuntimeError("incomplete multistation command sequence")
    expected = [(1, 1), (2, 1), (2, 2), (3, 1)]
    return {
        "isolated": result["no_nic"] and result["interfaces"] == ["lo"]
                    and (result["uid"], result["gate_uid"]) == (1000, 1001),
        "late_join": samples[0]["ports"] == stable and samples[1]["ports"] == joined,
        "vm_connect_all": all(row["all_slots"] == {"1": ["status"], "2": ["status", "status"],
                                                    "3": ["status", "status"]} for row in routed),
        "vm_connect_selected": all(row["chosen"] == {"1": [], "2": ["status"], "3": []} for row in routed),
        "port_conflict": all(row["conflict"] == {"1": ["port:list"], "2": [], "3": []} for row in routed),
        "second_restart": samples[2]["ports"] == stable
                          and samples[3]["ports"] == {**stable, "2": []}
                          and samples[4]["ports"] == joined,
        "three_locks": result["pid_files"] == ["pc-agent.pid", "pc-agent-2.pid", "pc-agent-3.pid"]
                       and len(set(result["lock_inodes"])) == 3 and result["duplicate_exit"] == 4
                       and held[0] == [1, 3] and all(slots == [1, 2, 3] for slots in held[1:-1])
                       and not held[-1],
        "independent_gates": [(row["slot"], row["generation"]) for row in epochs] == expected
                             and len({row["gate_pid"] for row in epochs}) == 4
                             and [row["vm_marker"] for row in epochs] == [f"slot-{n}-round-{g}" for n, g in expected]
                             and all(row["stream_request_ids"] == [1] for row in epochs),
        "clean_exit": result["agent_exit"] == 0 and samples[-1]["ports"] == {"1": [], "2": [], "3": []}
                      and all(row["processes_exited"] and row["socket_removed"] and row["relay_threads_stopped"]
                              and row["exit_codes"] == [0, 0, 0] for row in epochs),
    }


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runtime", help="directory containing qemu-system-x86_64.exe, kernel and base.cpio.gz")
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    runtime = find_runtime(args.runtime)
    if runtime is None:
        if args.runtime is not None:
            parser.error("the explicitly requested QEMU runtime is unavailable or incomplete")
        print(json.dumps({"skipped": True, "reason": "QEMU Linux runtime not found"}))
        return 0
    result = run_guest(runtime, args.go, PROGRAMS, GUEST_RUNNER, MARK, timeout=240,
                       files={"four_process_smoke.py": (ROOT / "scripts/four_process_smoke.py").read_bytes()})
    result["checks"] = verify_report(result)
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return 0 if all(result["checks"].values()) else 1


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, subprocess.CalledProcessError, subprocess.TimeoutExpired, RuntimeError, json.JSONDecodeError) as exc:
        print(f"pc-agent --keep QEMU smoke failed: {exc}", file=sys.stderr)
        raise SystemExit(1) from None
