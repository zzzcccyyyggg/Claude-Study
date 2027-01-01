"""Check the offline workspace controller and station import in a disposable no-NIC guest.

Only synthesized records and templates are used. The archived Python package
provides reference parsers and renderers inside the guest, never a host CLI.
"""

from __future__ import annotations

import argparse
import io
import json
from pathlib import Path
import subprocess
import sys
import zipfile

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from qemu_lab import ROOT, find_runtime, run_guest


MARK = "WORKSPACE_QEMU_SMOKE "
PROGRAMS = ("workspace-ctl", "station")
ARCHIVE = ROOT / "recovered/original-deployment/usr/local/lib/workspace-mgr"
TEMPLATES = ("wsNN.service", "wsNN.slice", "wsNN-files.service")


def reference_files() -> dict[str, bytes]:
    # The ZIP contains the original package structure and unmodified sources.
    # No archived module is imported by the host-side script.
    stream = io.BytesIO()
    with zipfile.ZipFile(stream, "w") as archive:
        for source in sorted((ARCHIVE / "workspace_ctl").glob("*.py")):
            archive.writestr(zipfile.ZipInfo("workspace_ctl/" + source.name), source.read_bytes())
    files = {"reference.zip": stream.getvalue()}
    files.update({name: (ARCHIVE / "templates" / name).read_bytes() for name in TEMPLATES})
    return files


GUEST = r'''import array, fcntl, json, os, stat, subprocess, sys, termios, time
from pathlib import Path

LAB = Path("/lab")
CTL, STATION = str(LAB / "workspace-ctl"), str(LAB / "station")

def check(condition, reason):
    if not condition:
        raise RuntimeError(reason)

if len(sys.argv) == 1:
    # qemu_lab runs init as root. The complete exercise, including creation
    # of fixtures, reference calculations and both Go programs, runs as 1000.
    child = subprocess.run([sys.executable, "-IB", "-X", "utf8", __file__, "exercise"],
                           stdin=subprocess.DEVNULL, user=1000, group=1000, extra_groups=[],
                           umask=0o077, env=dict(os.environ, GOMAXPROCS="1"))
    raise SystemExit(child.returncode)

check(os.getresuid() == (1000,) * 3 and os.getresgid() == (1000,) * 3 and not os.getgroups(),
      "guest runner must be unprivileged")
check(os.listdir("/sys/class/net") == ["lo"], "unexpected guest interface")
status = dict(line.split(":", 1) for line in Path("/proc/self/status").read_text().splitlines())
check(int(status["CapEff"], 16) == 0, "guest capabilities")

def restrict(event, args):
    if event == "subprocess.Popen":
        executable, argv = args[:2]
        allowed = ((executable == CTL and argv[1] == "--offline-root") or
                   (executable == STATION and argv[1] in ("-offline-host-import", "-offline-host-export")))
        check(allowed, "unexpected guest program")
    if event in ("os.system", "os.exec", "os.spawn", "socket.connect", "socket.bind"):
        raise RuntimeError("unexpected host operation")

sys.addaudithook(restrict)
sys.path.insert(0, "/lab/reference.zip")
import workspace_ctl
from workspace_ctl import compute, contacts, errors, features, homefile, render, resources, role, state

BASE = Path("/tmp/copy")
STATE = "var/lib/workspace-ctl/state.json"
LIMITS = "etc/workspace-mgr/limits.conf"
COMM = "etc/workspace-mgr/wxbridge/ws02"
REGISTRY = "var/lib/workspace-compute/ws01/stations.json"
RUNTIME = "run/workspace-compute/ws01/stations.json"
PROFILE = "COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=3\n"
COUNTS = {"workspace-ctl": 0, "station": 0}

def write(path, data):
    path.parent.mkdir(parents=True, exist_ok=True)
    if isinstance(data, str):
        data = data.encode()
    elif not isinstance(data, bytes):
        data = json.dumps(data, ensure_ascii=False).encode()
    path.write_bytes(data)

def load(path):
    return json.loads(path.read_bytes())

def inventory(root, stopped=False):
    times = {"createdAt":"2025-01-01T00:00:00Z","updatedAt":"2025-01-01T00:00:00Z"}
    work = dict(times, state="stopped" if stopped else "running", port=6768, user="lab_work")
    comm = dict(times, state="running", port=6769, user="lab_comm", role="comm", target="ws01",
                contact="示例", link={"enabled":True, "paired":True})
    write(root / STATE, {"version":1,"workspaces":{"ws01":work,"ws02":comm}})
    write(root / LIMITS, PROFILE)

def checked_reply(code, out, err, expected, label):
    COUNTS["workspace-ctl"] += 1
    check(code == expected and not err and out.count(b"\n") == 1,
          ("ctl", label, code, expected, err[-300:], out[-300:]))
    check(b"DENIED_MARKER" not in out and b"/tmp/" not in out, "private diagnostic")
    result = json.loads(out)
    check(result["ok"] == (expected == 0), ("wrong status", label))
    if expected:
        check(set(result) == {"ok","code","step","message"} and result["code"] == expected
              and result["step"] and result["message"], label)
        return result
    check(set(result) == {"ok","data"}, label)
    return result["data"]

def ctl(*args, root=BASE, body=None, expected=0):
    raw = b"" if body is None else json.dumps(body, ensure_ascii=False).encode()
    p = subprocess.run([CTL, "--offline-root", str(root), "--", *args], input=raw,
                       capture_output=True, timeout=15)
    return checked_reply(p.returncode, p.stdout, p.stderr, expected, args)

def station(action, src, dst):
    p = subprocess.run([STATION, "-offline-host-" + action, str(src), str(dst)],
                       stdin=subprocess.DEVNULL, capture_output=True, timeout=25)
    COUNTS["station"] += 1
    check(p.returncode == 0 and not p.stderr, ("station", action, p.returncode, p.stderr[-300:]))
    result = json.loads(p.stdout)
    check((result["zones"], result["routes"], result["comm"], result["work"]) ==
          (2, 1, "ws02", "ws01"), ("wrong assignment", action))
    return result["files"]

def reference_state(root):
    rows = load(root / STATE)["workspaces"]
    for key, row in rows.items():
        normalized = state._public(state._normalize(key, row))
        check(row == json.loads(json.dumps(normalized)), ("original state normalization", key))
    return rows

def communication():
    inventory(BASE)
    path = BASE / COMM
    body = {"contacts":[{"name":"示例","agent":"codex","model":"m-1","effort":"high"},{"name":"助手甲"}],
            "groups":[{"name":"项目组","self":"助理","members":["甲","乙"]}]}
    people, groups = contacts.parse_request(json.dumps(body, ensure_ascii=False))
    got = ctl("set-contacts", "ws02", body=body)
    check(got == {"id":"ws02","contacts":people,"groups":groups}, "original contacts parser")
    rows = reference_state(BASE)
    roster = role.contacts_text(rows["ws02"], features.parse(PROFILE)).encode()
    check((path / "contacts.json").read_bytes() == roster, "original roster bytes")
    check((path / "target-home").read_text() == "/home/lab_work\n", "custom workspace home")
    for bad in ({"contacts":[]}, {"contacts":[{"name":"A"},{"name":"a"}]},
                {"contacts":[{"name":"DENIED_MARKER(2)"}]}):
        try:
            contacts.parse_request(json.dumps(bad))
        except errors.UsageError as exc:
            ctl("set-contacts", "ws02", body=bad, expected=exc.code)
        else:
            raise RuntimeError("expected invalid original contact list")
    ctl("wxbridge-mode", "ws02", "manual")
    mode = load(path / "mode.json")
    check(mode["mode"] == "manual" and mode["seq"] > 0, "mode request")
    for option in ("off", "on"):
        result = ctl("set-component", "ws02", "wxbridge", option)
        check(result["applied"] and result["on"] == (option == "on") and
              (path / "off").exists() == (option == "off"), "inconsistent bridge switch")
        check(load(path / "mode.json") == mode, "independent mode lost")
    # Hide the group feature without erasing its saved membership. The
    # archived feature guard and the file-backed command must agree.
    limited = PROFILE.replace("COMM=private,group", "COMM=private")
    write(BASE / LIMITS, limited)
    before = (BASE / STATE).read_bytes()
    try:
        contacts.check_features(features.parse(limited), rows["ws02"], people, [])
    except errors.CtlError as exc:
        denial = ctl("set-contacts", "ws02", body={"contacts":people}, expected=exc.code)
        check(denial["step"] == exc.step and denial["message"] == exc.message,
              "disabled group diagnostic")
    else:
        raise RuntimeError("original allowed changing a disabled feature")
    check((BASE / STATE).read_bytes() == before, "changed a disabled feature")
    # Force a genuine sync failure after saving a different administrator
    # selection. The next command must be able to repair the control file.
    leaf = path / "contacts.json"
    leaf.unlink()
    leaf.mkdir()
    changed = dict(body, contacts=[{"name":"新主控"}])
    ctl("set-contacts", "ws02", body=changed, expected=6)
    saved = reference_state(BASE)["ws02"]
    check(saved["contact"] == "新主控" and saved["groups"] == groups, "lost saved choice")
    leaf.rmdir()
    ctl("set-contacts", "ws02", body=changed)
    check(leaf.read_bytes() == role.contacts_text(saved, features.parse(limited)).encode(),
          "hidden roster did not match original")
    write(BASE / LIMITS, PROFILE)
    ctl("set-contacts", "ws02", body=body)
    check(leaf.read_bytes() == roster and load(path / "mode.json") == mode, "roster retry lost mode")
    heartbeat = BASE / "home/lab_comm/.wxbridge/status.json"
    for data in (None, {"state":"running","updatedAt":4102444800,"manual":False,"contacts":2,
                        "groups":1,"message":"DENIED_MARKER"}, b"x"*4097):
        if data is not None:
            write(heartbeat, data)
        original = homefile.wxbridge_status(str(BASE / "home"), "lab_comm", time.time())
        check(ctl("wxbridge-status", "ws02") == dict(original, id="ws02"), "original heartbeat")
    heartbeat.unlink()
    linked = BASE / "unrelated"
    write(linked, {"state":"running","message":"DENIED_MARKER"})
    heartbeat.symlink_to(linked)
    original = homefile.wxbridge_status(str(BASE / "home"), "lab_comm", time.time())
    check(original["state"] == "unknown" and ctl("wxbridge-status", "ws02") == dict(original, id="ws02"),
          "followed a home status link")
    heartbeat.unlink()
    linked.unlink()
    return roster, mode

def workstations():
    write(BASE / REGISTRY, {"mode":"single","slots":{"1":{"label":"原名"}}})
    write(BASE / RUNTIME, {"v":1,"mode":"single","max":3,
                           "stations":[{"slot":1,"label":"原名","expires":None,"expired":False}]})
    patch = {"mode":"multi","labels":{"1":" 一号 ","2":"待配对"}}
    mode, labels = compute.parse_stations_request(patch)
    settings = ctl("compute", "stations", "ws01", body=patch)
    check(settings == {"mode":mode,"id":"ws01","labels":{str(k):v for k,v in labels.items()}},
          "original station label parser")
    published = load(BASE / RUNTIME)
    check(published["stations"] == [{"slot":1,"label":"一号","expires":None,"expired":False}]
          and published["max"] == features.parse_compute_stations(PROFILE), "unpaired slot published")
    return published

def round_trip(roster, mode, published):
    session, restored = Path("/tmp/session"), Path("/tmp/restored")
    imported = station("import", BASE, session)
    exported = station("export", session, restored)
    check((restored / COMM / "contacts.json").read_bytes() == roster, "roster did not round trip")
    check(load(restored / COMM / "mode.json") == mode, "mode did not round trip")
    check(load(restored / RUNTIME) == published and load(restored / REGISTRY) == load(BASE / REGISTRY),
          "station configuration did not round trip")
    check(load(restored / STATE) == load(BASE / STATE), "workspace inventory did not round trip")
    ctl("wxbridge-mode", "ws02", "auto", root=restored, expected=3)
    check(load(restored / COMM / "mode.json") == mode, "indexed export changed")
    return [imported, exported]

def guards():
    alias = Path("/tmp/alias")
    alias.symlink_to(BASE)
    ctl("wxbridge-mode", "ws02", "auto", root=alias, expected=2)
    control = BASE / COMM
    saved = control.with_name("saved")
    control.rename(saved)
    control.symlink_to(saved)
    before = (saved / "mode.json").read_bytes()
    ctl("wxbridge-mode", "ws02", "auto", expected=6)
    check((saved / "mode.json").read_bytes() == before, "followed directory link")
    control.unlink()
    saved.rename(control)
    mode = control / "mode.json"
    other = Path("/tmp/untouched")
    mode.rename(other)
    for kind in ("symlink", "hardlink", "fifo"):
        if kind == "symlink":
            mode.symlink_to(other)
        elif kind == "hardlink":
            os.link(other, mode)
        else:
            os.mkfifo(mode)
        old = mode.lstat()
        ctl("wxbridge-mode", "ws02", "auto", expected=6)
        check(mode.lstat().st_ino == old.st_ino and other.read_bytes() == before, ("changed",kind))
        mode.unlink()
    other.rename(mode)
    os.link(BASE / STATE, Path("/tmp/state-alias"))
    ctl("wxbridge-mode", "ws02", "auto", expected=6)
    check(not list((BASE / STATE).parent.glob(".offline*")), "stale lock")
    return ["root-symlink","parent-symlink","leaf-symlink","leaf-hardlink","fifo","state-hardlink"]

def rendered(cpus, memory):
    result = {}
    for template in ("wsNN.service", "wsNN.slice", "wsNN-files.service"):
        text = render.render_text((LAB / template).read_text(), "ws01", 6768, cpus, memory, user="lab_work")
        result[template.replace("wsNN", "ws01")] = text.encode()
    return result

def late_conflict(root, units, before, request):
    # Keep the original inodes open. Restored files must have different
    # inodes and the same exact bytes, proving both writes actually happened.
    owners = {name:(units / name).open("rb") for name in before}
    args = [CTL, "--offline-root", str(root), "set-resources", "ws01"]
    read_end, write_end = os.pipe()
    with os.fdopen(read_end, "rb") as reader, os.fdopen(write_end, "wb", buffering=0) as writer:
        with subprocess.Popen(args, stdin=reader, stdout=subprocess.PIPE, stderr=subprocess.PIPE) as proc:
            try:
                writer.write(request)
                pending = array.array("i", [0])
                deadline = time.monotonic() + 10
                while True:
                    fcntl.ioctl(reader, termios.FIONREAD, pending, True)
                    if pending[0] == 0:
                        break
                    check(proc.poll() is None and time.monotonic() < deadline, "ctl did not consume request")
                    time.sleep(.01)
                # stdin has been read after the state snapshot. Holding the
                # write end open prevents the command from committing yet.
                changed = (root / STATE).read_bytes() + b"\n"
                write(root / STATE, changed)
                writer.close()
                out, err = proc.communicate(timeout=15)
                failure = checked_reply(proc.returncode, out, err, 6, "late conflict")
                check(failure["step"] == "状态文件校验", "wrong rollback stage")
            finally:
                if proc.poll() is None:
                    proc.kill()
                    proc.wait(timeout=5)
    check((root / STATE).read_bytes() == changed, "lost concurrent state write")
    for name, handle in owners.items():
        old = os.fstat(handle.fileno())
        handle.close()
        entry = (units / name).stat()
        check(entry.st_ino != old.st_ino and (units / name).read_bytes() == before[name]
              and stat.S_IMODE(entry.st_mode) == stat.S_IMODE(old.st_mode), ("rollback", name))

def resize():
    root = Path("/tmp/resize")
    inventory(root, stopped=True)
    write(root / "proc/cpuinfo", "".join("processor : %d\n" % i for i in range(4)))
    write(root / "proc/meminfo", "MemTotal: 8388608 kB\n")
    write(root / LIMITS, "HOST_RESERVE_MB=2048\n")
    units = root / "etc/systemd/system"
    before = rendered(2, 3072)
    for name, data in before.items():
        write(units / name, data)
        (units / name).chmod(0o640)
    patch = {"cpus":4,"memoryMB":6144}
    raw = json.dumps(patch)
    cpus, memory = resources.parse_set_request(raw)
    late_conflict(root, units, before, raw.encode())
    ctl("set-resources", "ws01", root=root, body={"cpus":4,"memoryMB":6145}, expected=3)
    got = ctl("set-resources", "ws01", root=root, body=patch)
    check(got == dict(patch, id="ws01"), "resource reply")
    expected = rendered(cpus, memory)
    check({p.name:p.read_bytes() for p in units.iterdir()} == expected, "original render_text comparison")
    row = reference_state(root)["ws01"]
    check((row["cpus"], row["memoryMB"], row["state"]) == (cpus, memory, "stopped"), "resource commit")
    return sorted(expected)

roster, mode = communication()
published = workstations()
counts = round_trip(roster, mode, published)
rejections = guards()
restored = resize()
print("WORKSPACE_QEMU_SMOKE " + json.dumps(dict(uid=os.getuid(), no_nic=True, checks=COUNTS,
      original=workspace_ctl.VERSION, reference_match=True, route=["ws02","ws01"],
      import_export_files=counts, rejected=rejections, rollback_units=restored,
      sync_retry=True, linked_heartbeat_filtered=True, resize_committed=True), separators=(",",":")), flush=True)
'''.encode()


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--runtime", help="directory with local QEMU, firmware, kernel and base.cpio.gz")
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    runtime = find_runtime(args.runtime)
    if runtime is None:
        print(json.dumps({"skipped": True, "reason": "QEMU Linux runtime not found"}))
        return 1 if args.runtime else 0
    result = run_guest(runtime, args.go, PROGRAMS, GUEST, MARK, files=reference_files(), timeout=240)
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return 0 if (result["uid"] == 1000 and result["no_nic"] and result["reference_match"]
                 and len(result["rollback_units"]) == 3 and len(result["rejected"]) == 6
                 and result["sync_retry"] and result["linked_heartbeat_filtered"]
                 and result["resize_committed"] and result["checks"] == {"workspace-ctl":26, "station":2}) else 1


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, RuntimeError, subprocess.SubprocessError, ValueError) as exc:
        raise SystemExit(f"workspace QEMU smoke failed: {exc}") from None
