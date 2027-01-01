"""Compare offline status with archived agent decisions on synthetic data only."""

import argparse
from collections import Counter
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import tempfile
from types import SimpleNamespace

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from workspace_compute_status_compare import ROOT, check, selected, snapshot
from workspace_record_status_compare import SCOPE, STATE, query, records, reference as record_reference, write


CONF = "usr/local/lib/workspace-mgr/setup/agents.conf"
HOME = "home/lab_work/"
NPM = HOME + ".npm-global/"
MODULES = NPM + "lib/node_modules/"
CACHE = HOME + ".config/workspace/agent-versions.json"
NATIVE = HOME + ".local/bin/agy"
STAMP = 1700000000
CONFIG = b"""# Synthetic definitions. No installers or version commands.
antigravity|native:antigravity|v|agy|unused
deepseek|@lab/special|v|special|unused
grok|grok|v|grok|unused
claude|cli|v|claude|unused
codex|bad/package|v|invalid|unused
codex|@lab/code|v|code|unused
codex|duplicate|v|other|unused
unknown|tool|v|tool|unused
"""


def agent_reference():
    """Run selected decisions with opaque tuple handles and in-memory bytes.

    The extracted functions receive no system os module, real descriptor,
    filesystem path or open builtin. Every lookup is in a fixture snapshot.
    """
    cfg = selected("config.py", "AGENT_IDS ROLE_WORK ROLE_COMM ROLES")
    role = selected("role.py", "role_of is_comm", config=cfg)
    nodes = {}

    def lookup(handle):
        if handle not in nodes:
            raise FileNotFoundError("missing fixture entry")
        return nodes[handle]

    def open_node(name, flags, *, dir_fd=()):
        handle = dir_fd + (name,)
        _, data = lookup(handle)
        if flags == 1:
            if data is not None:
                raise NotADirectoryError("fixture directory required")
        else:
            check(flags == 0 and name in ("agent-versions.json", "package.json"), "unexpected sample read")
        return handle

    def directories(start, parts):
        for name in parts:
            start = open_node(name, 1, dir_fd=start)
        return start

    def metadata(handle):
        modified, data = lookup(handle)
        mode = stat.S_IFDIR if data is None else stat.S_IFREG
        if data is not None and handle[-2] == "bin":
            mode |= 0o700
        return SimpleNamespace(st_mode=mode, st_size=len(data or b""), st_uid=1000,
                               st_mtime=modified // 1_000_000_000)

    def stat_node(name, *, dir_fd, follow_symlinks):
        check(follow_symlinks is False, "unexpected link traversal")
        return metadata(dir_fd + (name,))

    def read_node(handle, count):
        limits = {"agent-versions.json": 16385, "package.json": 65537}
        check(handle[-1] in limits and 0 < count <= limits[handle[-1]], "unexpected sample size")
        return lookup(handle)[1][:count]

    def names(handle):
        return [key[-1] for key in nodes if key[:-1] == handle]

    memory = SimpleNamespace(open=open_node, stat=stat_node, fstat=metadata, read=read_node,
                             listdir=names, O_RDONLY=0, O_NOFOLLOW=0, O_CLOEXEC=0, O_NONBLOCK=0)
    # selected verifies the archived file digest and compiles only named AST
    # nodes. Path derivation and configuration delivery are fixture adapters.
    ref = selected(
        "agents.py",
        "NPM_DIR NATIVE_PKGS NATIVE_DIR VERSIONS_DIR VERSIONS_NAME _MIN_SIZE _BIN_RE _PKG_RE "
        "_VERSION_RE _PKG_JSON_MAX _VERSIONS_MAX _MAX_HOPS entries checked _usable _exists "
        "_retired _version _native _read_versions inspect agents_of status_of",
        config=cfg, role=role, re=SimpleNamespace(compile=re.compile, escape=re.escape),
        json=SimpleNamespace(loads=json.loads), os=memory, _FLAGS=1, _open_dirs=directories,
        stat=SimpleNamespace(S_ISDIR=stat.S_ISDIR, S_ISREG=stat.S_ISREG, S_ISLNK=stat.S_ISLNK),
        _close=lambda _: None, _wanted=lambda ctx: ctx.wanted,
        derive=lambda ws_id, user: {"user": user or ws_id}, range=range,
        FileNotFoundError=FileNotFoundError, OSError=OSError, AttributeError=AttributeError,
        UnicodeDecodeError=UnicodeDecodeError, CtlError=ValueError)

    def project(ws_id, row, sample):
        nodes.clear()
        nodes.update((p.parts, value) for p, value in sample.items() if p.parts[:1] == ("home",))
        text = sample[Path(CONF)][1].decode("utf-8")
        ctx = SimpleNamespace(homes_root="home", wanted=ref.entries(text))
        return dict(agents=ref.agents_of(ctx, ws_id, row), agentsBroken=ref.status_of(ctx, ws_id, row))
    return project


def command(root, name, size):
    # Inert bytes, never launched. Unix uses the execute bit for classification.
    write(root, name, b"x" * size)
    if os.name != "nt":
        (root / name).chmod(0o700)


def cache(at=STAMP, size=1 << 20, mtime=STAMP):
    return dict(checkedAt=at, latest={"codex": "1.2.4", "claude": False, "grok": "2.0.1",
                                      "deepseek": "3.2.1", "antigravity": "invalid"},
                native={"antigravity": dict(version="4.0.0", size=size, mtime=mtime)})


def install_samples(root):
    write(root, CONF, CONFIG)
    command(root, NPM + "bin/code", 1)
    command(root, NPM + "bin/claude", 4095)
    command(root, NATIVE, 1 << 20)
    os.utime(root / NATIVE, (STAMP, STAMP))
    write(root, MODULES + "@lab/code/package.json", {"version": "1.2.3-rc+5"})
    write(root, MODULES + "cli/package.json", b'{"version":"2.0.0"}'.ljust(65536))
    write(root, MODULES + "@lab/.special-A1b2C3d4/marker", b"pending")
    write(root, CACHE, cache())


def compare(binary):
    record = record_reference()
    agents = agent_reference()
    totals, states = Counter(), Counter()
    direct, offline = [], []
    work = records()["ws01"]

    def verify(name, root, expected_states, ws_id="ws01", **changes):
        rows = records() if ws_id == "ws02" else {"ws01": dict(work)}
        row = rows[ws_id]
        row.update(changes)
        state = json.dumps(dict(version=1, workspaces=rows), ensure_ascii=False).encode()
        if not (root / STATE).exists() or (root / STATE).read_bytes() != state:
            write(root, STATE, state)
        expected = record(ws_id, row, {})
        if expected_states is None:
            # Missing, unreadable and oversized configuration samples are
            # specific to our optional projection, outside Python parity.
            offline.append(name)
        else:
            report = agents(ws_id, row, snapshot(root))
            items = report["agents"]
            check([item["state"] for item in items] == expected_states.split(), (name, report))
            check(report["agentsBroken"] == [item["id"] for item in items if item["state"] == "broken"],
                  (name, "unexpected broken list"))
            expected.update(report)
            direct.append(name)
            states.update(item["state"] for item in items)
            totals["broken_ids"] += len(report["agentsBroken"])
            totals["reported_versions"] += sum(item["version"] is not None for item in items)
            totals["checked_at"] += sum("checkedAt" in item for item in items)
            totals["latest"] += sum("latest" in item for item in items)
        # Compares the complete typed response and checks all directory and
        # file names, byte contents and modification times across the process.
        query(binary, root, ws_id, expected)

    root = binary.parent / "installed"
    install_samples(root)
    write(root, "study/host.json", b"fixture index")
    write(root, "study/session.bin", b"fixture history")
    initial = "ok broken absent broken ok"
    verify("mixed", root, initial)
    verify("reopen", root, initial)
    verify("stopped", root, initial, state="stopped")
    verify("failed", root, initial, state="failed", failedStep="环境安装")
    verify("destroying", root, initial, state="destroying")
    verify("destroyed", root, "", state="destroyed")
    verify("setup_disabled", root, "", setupVersion=0)
    command(root, "home/lab_comm/.npm-global/bin/code", 1)
    verify("communication", root, "", ws_id="ws02", setupVersion=1)

    command(root, NPM + "bin/claude", 4096)
    command(root, NPM + "bin/special", 1)
    write(root, MODULES + "@lab/special/package.json", {"version": "3.2.0"})
    repaired = "ok ok absent ok ok"
    verify("repaired", root, repaired)
    write(root, CACHE, cache(mtime=STAMP - 1))
    verify("stale_mtime", root, repaired)
    write(root, CACHE, cache(size=(1 << 20) - 1))
    verify("stale_size", root, repaired)
    write(root, CACHE, cache(at=1 << 40))
    verify("invalid_clock", root, repaired)
    bounded = json.dumps(cache(at=(1 << 40) - 1)).encode().ljust(16384)
    write(root, CACHE, bounded)
    verify("last_valid_clock", root, repaired)
    write(root, CACHE, bounded + b" ")
    verify("oversized_cache", root, repaired)
    write(root, CACHE, b"{")
    verify("malformed_cache", root, repaired)
    write(root, MODULES + "cli/package.json", b'{"version":"2.0.0"}'.ljust(65537))
    write(root, MODULES + "@lab/code/package.json", {"version": "invalid"})
    command(root, NATIVE, (1 << 20) - 1)
    command(root, NPM + "bin/code", 0)
    verify("truncated", root, "broken ok absent ok broken")

    empty = binary.parent / "partial"
    write(empty, CONF, CONFIG)
    verify("missing_home", empty, "")
    write(empty, CACHE, cache())
    verify("absent_with_cache", empty, "absent absent absent absent absent")
    write(empty, NPM + "lib/node_modules/cli/package.json", {"version": "2.1.0"})
    verify("package_only", empty, "absent broken absent absent absent")
    write(empty, CONF, b"codex|@lab/code|v|code|unused\n".ljust(65536))
    verify("only_configured", empty, "absent")
    write(empty, CONF, b"unknown|x|v|x|unused\n# empty\n")
    verify("no_valid_entries", empty, "")
    write(empty, CONF, b"")
    verify("empty_config", empty, "")

    (root / CONF).unlink()
    verify("missing_config", root, None)
    write(root, CONF, b"\xff")
    verify("invalid_utf8_config", root, None)
    write(root, CONF, CONFIG.ljust(65537))
    verify("oversized_config", root, None)

    return dict(scope=SCOPE, queries=len(direct) + len(offline), compared_queries=len(direct),
                offline_only_queries=len(offline), compared_items=sum(states.values()), states=dict(states),
                **totals, read_only=True, reference_cases=direct, offline_only_cases=offline)


def exercise():
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="agent-status-") as tmp:
        binary = Path(tmp).resolve() / ("workspace-ctl.exe" if os.name == "nt" else "workspace-ctl")
        subprocess.run(["go", "build", "-o", binary, "./cmd/workspace-ctl"], cwd=ROOT,
                       env=env, stdin=subprocess.DEVNULL, check=True)
        return compare(binary)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise()
    print(json.dumps(result) if args.json else
          f"智能体状态对照通过。{result['compared_queries']} 次原文对照共 {result['compared_items']} 条记录，"
          f"另有 {result['offline_only_queries']} 次离线边界查询。全部 {result['queries']} 次查询均未改写目录。")
