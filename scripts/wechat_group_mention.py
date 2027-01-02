"""Compare synthetic off-screen group mentions with selected original bridge methods.

All observations are in memory or temporary offline station directories.
No client, screenshot, real message, assistant or native UI is used.
"""

import argparse
from contextlib import nullcontext
import json
import os
from pathlib import Path
import re
import sys
import tempfile
from types import MethodType, SimpleNamespace
import unicodedata

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, INDEX, Lab, NORMAL
from turns import transfer
from upgrade_v71 import history
from wechat_hint_transfer import CHOICE, MEMBER, roster
from wechat_source_compare import extract
from workers import GROUP, TITLE, verify


OLD = dict(side="L", sender=MEMBER, text="前天的发言")
PAST = dict(side="L", sender=MEMBER, text="@助手 旧消息")
FIRST = dict(side="L", sender="李四", text="今天新发言")
SECOND = dict(side="L", sender="李四", text="第二行")
OWN = dict(side="R", text="@群友 收到")
TEXT = "[群「项目组」] 有人 @ 了小号，但那句话已经被后面的消息顶出屏幕，没看到。要的话请他再 @ 一次"
# Previous group rows, visible group rows, switched via the list, warn.
CASES = {
    "missed": ([OLD], [FIRST, SECOND], True, True),
    "known": ([PAST, OLD], [PAST, SECOND], True, True),
    "outgoing": ([OLD], [FIRST, OWN], True, True),
    "manual-view": ([OLD], [FIRST, SECOND], False, False),
    "fullwidth": ([OLD], [dict(FIRST, text="＠路过 早安")], True, False),
    "unlisted": ([OLD], [dict(FIRST, sender="旁观者", text="@助手 早安")], True, False),
    "overlap": ([OLD], [OLD, OWN], True, False),
}


def rules():
    common = extract("common.py", "squash levenshtein similarity", "_ZERO_WIDTH", re=re, unicodedata=unicodedata)
    seen = extract("seen.py", "same _score align slim", "MIN_RATIO", similarity=common.similarity)
    memory = extract("seen.py", "plan commit", "KEEP", owner="Seen", align=seen.align, slim=seen.slim)
    gate = extract("gate.py", "maybe_at", "")
    worker = extract("bridge.py", "_other_unread _switched process _tell", "LIST_EVERY", owner="Bridge",
                     seen=seen, gate=gate)
    uuid = SimpleNamespace(uuid4=lambda: SimpleNamespace(hex="0123456789ab"))
    queue = extract("dispatch.py", "put", "", owner="Outbox", uuid=uuid)
    peer_box = extract("dispatch.py", "put", "", owner="PeerOutbox")
    return seen, memory, worker, queue, peer_box


def original(source, previous, visible, via):
    seen, memory, worker, queue, peer_box = source
    saved, plans = {}, []

    def save(name, *, data):
        check(name in ("bubbles.json", "sendq.json"), "原文尝试了基线或发件箱以外的存储")
        saved[name] = list(data)

    def plan(rows):
        result = memory.plan(history, rows)
        plans.append(result["how"])
        return result

    def peer(name, group):
        box = SimpleNamespace(outbox=outbox, to=name)
        box.put = MethodType(peer_box.put, box)
        return SimpleNamespace(name=name, is_group=group, outbox=box)

    def unread(others, groups):
        check(not others and groups == [GROUP], "候选名单不符")
        return groups if via else []

    history = SimpleNamespace(seq=[seen.slim(row) for row in previous], plan=plan, store=SimpleNamespace(save=save))
    history.commit = MethodType(memory.commit, history)
    outbox = SimpleNamespace(lock=nullcontext(), items=[], store=SimpleNamespace(save=save))
    outbox.put = MethodType(queue.put, outbox)
    admin, group = peer(PEER, False), peer(GROUP, True)
    ui = SimpleNamespace(title=lambda: TITLE, list_snapshot=lambda: (), unread=unread, switch_to=lambda n: n == GROUP)
    # We compare selection, alignment and the notice only. Incoming bubble
    # handling is a no-op. No copy, dispatch or real window method exists.
    bridge = SimpleNamespace(ui=ui, peers=[admin, group], peer=admin, admin=admin, seen=history,
                             last_list=None, list_checked=None, via_mention=None, change_at=None, visited={},
                             _peer_for=lambda title: group if title == TITLE else None, _read=lambda p: visible,
                             _handle_one=lambda *args: None, log=lambda *args: None, clock=lambda: 0, wall=lambda: 100)
    bridge._switched = MethodType(worker._switched, bridge)
    bridge._tell = MethodType(worker._tell, bridge)
    check(worker._other_unread(bridge, 0) == via and bridge.via_mention == (GROUP if via else None),
          "原文会话选择不符")
    worker.process(bridge)
    before = outbox.items.copy()
    worker.process(bridge)
    check(outbox.items == saved.get("sendq.json", []) == before and bridge.via_mention is None
          and plans[1] == "overlap", "原文重复触发了群提醒")
    # The station uses a distinct scoped receipt. Compare every other field.
    return plans[0], saved["bubbles.json"], [{k: v for k, v in item.items() if k != "id"} for item in before]


def inspect(step, expected):
    status = step("status")
    check(status["work"] == "ws01" and status["comm"] == "ws02" and not status["pending"]
          and status["notices"] == len(expected), "意外的任务或待发数量")
    if not expected:
        step("dispatch-peek", "error")
        return
    source, = expected
    hint = step("dispatch-peek", "notice")
    check(hint["kind"] == "mention-off-screen" and hint["to"] == source["to"] == PEER
          and hint["parts"] == [source["text"]] and "kind" not in source and hint["id"] and not hint.get("request")
          and not {"attachment", "file", "sender", "receipt"}.intersection(hint), "提醒未按原文只交给原主控")
    return hint


def screens(step, previous, visible, via, expected):
    alignment, seen, sent = expected
    roster(step)
    primary = dict(title=PEER, rows=[])
    group = dict(title=TITLE, group=True, rows=previous)
    for view in (primary, group, primary):
        step("bridge-tick", tick=dict(screen=view))
    if via:
        choice = step("bridge-tick", tick=dict(mentions=[GROUP]))
        check(choice["selection"] == "switch-unread" and choice["to"] == GROUP,
              "会话列表提及未选中对应群")
    view = dict(group, rows=visible)
    result = step("bridge-tick", tick=dict(screen=view))
    check(result["alignment"] == alignment and result["to"] == GROUP
          and all(item["action"] == "drop" for item in result["items"]), "群画面误触发了任务或答复")
    # Force a stable second read of the same rows without resetting seen.
    step("bridge-tick", tick=dict(screen=view, moving=True))
    again = step("bridge-tick", tick=dict(screen=view))
    check(again["alignment"] == "overlap" and not again["items"], "同屏重复识别")
    check(step("seen-export", seen=dict(title=TITLE, group=True))["bubbles"] == seen, "已读群基线不同")
    return inspect(step, sent)


def migrate(lab, mode, state, expected):
    exported, target = lab.cwd / ("plain-" + mode), lab.cwd / ("cold-" + mode)
    count = transfer(lab, mode + "-export", state, exported)
    files = tree(exported)
    host = mode == "host"
    outer = INDEX if host else "snapshot.json"
    root = ("home/ws02/" if host else "") + ".wxbridge/"
    check(count == len(files) and outer in files and HISTORY not in files and not json.loads(files[outer]).get("with_history"),
          "普通目录混入备份历史")
    item, = json.loads(files[root + "sendq.json"])
    source, = expected
    check(item.get("id") and item == dict(source, id=item["id"]) and "kind" not in item,
          "发送队列应保留普通文本且不带 kind")
    check(transfer(lab, mode + "-import", exported, target) == count and tree(exported) == files,
          "冷迁移改写了导出目录")
    return target


def delivery(lab, state, note, expected):
    with lab.session(NORMAL, state) as step:
        check(inspect(step, expected) == note, "原会话重开后回执变化")
        verify(step, note, TITLE, False)
    prior = note
    for mode in ("host", "bridge"):
        state = migrate(lab, mode, state, expected)
        with lab.session(NORMAL, state) as step:
            current = inspect(step, expected)
            check(current["id"] != prior["id"], "迁移沿用旧确认编号")
            step("ack", "error", id=prior["id"])
            verify(step, current, TITLE, False)
            prior = current
    with lab.session(NORMAL, state) as step:
        check(inspect(step, expected) == prior, "通讯区重开改变了原收件人或回执")
        verify(step, prior, PEER, True)
        inspect(step, [])
    with lab.session(NORMAL, state) as step:
        step("ack", "error", id=prior["id"])
        inspect(step, [])


def revocations(lab, expected):
    # Branch three times from the same ordinary host directory while the
    # original recipient remains listed. A later restoration cannot revive it.
    original_group = dict(name=GROUP, self="助手", members=[MEMBER, "李四"], **CHOICE)
    primary = dict(name=PEER)
    for name, contacts, groups in (
        ("primary", [dict(name="编辑"), primary], [original_group]),
        ("membership", [primary], [dict(original_group, members=[MEMBER])]),
        ("removed", [primary], []),
    ):
        state = lab.cwd / ("revoked-" + name)
        transfer(lab, "host-import", lab.cwd / "plain-host", state)
        with lab.session(NORMAL, state) as step:
            note = inspect(step, expected)
            step("roster", roster=dict(contacts=contacts, groups=groups))
            step("ack", "error", id=note["id"])
            inspect(step, [])
            roster(step)
        with lab.session(NORMAL, state) as step:
            step("ack", "error", id=note["id"])
            inspect(step, [])


def exercise(binary, work):
    lab = Lab(binary, work)
    source = rules()
    for name, (previous, visible, via, warn) in CASES.items():
        expected = original(source, previous, visible, via)
        check(expected[2] == ([dict(to=PEER, text=TEXT)] if warn else []), f"{name} 原文分支不符")
        state = work / name
        with lab.session(NORMAL, state) as step:
            note = screens(step, previous, visible, via, expected)
        tagged = [event for event in history(state / "session.json") if event.get("MentionNotice")]
        check(len(tagged) == int(warn) and all(event["Revision"] >= 44 for event in tagged),
              "新版提醒缺少回放标记，或对普通帧错误加标记")
        if name == "missed":
            delivery(lab, state, note, expected[2])
            revocations(lab, expected[2])
    print("七组群画面与原文一致。整机、通讯区普通迁移保留未确认提醒，改主控、改成员或删除群都会撤销。")
    return lab.count, lab.sessions


def run(binary):
    with tempfile.TemporaryDirectory(prefix="offline-mention-") as tmp:
        return exercise(Path(binary).resolve(strict=True), Path(tmp).resolve())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--station", type=Path, help="使用已编译的本项目离线 station 程序")
    args = parser.parse_args()
    if args.station:
        count, sessions = run(args.station)
    else:
        with tempfile.TemporaryDirectory(prefix="offline-mention-build-") as tmp:
            binary = Path(tmp).resolve() / ("station.exe" if os.name == "nt" else "station")
            build(binary)
            count, sessions = run(binary)
    print(f"通过 {count} 次离线交互、{sessions} 个会话进程。临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
