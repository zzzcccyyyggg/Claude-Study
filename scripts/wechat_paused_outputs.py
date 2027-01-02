"""Compare background staging during a manual pause in isolated offline stores."""

import base64
from contextlib import nullcontext
import hashlib
import json
from pathlib import Path
import sys
import tempfile
from types import MethodType, SimpleNamespace

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check
from demo import build
from host_files import B, HISTORY, Lab, NORMAL, message
from turns import A, CONTACTS, finish, publish, states, transfer, unavailable
from wechat_source_compare import extract
from workers import GROUP, TITLE, verify


NAME = "暂停前发布.txt"
C = "丙值班"
PEERS = CONTACTS + [dict(name=C, agent="codex")]
GROUPS = [dict(name=GROUP, agent="codex", self="助手", members=["张三"])]


def bind(obj, methods, names):
    for name in names.split():
        setattr(obj, name, MethodType(getattr(methods, name), obj))
    return obj


def original(data, active):
    """Only verified, named methods. No UI, filesystem, network or thread."""
    class Empty(Exception):
        pass

    def no_requests():
        raise Empty

    elapsed = 0
    start = 1700000000
    clock = lambda: start + elapsed / 1000
    item = dict(name=NAME, size=len(data), mtime_ns=start * 10**9)
    log, pending, reads = [], [], []

    def read(name):
        check(name == NAME, "原文读取了样本外的文件")
        reads.append(name)
        return data

    def stage(*parts, **kw):
        check(parts[:2] == ("xfer", "out") and parts[-1] == NAME and kw["data"] == data, "暂存内容变化")
        return "memory"

    def peer(name):
        times = [dict(start=start, end=start)] if name in active else []
        dispatcher = bind(SimpleNamespace(clock=clock, turns=times, cond=nullcontext()), activity, "active_at")
        box = SimpleNamespace(put=lambda text: pending.append((name, text, None)),
                              put_file=lambda path, label, media: pending.append((name, label, media)))
        return SimpleNamespace(name=name, dispatcher=dispatcher, store=name, outbox=box)

    activity = extract("dispatch.py", "active_at", "TURN_LEAD TURN_GRACE", owner="Dispatcher")
    scan = extract("outbox.py", "scan", "STABLE_SECS PER_ROUND", owner="Scanner")
    ledger = extract("outbox.py", "meta_seen content_seen add save", "LEDGER_CAP", owner="Ledger")
    methods = "step poll owners _new _send"
    files = extract("outfiles.py", methods, "POLL_EVERY", owner="OutFiles",
                    queue=SimpleNamespace(Empty=Empty),
                    safe_name=lambda name: name == NAME, sha256=lambda raw: hashlib.sha256(raw).hexdigest(),
                    uuid=SimpleNamespace(uuid4=lambda: SimpleNamespace(hex="a"*32)),
                    fileguard=SimpleNamespace(name_blocked=lambda _: False,
                                              check_outbound=lambda *_: dict(ok=True, needs_confirm=False, ext="txt", kind="text")),
                    record=lambda store, direction, name, result, wall: log.append((store, direction, name, result)))
    bridge = extract("bridge.py", "drain", "", owner="Bridge")
    # No sender, outbox or pacer is available: the manual branch must return.
    paused = SimpleNamespace(state="running", paused=lambda: True)
    worker = bind(SimpleNamespace(
        clock=clock, next_poll=start+files.POLL_EVERY, every=files.POLL_EVERY, auto=True,
        baseline=False, requests=SimpleNamespace(get_nowait=no_requests), log=lambda *_: None,
        client=SimpleNamespace(configured=lambda: True, ls=lambda _: [item], get=read),
        store=SimpleNamespace(write_bytes=stage), peers=[peer(c["name"]) for c in PEERS],
        tries={}, _remember=lambda *_: None,
        ledger=bind(SimpleNamespace(items=[], store=None), ledger, "meta_seen content_seen add save"),
        scanner=bind(SimpleNamespace(clock=clock, seen={}, stable_after=scan.STABLE_SECS, per_round=scan.PER_ROUND),
                     scan, "scan")), files, methods)

    def advance(milliseconds):
        nonlocal elapsed
        elapsed += milliseconds
        worker.step()
        bridge.drain(paused)
        check(len(reads) == sum(media == "file" for _, _, media in pending), "有未归属的自动下载")
        check(log == [(name, "out", NAME, "queued" if media else "ambiguous") for name, _, media in pending],
              "原文收发记录不符")
        return list(pending)
    return advance


def roster(step, peers=PEERS):
    r = step("roster", roster=dict(contacts=peers, groups=GROUPS))
    check(r["contacts"] == len(peers) and r["groups"] == 1, r)


def prepare(step, active=(B,)):
    roster(step)
    for who in active:
        finish(step, who, answer="回合完成。")
    data = publish(step, NAME)
    step("mode", mode="manual", seq=1)
    return data


def paused(step, count):
    s = step("status")
    check(s["mode"] == "manual" and s["notices"] == count and s["pending"] == 0, s)
    step("dispatch-peek", "error")


def observe(step, advance, ms, by_tick):
    if by_tick:
        tick = step("bridge-tick", tick=dict(elapsed_ms=ms))
        check(tick["state"] == "paused" and not tick["items"], tick)
    else:
        check(ms % 1000 == 0, ms)
        step("advance", "flushed", seconds=ms//1000)
    expected = advance(ms)
    paused(step, len(expected))
    return expected


def migrate(lab, folder, store, kind, expected):
    directory, target = folder / kind, folder / (kind+"-import")
    count = transfer(lab, kind+"-export", store, directory)
    root = directory / "home/ws02" if kind == "host" else directory
    bridge = root / ".wxbridge"
    check(not (directory / HISTORY).exists() and (bridge / "pause").is_file(), "普通迁移丢失人工模式或混入历史")
    queue = json.loads((bridge / "sendq.json").read_bytes())
    check([(n["to"], n["text"], n["media"]) for n in queue] == expected
          and all(n["kind"] == "file" for n in queue), "迁移后出件内容或归属改变")
    check(transfer(lab, kind+"-import", directory, target) == count, kind)
    return target


def normal(lab, folder, multiple):
    active = (A, B) if multiple else (B,)
    store = folder / "source"
    with lab.session(NORMAL, store) as step:
        data = prepare(step, active)
        advance = original(base64.b64decode(data), active)
        observe(step, advance, 9999, True)
        observe(step, advance, 1, True)
        step("workspace-output", "error", output=dict(action="list"))
        step("workspace-output", "error", output=dict(action="poll"))
        denied = message(step, "paused", B, "drop", text="/取 "+NAME)
        check(denied["reason"] == "paused" and "attachment" not in denied and "receipt" not in denied, denied)
    with lab.session(NORMAL, store) as step:
        paused(step, 0)
        expected = observe(step, advance, 10000, False)
        check([p for p, _, _ in expected] == list(active), "原版文件归属改变")
        check(observe(step, advance, 10000, True) == expected, "重复扫描产生了新出件")
    if not multiple:
        for kind in ("bridge", "host"):
            store = migrate(lab, folder, store, kind, expected)
            with lab.session(NORMAL, store) as step:
                paused(step, 1)
    with lab.session(NORMAL, store) as step:
        paused(step, len(expected))
        step("mode", mode="auto", seq=2)
        states(step, {NAME: "ambiguous" if multiple else "queued"})
        for peer, text, media in expected:
            n = step("dispatch-peek", "notice")
            check(n["kind"] == "output" and n["to"] == peer, n)
            if media:
                check(n["attachment"] == dict(name=text, data=data), n)
                step("verify-delivery", "unconfirmed", id=n["id"], delivery=[dict(title=TITLE)])
                check(step("dispatch-peek", "notice") == n, "错误的群回执消耗了文件")
                step("verify-delivery", "ack", id=n["id"],
                     delivery=[dict(title=peer, checks=[dict(changed=True, cleared=True)])])
                step("ack", "error", id=n["id"])
            else:
                check(n["file"]["status"] == "ambiguous" and "attachment" not in n and n["parts"] == [text], n)
                verify(step, n, peer, True)
        unavailable(step, C, NAME)
    with lab.session(NORMAL, store) as step:
        for _ in range(2):
            step("advance", "flushed", seconds=10)
        step("dispatch-peek", "error")
        states(step, {NAME: "ambiguous" if multiple else "sent"})


def withdrawal(lab, folder, staged):
    source = folder / "source"
    with lab.session(NORMAL, source) as step:
        prepare(step)
        step("advance", "flushed", seconds=10)
        if staged:
            step("bridge-tick", tick=dict(elapsed_ms=10000))
        paused(step, int(staged))
        roster(step, [PEERS[0], PEERS[2]])
        roster(step)
    with lab.session(NORMAL, source) as step:
        step("bridge-tick", tick=dict(elapsed_ms=10000))
        step("advance", "flushed", seconds=10)
        paused(step, 0)
        step("mode", mode="auto", seq=2)
        step("dispatch-peek", "error")
        states(step, {NAME: "revoked"})
        unavailable(step, B, NAME)


def exercise(binary, work):
    lab = Lab(binary, work)
    for case in ("private", "ambiguous", "before", "after"):
        with tempfile.TemporaryDirectory(prefix="paused-"+case+"-", dir=work) as tmp:
            if case in ("private", "ambiguous"):
                normal(lab, Path(tmp), case == "ambiguous")
            else:
                withdrawal(lab, Path(tmp), case == "after")
    return lab.count, lab.sessions


def upgrade(previous, binary, work):
    """The release upgrade check supplies both verified project binaries."""
    from upgrade_v71 import history

    old, current = Lab(previous, work), Lab(binary, work)
    for op in ("advance", "bridge-tick"):
        def scan(step):
            if op == "advance":
                step(op, "flushed", seconds=10)
            else:
                check(step(op, tick=dict(elapsed_ms=10000))["state"] == "paused", op)

        with tempfile.TemporaryDirectory(prefix="paused-upgrade-"+op+"-", dir=work) as tmp:
            store = Path(tmp) / "source"
            record = store / "session.json"
            with old.session(NORMAL, store) as step:
                data = prepare(step)
                scan(step)
                scan(step)
                check(step("status")["notices"] == 0, "旧版本的收尾行为不符")
            prefix = history(record)
            check(len(prefix) == 9 and all(r["Revision"] == 44 and "PausedOutputs" not in r for r in prefix),
                  "旧版本记录结构不符")
            with current.session(NORMAL, store) as step:
                check(step("status")["notices"] == 0, "重开时重算了旧版暂停时钟")
                scan(step)
                check(step("status")["notices"] == 0, "把旧版暂停时钟当成稳定观察")
            with current.session(NORMAL, store) as step:
                scan(step)
                paused(step, 1)
            with current.session(NORMAL, store) as step:
                step("mode", mode="auto", seq=2)
                n = step("dispatch-peek", "notice")
                check(n["kind"] == "output" and n["to"] == B and
                      n["attachment"] == dict(name=NAME, data=data), "升级后附件或归属改变")
                step("ack", id=n["id"])
            with current.session(NORMAL, store) as step:
                step("dispatch-peek", "error")
            rows = history(record)
            check(len(rows) == 14 and rows[:len(prefix)] == prefix and
                  [r["Request"]["op"] for r in rows if r.get("PausedOutputs")] == [op, op],
                  "升级改变旧记录或重复计算扫描")
    return old.count + current.count, old.sessions + current.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-paused-outputs-") as tmp:
        root = Path(tmp).resolve()
        station = root / "station.exe"
        build(station)
        count, sessions = exercise(station, root)
    print(f"已核对人工暂停中的出件扫描、归属和撤销，完成 {count} 次交互、{sessions} 个会话。")
