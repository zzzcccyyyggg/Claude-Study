"""Compare three independent synthetic control watch timelines with fixed archived Python branches."""

import ast
import hashlib
import io
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
from types import MethodType, SimpleNamespace

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))
from wechat_source_compare import MANIFEST, ROOT, SOURCE, extract


def checked_module(name):
    path = SOURCE / name
    raw = path.read_bytes()
    rel = path.relative_to(ROOT).as_posix()
    if path.is_symlink() or f"| `{rel}` | {len(raw)} | `{hashlib.sha256(raw).hexdigest()}` |" not in MANIFEST:
        raise ValueError(f"unexpected archive file: {name}")
    return ast.parse(raw, filename=rel).body


def guards():
    # Compile only the two idle exits and the control statements of tick.
    # Omit the import, heartbeat, connection check, UI and dispatcher paths.
    cls, = [x for x in checked_module("bridge.py") if isinstance(x, ast.ClassDef) and x.name == "Bridge"]
    tick, = [x for x in cls.body if isinstance(x, ast.FunctionDef) and x.name == "tick"]
    idle, = [x for x in checked_module("run.py") if isinstance(x, ast.FunctionDef) and x.name == "idle"]
    loop, = [x for x in idle.body if isinstance(x, ast.While)]
    idle.body = loop.body[:2]
    idle.args.defaults = []
    keep = [389, 392, 393, 398, 399, 410]
    tick.body = [x for x in tick.body if x.lineno in keep]
    if [x.lineno for x in idle.body] != [539, 541] or [x.lineno for x in tick.body] != keep:
        raise ValueError("unexpected control flow")
    code = ast.Module(body=[idle, tick], type_ignores=[])
    allowed = {"control_off", "_set", "_apply_mode_request", "yield_check", "log", "flush",
               "_unsettled", "clock", "config_changed", "cfg_checked_at"}
    if any(isinstance(x, (ast.Import, ast.ImportFrom))
           or isinstance(x, ast.Attribute) and x.attr not in allowed for x in ast.walk(code)):
        raise ValueError("unexpected operation in control guards")
    bridge = extract("bridge.py", "_apply_mode_request", "RELOAD RECHECK_EVERY", owner="Bridge",
                     type=type, Exception=Exception, OSError=OSError)
    env = {"__builtins__": {}, "RELOAD": bridge.RELOAD, "RECHECK_EVERY": bridge.RECHECK_EVERY}
    exec(compile(code, "<archived control guards>", "exec"), env)
    orca = extract("orca_client.py", "", "MODEL_RE EFFORTS", re=re)
    roster = extract("run.py", "_contact_ok _plain_ok _no_at parse_contacts parse_groups",
                     "CONTACTS_MAX GROUPS_MAX AGENTS GROUP_MEMBERS_MAX BRACKETS IDLE_EVERY",
                     orca_client=orca, json=SimpleNamespace(loads=json.loads))
    return env["idle"], env["tick"], bridge, roster


def roster_text():
    """Bind run.contacts_text to one in-memory file, with no filesystem access."""
    fixture = SimpleNamespace(value="")

    def join(directory, name):
        if directory is not fixture or name != "contacts.json":
            raise AssertionError("unexpected control leaf")
        return fixture

    def read(leaf, *, encoding):
        if leaf is not fixture or encoding != "utf-8":
            raise AssertionError("unexpected input")
        return io.StringIO(fixture.value, newline=None)

    source = extract("run.py", "contacts_text", "", control_dir=lambda: fixture,
                     os=SimpleNamespace(path=SimpleNamespace(join=join)), open=read,
                     OSError=OSError, UnicodeError=UnicodeError)
    return fixture, source.contacts_text


# Each timeline starts with an empty store and an independent worker clock.
# Pin the observation instants too, so a skipped boundary cannot be masked
# by an extra observation on another branch.
TIMELINES = {
    "TestControlWatchTimeline": (
        (0, 5, 10, 15, 20, 49, 50, 55, 85, 86, 114, 115, 120, 125, 130, 135, 136, 141),
        {"idle": 5, "tick": 11, "off": 2}, 6),
    "TestControlWatchRosterReversion": (
        (0, 10, 29, 30, 31, 59, 60, 65, 70, 75, 76, 105),
        {"idle": 2, "tick": 10, "off": 0}, 3),
    "TestControlWatchPartialRoster": (
        (0, 1, 18, 29, 30, 31, 59, 60, 65, 70, 75, 76, 81, 110, 111, 116, 146, 151),
        {"idle": 3, "tick": 15, "off": 0}, 6),
}

# Calls to the original change predicate, including the first idle observation.
CHECKS = {
    "TestControlWatchTimeline": (5, 10, 15, 50, 85, 115, 120),
    "TestControlWatchRosterReversion": (30, 60, 65, 70, 105),
    "TestControlWatchPartialRoster": (30, 60, 65, 70, 111, 146, 151),
}


def compare(rows, name="TestControlWatchTimeline"):
    seconds, expected, launches = TIMELINES[name]
    if tuple(row["second"] for row in rows) != seconds:
        raise AssertionError(f"incomplete or shifted timeline: {name}")
    idle, tick, bridge, roster = guards()
    fixture, read_text = roster_text()
    checked = []

    def changed():
        checked.append(at)
        return read_text() != signature

    files = {}
    store = SimpleNamespace(load=lambda k, default: files.get(k, default),
                            save=lambda k, data: files.update({k: data}),
                            touch=lambda k: files.update({k: True}), remove=lambda k: files.pop(k, None))
    worker = SimpleNamespace(store=store, log=lambda *args: None, _set=lambda state: None,
                             yield_check=lambda: False, _unsettled=lambda: False, flush=lambda hold: None)
    worker._apply_mode_request = MethodType(bridge._apply_mode_request, worker)
    live = empty = False
    previous, generation, deadline = "", 0, 0
    counts = {"idle": 0, "tick": 0, "off": 0}
    for row in rows:
        at, step = row["second"], row["step"]
        if at < deadline:
            raise AssertionError(f"early observation at {at}")
        # Parse only at launch. During a live tick the original guard
        # chooses whether to compare text, even if it is incomplete JSON.
        fixture.value = row["contacts"]
        launch = not live and not row["off"]
        if launch:
            signature = read_text()
            contacts = roster.parse_contacts(signature)
            groups = roster.parse_groups(signature, contacts)
            if contacts is None or groups is None:
                raise ValueError(f"invalid synthetic launch roster in {name} at {at}")
            live, empty = True, not (contacts or groups)
            worker.cfg_checked_at = at
            generation += 1
        # These closures are called only during this observation.
        worker.control_off = lambda: row["off"]
        worker.config_changed = changed
        worker.control_mode = lambda: row["mode"]
        worker.clock = lambda: at
        code = 0
        if not live:
            # The shell does not launch a worker when the switch is off.
            counts["off"] += 1
            phase = "off" if previous == "off" else "disabled"
        elif empty:
            counts["idle"] += 1
            code = idle(None, worker.control_off, worker.config_changed, None, None) or 0
            phase = "no-peers"
        else:
            counts["tick"] += 1
            code = {None: 0, "off": 3, "reload": bridge.RELOAD}[tick(worker)]
            phase = "running"
        if code:
            live = False
            phase = {3: "off", bridge.RELOAD: "restart"}[code]
        previous = phase
        # The launch loop and non-idle delays follow the shell and run()
        # source. Neither a shell command nor the worker loop is executed.
        delay = (roster.IDLE_EVERY if empty else 1) if live else 5
        deadline = at + delay
        want = (phase, generation, launch, live, code, delay * 1000,
                "pause" in files, files.get("modeseq.json", {}).get("seq", -1))
        got = (step["phase"], step["generation"], step.get("launch", False), step.get("run", False),
               step.get("worker_exit", 0), step["wait_ms"], row["paused"], row["receipt"])
        if got != want:
            raise AssertionError(f"{name} at {at}: {got} != {want}")
    if tuple(checked) != CHECKS[name]:
        raise AssertionError(f"unexpected roster comparison times for {name}: {checked}")
    if counts != expected or generation != launches:
        raise AssertionError(f"incomplete {name}: {counts}, {generation}")
    return counts


def exercise():
    with tempfile.TemporaryDirectory(prefix="watch-control-") as tmp:
        env = dict(os.environ, GOENV="off", GOWORK="off", GOPROXY="off", GOSUMDB="off", GOVCS="*:off",
                   GOTOOLCHAIN="local", GOTELEMETRY="off", CGO_ENABLED="0", GOFLAGS="-buildvcs=false -mod=readonly",
                   TMP=tmp, TEMP=tmp, TMPDIR=tmp)
        pattern = "^(" + "|".join(TIMELINES) + ")$"
        run = subprocess.run(["go", "test", "-count=1", "-json", "-run", pattern, "./wxbridge"],
                             cwd=ROOT, env=env, stdout=subprocess.PIPE, check=True, timeout=180)
    observations = {name: [] for name in TIMELINES}
    for line in run.stdout.splitlines():
        event = json.loads(line)
        name = event.get("Test")
        if name in observations and "WATCH-COMPARE " in event.get("Output", ""):
            observations[name].append(json.loads(event["Output"].split("WATCH-COMPARE ", 1)[1]))
    checked = [compare(rows, name) for name, rows in observations.items()]
    return {key: sum(counts[key] for counts in checked) for key in ("idle", "tick", "off")}


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise()
    print(f"通过 {sum(result.values())} 次合成观察（基础 18 次、替换恢复 12 次、半写和重载 18 次），原版空名单判断 {result['idle']} 次、正常轮次判断 "
          f"{result['tick']} 次，另核对关闭时不启动 {result['off']} 次。")
