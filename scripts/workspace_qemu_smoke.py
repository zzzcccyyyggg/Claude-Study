"""Check the offline workspace controller and station import in a disposable no-NIC guest.

Only synthesized records and templates are used. The archived Python package
provides reference parsers and renderers inside the guest, never a host CLI.
"""

from __future__ import annotations

import argparse
import hashlib
import io
import json
from pathlib import Path
import subprocess
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from qemu_lab import ROOT, build_environment, find_runtime, run_guest


MARK = "WORKSPACE_QEMU_SMOKE "
PROGRAMS = ("workspace-ctl", "station", "wxbridge")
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
from types import SimpleNamespace

LAB = Path("/lab")
CTL, STATION = str(LAB / "workspace-ctl"), str(LAB / "station")
WX, WATCH_HOME = str(LAB / "wxbridge"), Path("/tmp/watch-store")
RECORD_TEST = [str(LAB / "workspace.test"), "-test.v", "-test.timeout=90s", "-test.run=^Test(PanelStationEdit|PanelWorkAllocations|LifecycleFileService|OfflineRoot(Contacts|PortGroup|DesktopStatus|HostStatus|RetiredSummary|FileUnit|FilesList|RecordStatus|Component|TaskPolicy|ComputeLimits|TaskResourceLimits)|InstalledProfile|InspectAgentTree)"]
WX_CLI_TEST = [str(LAB / "watch-cli.test"), "-test.v", "-test.timeout=90s", "-test.run=^TestWatchLoop"]
WX_TEST = [str(LAB / "wxbridge.test"), "-test.v", "-test.timeout=60s", "-test.run=^Test(Store|ModeTree|ControlWatch)"]

def check(condition, reason):
    if not condition:
        raise RuntimeError(reason)

if len(sys.argv) == 1:
    # qemu_lab runs init as root. The complete exercise, including creation
    # of fixtures, reference calculations and the Go binaries, runs as 1000.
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
                   (executable == STATION and argv[1] in ("-offline-host-import", "-offline-host-export")) or
                   (executable == WX and argv[1:3] == ["--home", str(WATCH_HOME)]
                    and argv[3:] in (["watch", "--once"], ["pause", "status"], ["pause", "off"], ["status"])) or
                   (executable == WX_TEST[0] and argv == WX_TEST) or
                   (executable == WX_CLI_TEST[0] and argv == WX_CLI_TEST) or
                   (executable == RECORD_TEST[0] and argv == RECORD_TEST))
        check(allowed, "unexpected guest program")
    if event in ("os.system", "os.exec", "os.spawn", "socket.connect", "socket.bind"):
        raise RuntimeError("unexpected host operation")

sys.addaudithook(restrict)
sys.path.insert(0, "/lab/reference.zip")
import workspace_ctl
from workspace_ctl import compat, compute, config, contacts, errors, features, homefile, lifecycle, render, resources, role, state

BASE = Path("/tmp/copy")
STATE = "var/lib/workspace-ctl/state.json"
LIMITS = "etc/workspace-mgr/limits.conf"
COMM = "etc/workspace-mgr/wxbridge/ws02"
REGISTRY = "var/lib/workspace-compute/ws01/stations.json"
RUNTIME = "run/workspace-compute/ws01/stations.json"
PROFILE = "COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=3\n"
COUNTS = {"workspace-ctl": 0, "station": 0}
REFRESH_SCOPE = "offline-contact-files-only"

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

def station(action, src, dst, reject=False):
    p = subprocess.run([STATION, "-offline-host-" + action, str(src), str(dst)],
                       stdin=subprocess.DEVNULL, capture_output=True, timeout=25)
    COUNTS["station"] += 1
    if reject:
        check(p.returncode > 0 and not dst.exists(), "accepted a stale bridge roster")
        return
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

def compare_refresh(root, changed, blocked=()):
    # Feed the archived contact pass a memory-only file API. It has no
    # runner or access to the guest filesystem through the context.
    rows = load(root / STATE)["workspaces"]
    dirs, paths, values, written, inodes = set(), {}, {}, [], {}
    for key in rows:
        directory = (root / COMM).with_name(key)
        if not directory.is_dir():
            continue
        dirs.add(role.control_dir(key))
        name = role.contacts_file(key)
        paths[name] = key
        leaf = directory / "contacts.json"
        if key not in blocked:
            values[name] = leaf.read_bytes().decode() if leaf.exists() else None
            if leaf.exists():
                inodes[key] = leaf.stat().st_ino
    limits = (root / LIMITS).read_text()
    def read_text(name):
        if name == config.LIMITS_FILE:
            return limits
        if paths[name] in blocked:
            raise OSError("synthetic blocked roster")
        return values[name]
    def write_plain(name, data, mode):
        check(mode == 0o644 and name in values, "unexpected original control write")
        written.append(paths[name])
        values[name] = data
    files = SimpleNamespace(is_dir_nofollow=dirs.__contains__, read_text=read_text, write_plain=write_plain)
    context = SimpleNamespace(store=SimpleNamespace(records=lambda: rows), files=files)
    count = compat._refresh_comm_control(context)
    check(written == list(changed) and count == len(changed), ("original refresh", written))
    expected = {"scope":REFRESH_SCOPE}
    if count:
        expected["commControl"] = count
    if blocked:
        expected["failed"] = list(blocked)
    check(ctl("fw-compat", root=root) == expected, ("refresh result", expected))
    for name, text in values.items():
        key = paths[name]
        leaf = (root / COMM).with_name(key) / "contacts.json"
        check((not leaf.exists()) if text is None else leaf.read_bytes() == text.encode(),
              ("original refresh bytes", key))
        if key in inodes and key not in written:
            check(leaf.stat().st_ino == inodes[key], ("rewrote unchanged roster", key))
    return count

def multiple_rosters():
    root = Path("/tmp/other-zones")
    inventory(root)
    records = load(root / STATE)
    rows = records["workspaces"]
    for n, status in enumerate(("destroying","destroyed","running","stopped"), 3):
        rows["ws%02d" % n] = dict(rows["ws02"], user="lab_comm%d" % n, port=6767+n,
                                 state=status, contact="旧名单%d" % n, link={"enabled":False,"paired":False})
    write(root / STATE, records)
    controls = (root / COMM).parent
    for key in ("ws01", "ws04", "ws06"):
        write(controls / key / "contacts.json", "keep unless eligible")
    omitted = controls / "ws05"
    blocker = controls / "ws02" / "contacts.json"
    blocker.mkdir(parents=True)
    keep = {root / STATE:(root / STATE).read_bytes(), controls / "ws03/off":b"",
            controls / "ws06/target-home":b"/home/lab_work\n", controls / "ws06/extra":b"other"}
    for path, data in keep.items():
        if path != root / STATE:
            write(path, data)
    counts = [compare_refresh(root, ["ws03","ws06"], ["ws02"])]
    blocker.rmdir()
    counts.append(compare_refresh(root, ["ws02"]))
    for profile, changed in (("COMM=group\n", ["ws02","ws03","ws06"]),
                             ("COMM=group\nCOMM=private\n", ["ws02","ws03","ws06"]),
                             (PROFILE, ["ws02","ws03","ws06"]), (PROFILE, [])):
        write(root / LIMITS, profile)
        counts.append(compare_refresh(root, changed))
    check(not omitted.exists() and all(p.read_bytes() == data for p,data in keep.items()),
          "refresh touched another control file or created a directory")
    check(sorted(p.name for p in (controls / "ws03").iterdir()) == ["contacts.json","off"],
          "rebuilt unrelated controls")
    return counts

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
    # Changing only limits.conf leaves the old control file inconsistent.
    # An actual import must reject that copy until the file pass runs.
    station("import", BASE, Path("/tmp/rejected"), reject=True)
    compare_refresh(BASE, ["ws02"])
    compare_refresh(BASE, [])
    check((BASE / STATE).read_bytes() == before, "refresh rewrote saved membership")
    session, restored = Path("/tmp/limited-session"), Path("/tmp/limited-host")
    counts = [station("import", BASE, session), station("export", session, restored)]
    check((restored / COMM / "contacts.json").read_bytes() ==
          role.contacts_text(rows["ws02"], features.parse(limited)).encode(), "filtered roster round trip")
    check(load(restored / STATE) == load(BASE / STATE) and load(restored / COMM / "mode.json") == mode,
          "filtered import lost saved membership or mode")
    # Force a genuine sync failure after saving a different administrator
    # selection. The next command must be able to repair the control file.
    leaf = path / "contacts.json"
    leaf.unlink()
    leaf.mkdir()
    changed = dict(body, contacts=[{"name":"新主控"}])
    ctl("set-contacts", "ws02", body=changed, expected=6)
    saved = reference_state(BASE)["ws02"]
    check(saved["contact"] == "新主控" and saved["groups"] == groups, "lost saved choice")
    saved_bytes = (BASE / STATE).read_bytes()
    compare_refresh(BASE, [], ["ws02"])
    leaf.rmdir()
    compare_refresh(BASE, ["ws02"])
    check(leaf.read_bytes() == role.contacts_text(saved, features.parse(limited)).encode(),
          "hidden roster did not match original")
    write(BASE / LIMITS, PROFILE)
    compare_refresh(BASE, ["ws02"])
    check((BASE / STATE).read_bytes() == saved_bytes and load(leaf)["groups"] == groups,
          "retry changed administrator selection or lost hidden groups")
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
    return roster, mode, counts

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
    ctl("fw-compat", root=restored, expected=3)
    check(load(restored / COMM / "mode.json") == mode, "indexed export changed")
    return [imported, exported]

def compute_history():
    def query(root):
        files = {p: p.read_bytes() for p in root.rglob("*") if not p.is_symlink() and p.is_file()}
        view = ctl("compute", "status", "ws01", root=root)
        check(files == {p: p.read_bytes() for p in root.rglob("*") if not p.is_symlink() and p.is_file()},
              "compute status rewrote the exported directory")
        slots = view["stations"]
        check(view["id"] == "ws01" and view["mode"] == "multi" and view["paired"] and not view["online"]
              and [row["slot"] for row in slots] == [1, 2, 3]
              and [row["label"] for row in slots] == ["一号", "待配对", ""]
              and [row["paired"] for row in slots] == [True, False, False]
              and not any(row["online"] for row in slots), "offline inventory mismatch")
        return view

    plain = query(BASE)
    restored = query(Path("/tmp/restored"))
    check(plain["stations"] == restored["stations"], "indexed station status changed")
    # All writes are to fixtures in the disposable RAM filesystem, after
    # import/export. Exercise both kinds of link on the original test tree.
    seen = (BASE / REGISTRY).with_name("seen.json")
    other = Path("/tmp/seen-source.json")
    check(not seen.exists() and not other.exists(), "unexpected fixture")
    write(other, {"lastOnline":"2001-02-03T04:05:06Z"})
    seen.symlink_to(other)
    ctl("compute", "status", "ws01", root=BASE, expected=6)
    seen.unlink()
    os.link(other, seen)
    ctl("compute", "status", "ws01", root=BASE, expected=6)
    seen.unlink()
    write(seen, other.read_bytes())
    recovered = query(BASE)
    check(recovered["lastOnline"] == recovered["stations"][0]["lastOnline"] == load(other)["lastOnline"]
          and "lastOnline" not in recovered["stations"][1], "station history ownership")
    seen.unlink()
    return {"indexed":True, "links_rejected":2, "recovered":True}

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
    check(ctl("fw-compat") == {"scope":REFRESH_SCOPE, "failed":["ws02"]}, "linked control directory")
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
    roster = control / "contacts.json"
    roster.rename(other)
    before = other.read_bytes()
    for make_link in (lambda: roster.symlink_to(other), lambda: os.link(other, roster), lambda: os.mkfifo(roster)):
        make_link()
        old = roster.lstat()
        check(ctl("fw-compat") == {"scope":REFRESH_SCOPE, "failed":["ws02"]}, "unsafe roster")
        check(roster.lstat().st_ino == old.st_ino and other.read_bytes() == before, "changed unsafe roster")
        roster.unlink()
    other.rename(roster)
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

def record_status():
    # Keep every path inside a private guest fixture, never the guest's own
    # cgroup filesystem. The original parser receives in-memory bytes only.
    def query(root, ws_id, memory=None):
        rec = state._public(state._normalize(ws_id, load(root / STATE)["workspaces"][ws_id]))
        info = state.derive(ws_id)
        expected = dict(scope="offline-record-only", id=ws_id, state=rec["state"], port=rec["port"],
                        cpus=resources.cpus_of(rec), memoryMB=resources.memory_of(rec), memoryNow=memory,
                        failedStep=rec["failedStep"], setupVersion=rec["setupVersion"], setupMissing=rec["setupMissing"],
                        rdpPort=info["rdpPort"], novncPort=info["novncPort"],
                        components=lifecycle.components_view(rec), link=rec.get("link"), xfer=rec.get("xfer"))
        # resize() writes all three templates, including the stopped unit.
        # Other fixtures have no copied service directory and must omit files.
        if root == Path("/tmp/resize"):
            # Use only the synthetic cpuinfo and meminfo written above.
            expected["identity"] = {"facts": dict(hostname=None, kernel=None, os=None, cpuModel=None,
                                                   hostCpus=4, hostMemoryMB=8192, hostTimezone=None)}
            check(ws_id == "ws01" and (root / "etc/systemd/system/ws01-files.service").is_file(),
                  "missing resized file-channel unit")
            directory = root / "etc/systemd/system"
            expected["units"] = [dict(name=name, present=(directory / name).is_file()
                                      and not (directory / name).is_symlink()) for name in info["units"]]
            check([u["present"] for u in expected["units"]] == [False, True, False],
                  "resized main service should be the only core unit")
            expected["files"] = dict(unit=dict(name="ws01-files.service", present=True), port=2222, syncDir="data")
            # A legacy row has no successful desktop setup, even though
            # resizing leaves a trusted directory with other unit files.
            check(not lifecycle._has_desktop(rec), "unexpected setup in resize fixture")
            expected["desktop"] = dict(installed=False, on=False, rdpOn=False, units=[], novnc=dict(deployed=False))
        got = ctl("status", ws_id, root=root)
        check(got == expected, ("record status differs", ws_id, got, expected))
        return got

    def snapshot(root):
        return {p.relative_to(root): (p.stat().st_mtime_ns, p.read_bytes() if p.is_file() else None)
                for p in (root, *root.rglob("*"))}

    indexed = Path("/tmp/restored")
    before = snapshot(indexed)
    index = (indexed / "study/host.json").read_bytes()
    query(indexed, "ws01")
    query(indexed, "ws02")
    again = station("import", indexed, Path("/tmp/status-imported"))
    check(index and again == counts[1] and snapshot(indexed) == before
          and (indexed / "study/host.json").read_bytes() == index, "record query changed indexed backup")
    saved = query(Path("/tmp/resize"), "ws01")
    check((saved["state"], saved["cpus"], saved["memoryMB"]) == ("stopped", 4, 6144), "saved resize missing")

    root = Path("/tmp/status-sample")
    inventory(root)
    path = "/sys/fs/cgroup/ws01.slice/"
    folder = root / path.lstrip("/")
    high = folder / "memory.high"
    full = b"full avg10=0.00 avg60=2.35 avg300=8.01 "
    prefix = b"x" * (511 - len(full)) + b"\n" + full
    data = {"memory.current":b"10485761".ljust(64) + b"ignored",
            "memory.high":b"max".ljust(64) + b"ignored",
            "memory.pressure":prefix + b"total=42\n"}
    for name, value in data.items():
        write(folder / name, value)

    def expected():
        reads = []
        def read(name, limit):
            check(name.startswith(path), "unexpected original memory path")
            leaf = name[len(path):]
            reads.append((leaf, limit))
            return data[leaf][:limit].decode()
        got = resources.memory_now(SimpleNamespace(read_text=read), "ws01")
        check(reads == [("memory.current",64), ("memory.high",64), ("memory.pressure",512)],
              "unexpected sample limits")
        return got

    sample = expected()
    check(sample == dict(usedMB=10, highMB=None, fullAvg60=2.35, fullAvg300=8.01), "wrong prefix fixture")
    query(root, "ws01", sample)
    query(root, "ws02")
    data["memory.pressure"] = b"x" + prefix
    write(folder / "memory.pressure", data["memory.pressure"])
    check(expected() is None, "reference overread")
    query(root, "ws01")
    data["memory.pressure"] = prefix
    write(folder / "memory.pressure", prefix)
    outside = Path("/tmp/status-other-limit")
    high.rename(outside)
    refused = []
    for kind in ("symlink", "hardlink", "fifo"):
        if kind == "symlink":
            high.symlink_to(outside)
        elif kind == "hardlink":
            os.link(outside, high)
        else:
            os.mkfifo(high)
        inode = high.lstat().st_ino
        query(root, "ws01")
        check(high.lstat().st_ino == inode and outside.read_bytes() == data["memory.high"], ("altered", kind))
        refused.append(kind)
        high.unlink()
    outside.rename(high)
    moved = Path("/tmp/status-other-slice")
    folder.rename(moved)
    folder.symlink_to(moved)
    query(root, "ws01")
    check(folder.is_symlink() and (moved / "memory.high").read_bytes() == data["memory.high"], "altered linked slice")
    refused.append("linked-slice")
    folder.unlink()
    moved.rename(folder)
    data["memory.high"] = b"5242880\n"
    write(high, data["memory.high"])
    check(query(root, "ws01", expected())["memoryNow"]["highMB"] == 5, "memory read did not recover")
    return dict(index_unchanged=True, reimported=again, prefix_limits=[64,64,512],
                refused=refused, recovered=True, resized=True)

def component_and_policy():
    # A task policy can predate the first pairing. No services or slots are
    # created by saving component choices, reading the state, or importing it.
    source = Path("/tmp/task-copy")
    inventory(source, stopped=True)
    data = load(source / STATE)
    flags = dict(desktop=False, rdp=False, files=False, wxbridge=False)
    data["workspaces"]["ws01"].update(components=flags, setupVersion=1)
    write(source / STATE, data)
    write(source / COMM / "contacts.json", dict(contacts=[dict(name="示例", agent="claude")]))
    write(source / COMM / "target-home", b"/home/lab_work\n")

    def snapshot(root):
        return {p.relative_to(root): p.read_bytes() for p in root.rglob("*") if p.is_file()}

    def check_policy(root, tiers):
        view = ctl("compute", "status", "ws01", root=root)
        check(view["server"] == ["task"] and view["set"] == tiers and not view["paired"]
              and not view["online"] and not any(slot["paired"] or slot["waiting"] or slot["online"]
                                                for slot in view["stations"]), "unexpected station grant")

    ctl("set-component", "ws01", "rdp", "on", root=source, expected=3)
    for component in ("desktop", "rdp", "files"):
        result = ctl("set-component", "ws01", component, "on", root=source)
        check(result == dict(id="ws01", component=component, on=True, applied=False), ("component", result))
        flags[component] = True
    record = ctl("status", "ws01", root=source)
    check(record["state"] == "stopped" and record["components"] == lifecycle.components_view(
        data["workspaces"]["ws01"]), ("component status", record))
    for tiers in (["task"], [], ["task"]):
        saved = ctl("compute", "set", "ws01", root=source, body=dict(tiers=tiers))
        check(saved == dict(id="ws01", tiers=tiers, server=["task"]), ("policy", saved))
        check_policy(source, tiers)
    check(not (source / REGISTRY).exists() and not (source / RUNTIME).exists(), "created a registry")
    before = snapshot(source)
    store, exported = Path("/tmp/task-session"), Path("/tmp/task-restored")
    files = [station("import", source, store), station("export", store, exported)]
    check(snapshot(source) == before, "import wrote to source")
    index = snapshot(exported)
    check_policy(exported, ["task"])
    check(ctl("status", "ws01", root=exported)["components"] == record["components"], "lost choices")
    ctl("compute", "set", "ws01", root=exported, body=dict(tiers=[]), expected=3)
    ctl("set-component", "ws01", "desktop", "on", root=exported, expected=3)
    files.append(station("import", exported, Path("/tmp/task-again")))
    check(files[1] == files[2] and snapshot(exported) == index, "edited indexed backup")
    return dict(files=files, components=record["components"], paired=False, indexed=True)

def task_limits():
    # Continue the same unpaired, task-enabled plain copy. Neither an
    # administrative shutdown nor starting it again may invent a pairing.
    source = Path("/tmp/task-copy")
    policy = "var/lib/workspace-compute/ws01/policy.json"
    expected = "offline-contact-and-compute-files-only"
    counts = []
    paths = {}
    for name, maximum in (("off", 1), ("task", 3)):
        write(source / LIMITS, f"COMM=private,group\nCOMPUTE={name}\nCOMPUTE_STATIONS={maximum}\n")
        for count in (1, 0):
            old = (source / policy).stat()
            outcome = ctl("fw-compat", root=source)
            check(outcome["scope"] == expected and outcome.get("computeLimits", 0) == count
                  and not outcome.get("failed"), ("compute refresh", outcome))
            counts.append(count)
            if not count:
                new = (source / policy).stat()
                check((old.st_ino, old.st_mtime_ns) == (new.st_ino, new.st_mtime_ns), "unchanged policy rewritten")
        server = ["task"] if name == "task" else []
        wanted = dict(server=server, set=[])
        check(load(source / policy) == wanted, "old grant restored")
        check(not (source / REGISTRY).exists() and not (source / RUNTIME).exists(), "created a registration")
        store, exported = Path("/tmp/limits-" + name), Path("/tmp/limits-reopened-" + name)
        files = [station("import", source, store), station("export", store, exported)]
        check(load(exported / policy) == wanted and not (source / REGISTRY).exists(), "import changed source")
        view = ctl("compute", "status", "ws01", root=exported)
        check(view["maxStations"] == maximum and view["server"] == server and not view["set"]
              and not view["paired"] and not view["online"], ("restored grant", view))
        ctl("fw-compat", root=exported, expected=3)
        files.append(station("import", exported, Path("/tmp/limits-again-" + name)))
        check(files[1] == files[2], "failed to reopen indexed backup")
        paths[name] = files
    return dict(counts=counts, files=paths, restored_grant=False)

def watch_handoff():
    # Two independently built commands exchange the actual control files.
    # Keep the indexed desktop store apart from the unindexed manager copy.
    root = Path("/tmp/watch-copy")
    control, home = root / COMM, WATCH_HOME
    request, receipt, pause = control / "mode.json", home / "modeseq.json", home / "pause"
    inventory(root)
    ctl("set-contacts", "ws02", root=root, body={"contacts":[{"name":"示例"}],
        "groups":[{"name":"项目组","self":"助手","members":["甲","乙"]}]})
    roster = (control / "contacts.json").read_bytes()
    counts = {"watch": 0, "pause": 0, "status": 0}

    def send(mode, last):
        command = ctl("wxbridge-mode", "ws02", mode, root=root)
        doc = load(request)
        check(command == {"id":"ws02","mode":mode} and doc["mode"] == mode
              and type(doc["seq"]) is int and doc["seq"] > last, "new control request")
        return doc["seq"]

    def call(action, option, phrase):
        before = request.read_bytes()
        args = [WX, "--home", str(home), action]
        if option:
            args.append(option)
        p = subprocess.run(args, stdin=subprocess.DEVNULL,
                           env=dict(os.environ, WXBRIDGE_CONTROL_DIR=str(control)),
                           capture_output=True, timeout=15)
        check(p.returncode == 0 and not p.stderr and phrase in p.stdout.decode(),
              ("watch command", action, option, p.returncode, p.stderr[-160:]))
        check(before == request.read_bytes() and (control / "contacts.json").read_bytes() == roster,
              "watch changed control files")
        if action == "status":
            check("示例" not in p.stdout.decode() and "运行中" not in p.stdout.decode(), "stale private state")
        counts[action] += 1

    def tick(seq, manual, disabled=False):
        call("watch", "--once", "管理员关闭" if disabled else "已启动一轮")
        check(load(receipt) == {"seq":seq} and pause.exists() == manual, "wrong mode receipt")
        check(not (home / "status.json").exists(), "watch fabricated a client heartbeat")
        if not disabled:
            call("pause", "status", "已暂停" if manual else "运行中")

    first = send("manual", -1)
    call("pause", "status", "运行中")
    check(not receipt.exists() and not pause.exists(), "read acknowledged the request")
    tick(first, True)
    call("pause", "off", "运行中")
    tick(first, False)
    second = send("manual", first)
    tick(second, True)
    ctl("set-component", "ws02", "wxbridge", "off", root=root)
    third = send("auto", second)
    tick(second, True, disabled=True)
    ctl("set-component", "ws02", "wxbridge", "on", root=root)
    tick(third, False)
    # Change the public profile while keeping the old private contact in
    # the manager. An empty group roster is not permission to use that name.
    people = [{"name":"示例"}]
    ctl("set-contacts", "ws02", body={"contacts":people}, root=root)
    write(root / LIMITS, PROFILE.replace("private,group", "group"))
    ctl("fw-compat", root=root)
    roster = (control / "contacts.json").read_bytes()
    check(json.loads(roster).get("private") is False and not json.loads(roster).get("groups"), "empty group mode")
    fourth = send("manual", third)
    call("watch", "--once", "离线名单待更新")
    call("status", None, "离线名单待更新")
    check(load(home / "watch.json")["phase"] == "no-peers" and load(receipt) == {"seq":third}
          and not pause.exists() and not (home / "status.json").exists(), "idle watch acknowledged or went online")
    ctl("set-contacts", "ws02", root=root, body={"contacts":people,
        "groups":[{"name":"项目组","self":"助手","members":["甲"]}]})
    roster = (control / "contacts.json").read_bytes()
    check(json.loads(roster).get("private") is False and len(json.loads(roster)["groups"]) == 1,
          "private channel unexpectedly re-enabled")
    tick(fourth, True)
    for p in (request, receipt, control / "contacts.json"):
        info = p.lstat()
        check(info.st_uid == os.getuid() and stat.S_ISREG(info.st_mode)
              and stat.S_IMODE(info.st_mode) == 0o600 and info.st_nlink == 1, "unsafe handoff files")
    check(counts == {"watch":7, "pause":7, "status":1}, "lost watch command")
    return dict(counts, applied=4, duplicate_ignored=True, disabled_deferred=True, empty_deferred=True)

def run_bridge_tests():
    # Symlinks may not be available to the Windows account running the
    # outer build. They are mandatory in the disposable Linux filesystem.
    home = Path("/tmp/watch-go")
    home.mkdir()
    p = subprocess.run(WX_TEST, cwd=home, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                       stderr=subprocess.STDOUT, timeout=70,
                       env=dict(os.environ, HOME=str(home), TMPDIR=str(home), GOMAXPROCS="1"))
    text = p.stdout.decode("utf-8", "replace")
    passed = [line.split()[2] for line in text.splitlines() if line.startswith("--- PASS: ")]
    required = {"TestControlWatchTimeline", "TestControlWatchOwnership", "TestControlWatchReopenStore",
                "TestControlWatchRosterReversion", "TestControlWatchPartialRoster",
                "TestControlWatchTextBoundary", "TestControlWatchModeWriteRetry", "TestControlWatchRosterReadFailure",
                "TestModeTreeLinuxLinksAndPipes", "TestModeTreeLinuxReplacedRoots",
                "TestStoreModeWriteRetry", "TestStoreModeExplicitControl", "TestStoreModePrivateRosterBoundary",
                "TestStoreNamesAndLinks", "TestStoreSymlinks", "TestStoreRestart"}
    check(p.returncode == 0 and text.rstrip().endswith("PASS") and "--- SKIP:" not in text
          and required.issubset(passed) and len(set(passed)) == len(passed),
          ("watch Go tests", p.returncode, text[-1400:]))
    cli = subprocess.run(WX_CLI_TEST,
                         cwd=home, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
                         timeout=100, env=dict(os.environ, HOME=str(home), TMPDIR=str(home), GOMAXPROCS="1"))
    text = cli.stdout.decode("utf-8", "replace")
    cases = [line.split()[2] for line in text.splitlines() if line.startswith("--- PASS: ")]
    check(cli.returncode == 0 and text.rstrip().endswith("PASS") and "--- SKIP:" not in text
          and {"TestWatchLoopExplicit", "TestWatchLoopReload", "TestWatchLoopInvalid",
               "TestWatchLoopProcessReopen", "TestWatchLoopStoreContention",
               "TestWatchLoopMovedHome", "TestWatchLoopPartialRosterRecovery"}.issubset(cases) and len(set(cases)) == len(cases),
          ("watch cli tests", cli.returncode, text[-1400:]))
    return passed + cases


def run_record_tests():
    home = Path("/tmp/status-go")
    work = home / "workspace"
    work.mkdir(parents=True)
    # TestOfflineRootRecordStatusAfterResize reads these archived templates
    # relative to the package working directory, just like go test.
    templates = home / "recovered/original-deployment/usr/local/lib/workspace-mgr/templates"
    for name in ("wsNN.service", "wsNN.slice", "wsNN-files.service"):
        write(templates / name, (LAB / name).read_bytes())
    env = dict(os.environ, HOME=str(home), TMPDIR=str(home), GOMAXPROCS="1")
    p = subprocess.run(RECORD_TEST, cwd=work, env=env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
                       stderr=subprocess.STDOUT, timeout=100)
    text = p.stdout.decode("utf-8", "replace")
    passed = [line.split()[2] for line in text.splitlines() if line.strip().startswith("--- PASS: ")]
    skipped = [line for line in text.splitlines() if line.strip().startswith("--- SKIP: ")]
    names = ["TestOfflineRootRecordStatus" + key for key in
             ("NoLiveFields","SampleIsolation","RetainsSavedFailure","AfterResize","BlocksLinkedSamples")]
    links = [names[-1] + "/" + kind for kind in ("hard-link","linked-tree")]
    names.extend("TestOfflineRootRecordStatusCoreUnits" + case for case in ("", "Unavailable", "Symlinks"))
    names.extend("TestOfflineRootRecordStatusFacts" + case for case in ("", "Parsing", "ReadLimit", "Links"))
    links.extend(names[-1] + "/" + kind for kind in ("hard-link", "symbolic-links"))
    names.extend(["TestPanelWorkAllocations", "TestPanelStationEditAtomic", "TestPanelStationEditReplacement"])
    names.extend("TestOfflineRootPortGroup" + case for case in
                 ("Selection", "Index", "Preflight", "Input", "ChangesDuringWrite", "Links"))
    links.extend("TestOfflineRootPortGroupLinks/" + case for case in ("hard-link", "symlinks"))
    names.extend("TestOfflineRootDesktopStatus" + case for case in
                 ("Choices", "NoVNC", "IndependentSamples", "NegativeSamples", "BeforeSetup", "NegativeSymlinks"))
    names.extend("TestLifecycleFileService" + case for case in
                 ("Unavailable", "StrictReceipts", "RetryAndStageOrder", "Resolution", "IndependentLink", "OldProjection"))
    names.append("TestOfflineRootRecordStatusConfiguredAgents")
    names.extend("TestOfflineRootFileUnit" + case for case in
                 ("StaticObservation", "ComponentChoice", "Unavailable", "Symlinks",
                  "RetiredTarget", "DoesNotAuthorizeDelivery"))
    names.extend("TestOfflineRootRecordStatusAgent" + case for case in
                 ("Scope", "FileChanges", "Cache", "LinkedFiles", "InvalidDirectories",
                  "LinkResolution", "UnixLinks"))
    names.extend("TestInspectAgentTree" + case for case in
                 ("ClassifiesConfiguredCommands", "RejectsSymlinkHomeAndOwnerMismatch",
                  "MarksRetiredPackageBroken", "UsesVersionFileOnlyWhenNativeFileMatches",
                  "OwnerIsolationAndBrokenVersion"))
    for family, cases in [
            ("Component", ["Selection", "Preconditions", "WriteGuards"]),
            ("TaskPolicy", ["Standalone", "Paired", "RefusesUnsupported", "RefusesConflicts",
                            "DetectsReplacement", "Links"]),
            ("ComputeLimits", ["DisableReenable", "MixedFailuresAndRetry", "StrictProfiles", "Rollback", "Guards"])]:
        names.extend("TestOfflineRoot" + family + case for case in cases)
        links.extend(names[-1] + "/" + kind for kind in ("hard-link", "symlink"))
    names.extend("TestOfflineRootComputeLimitsRepublish" + case for case in ("", "Guards", "SingleField", "Conflict"))
    names.append("TestOfflineRootTaskResourceLimits")
    names.extend("TestInstalledProfile" + case for case in
                 ("CanonicalForms", "InvalidValues", "Admission", "PortGroup", "ZeroValues", "Reload", "PortHistory"))
    names.extend("TestOfflineRootFilesList" + case for case in
                 ("StaticOnly", "Membership", "RejectsAndRecovers", "RejectsLinks"))
    links.extend(names[-1] + "/" + kind for kind in ("hard-link", "linked-state"))
    names.extend("TestOfflineRootHostStatus" + case for case in
                 ("RecordProjection", "MissingZeroInvalid", "EmptyAndMixedGroups", "RefusesUnsafeInput"))
    links.extend(names[-1] + "/" + kind for kind in ("hard-link", "linked-proc"))
    names.extend("TestOfflineRootContacts" + key for key in ("NullableFields", "Diagnostics", "HiddenLists", "Compatibility"))
    names.extend("TestOfflineRootHostStatusComm" + key for key in ("Manifest", "Cache", "Links"))
    links.extend(names[-1] + "/" + kind for kind in ("hard-link", "symlinks"))
    names.extend("TestOfflineRootRetiredSummary" + case for case in
                 ("Closed", "RequiresClosedEvidence", "NoOtherEntry", "LinkedMarkers"))
    check(p.returncode == 0 and not skipped and text.rstrip().endswith("PASS")
          and set(names + links).issubset(passed), ("record Go tests", p.returncode, text[-1600:]))
    return dict(passed=sum("/" not in name for name in passed), links=links, skipped=skipped)

roster, mode, limited_counts = communication()
refresh_counts = multiple_rosters()
published = workstations()
counts = round_trip(roster, mode, published)
station_history = compute_history()
rejections = guards()
restored = resize()
check(COUNTS == {"workspace-ctl":46, "station":5}, ("changed original coverage", COUNTS))
baseline = dict(COUNTS)
records = record_status()
check(COUNTS == {"workspace-ctl":57, "station":6}, ("changed record coverage", COUNTS))
choices = component_and_policy()
check(COUNTS == {"workspace-ctl":72, "station":9}, ("changed choice coverage", COUNTS))
limits = task_limits()
check(COUNTS == {"workspace-ctl":80, "station":15}, ("changed limits coverage", COUNTS))
handoff = watch_handoff()
bridge_tests = run_bridge_tests()
go_tests = run_record_tests()
print("WORKSPACE_QEMU_SMOKE " + json.dumps(dict(uid=os.getuid(), no_nic=True, checks=COUNTS,
      original=workspace_ctl.VERSION, reference_match=True, route=["ws02","ws01"],
      import_export_files=counts, filtered_import_export_files=limited_counts, comm_refresh=refresh_counts,
      rejected=rejections, rollback_units=restored, compute_history=station_history,
      watch_handoff=handoff, bridge_tests=bridge_tests, baseline=baseline, record_status=records, record_tests=go_tests, component_policy=choices, compute_limits=limits,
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
    with tempfile.TemporaryDirectory(prefix="workspace-tests-") as temp:
        tests = {}
        for name, package in (("workspace", "workspace"), ("wxbridge", "wxbridge"), ("watch-cli", "cmd/wxbridge")):
            binary = Path(temp) / (name + ".test")
            subprocess.run([args.go, "test", "-c", "-o", str(binary), "./" + package], cwd=ROOT,
                           check=True, env=build_environment())
            tests[binary.name] = binary.read_bytes()
    result = run_guest(runtime, args.go, PROGRAMS, GUEST, MARK, files=reference_files(),
                       executables=tests, timeout=300)
    for name, payload in tests.items():
        result[Path(name).stem + "_test_sha256"] = hashlib.sha256(payload).hexdigest()
    print(json.dumps(result, ensure_ascii=False, indent=2))
    return 0 if (result["uid"] == 1000 and result["no_nic"] and result["reference_match"]
                 and len(result["rollback_units"]) == 3 and len(result["rejected"]) == 6
                 and result["sync_retry"] and result["linked_heartbeat_filtered"]
                 and result["comm_refresh"] == [2, 1, 3, 3, 3, 0]
                 and result["compute_history"] == {"indexed":True, "links_rejected":2, "recovered":True}
                 and result["resize_committed"] and result["baseline"] == {"workspace-ctl":46, "station":5}
                 and result["record_status"]["index_unchanged"] and result["record_status"]["recovered"]
                 and result["record_status"]["resized"] and result["record_status"]["prefix_limits"] == [64,64,512]
                 and result["record_status"]["refused"] == ["symlink","hardlink","fifo","linked-slice"]
                 and result["record_tests"]["passed"] >= 97 and not result["record_tests"]["skipped"]
                 and len(result["record_tests"]["links"]) == 18
                 and result["component_policy"]["indexed"] and not result["component_policy"]["paired"]
                 and result["compute_limits"]["counts"] == [1, 0, 1, 0]
                 and not result["compute_limits"]["restored_grant"]
                 and len(result["bridge_tests"]) >= 26
                 and result["watch_handoff"] == {"watch":7, "pause":7, "status":1, "applied":4,
                                                  "duplicate_ignored":True, "disabled_deferred":True,
                                                  "empty_deferred":True}
                 and result["checks"] == {"workspace-ctl":90, "station":15}) else 1


if __name__ == "__main__":
    try:
        raise SystemExit(main())
    except (OSError, RuntimeError, subprocess.SubprocessError, ValueError) as exc:
        raise SystemExit(f"workspace QEMU smoke failed: {exc}") from None
