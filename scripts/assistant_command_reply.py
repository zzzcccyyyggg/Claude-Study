"""Check durable private commands, group notices and a real station result in one route."""

import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_recipient import PRIMARY, SECOND, QUEUE, station
from bootstrap import check, reply_notice
from demo import build
from host_files import Lab, NORMAL, message
from turns import transfer
from workers import GROUP, TITLE, verify


def commands(step):
    group = dict(name=GROUP, self="助手", members=["张三"], agent="codex")
    step("roster", roster=dict(contacts=[dict(name=PRIMARY, agent="codex"),
                                         dict(name=SECOND, agent="claude")], groups=[group]))
    expected = []

    def ask(peer, text, fragment):
        row = message(step, "cmd-" + str(len(expected)), peer, "reply", text=text)
        check(row["to"] == peer and fragment in row["text"] and "id" not in row, (text, row))
        expected.append((peer, row["text"]))

    ask(PRIMARY, "/帮助", "/确认")
    ask(SECOND, "/新", "用法")
    ask(PRIMARY, "/列表", "队列")
    ask(PRIMARY, "/状态", "上次答复")
    ask(SECOND, "/停", "清掉了排队的 0 条")
    ask(PRIMARY, "/模型", "现在是")
    ask(SECOND, "/桥", "待发回 6 条")
    ask(PRIMARY, "/文件", "文件")
    pause = message(step, "pause", PRIMARY, "reply", text="/暂停")
    check("已暂停" in pause["text"] and step("status")["notices"] == len(expected), pause)
    step("dispatch-peek", "error")
    message(step, "not-while-paused", SECOND, "drop", text="/列表")
    ask(PRIMARY, "/继续", "已恢复")
    ask(PRIMARY, "/状态 " + GROUP, "群「项目组」")
    ask(PRIMARY, "/停 " + GROUP, "群「项目组」")
    ask(SECOND, "/未知", "没有这个命令")
    ask(PRIMARY, "@codex", "当前目标")
    for i in range(4):
        row = message(step, f"group-{i}", TITLE, "reply", sender="张三", text="@助手 /状态")
        check(row["to"] == GROUP and row["text"].startswith("张三：")
              and ("群里不能用命令" if i < 3 else "说得太快了") in row["text"], row)
        expected.append((GROUP, row["text"]))
    muted = message(step, "muted", TITLE, "drop", sender="张三", text="@助手 /帮助")
    check(muted["reason"] == "rate", muted)
    state = step("status")
    check(state["notices"] == len(expected) and not state["pending"], state)
    return expected


def inspect(snapshot, expected):
    rows = json.loads((snapshot / QUEUE).read_bytes())
    check([(r["to"], r["text"]) for r in rows] == expected, "发送顺序或收件人发生变化")
    check(all(set(r) == {"id", "text", "to"} for r in rows), "原生文字含有额外字段")
    index = json.loads((snapshot / "snapshot.json").read_bytes())["replies"]
    check(len({r["id"] for r in rows}) == len(rows) == len(index), "重复或缺少回执")
    for i, r in enumerate(rows):
        saved = index[r["id"]]
        check(saved["to"] == r["to"], saved)
        if i in (9, 10):
            check(saved["route"]["subject"] == GROUP and saved["subject_slot"] == "g1", saved)
        if i == 7:
            check(saved["route"]["files"], saved)
        if r["to"] == GROUP:
            check(saved["member"] == "张三" and saved["slot"] == "g1", saved)


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="commands-", dir=work) as tmp:
        root = Path(tmp)
        lab, first, snapshot, second = Lab(binary, root), root / "first", root / "bridge", root / "second"
        with lab.session(NORMAL, first) as step:
            expected = commands(step)
        print("1. 两位私聊联系人收到各自的命令答复。暂停期间停止发送，群内禁止使用命令，超频只提醒一次。")
        transfer(lab, "bridge-export", first, snapshot)
        inspect(snapshot, expected)
        transfer(lab, "bridge-import", snapshot, second)
        with lab.session(NORMAL, second) as step:
            check(step("status")["notices"] == len(expected), "迁移后少了待发项")
            head = step("dispatch-peek", "notice")
            verify(step, head, SECOND, False)
        with lab.session(NORMAL, second) as step:
            check(step("dispatch-peek", "notice") == head, "错误会话或重启改变了队首")
            for peer, text in expected:
                wrong = SECOND if peer == PRIMARY else PRIMARY
                reply_notice(step, peer, text, wrong=wrong, title=TITLE if peer == GROUP else peer)
            step("dispatch-peek", "error")
            check(not step("assistant-status")["items"], "只读目录被当成命令执行")
            print("2. 普通目录保留 17 条待发文字。重启后按顺序核对每个收件人，错误会话无法推进。")
            reply = station(step)
        with lab.session(NORMAL, second) as step:
            check(step("dispatch-peek", "outbox") == reply, "重启后自检答复丢失")
            verify(step, reply, PRIMARY, False)
            verify(step, reply, SECOND, True)
            step("dispatch-peek", "error")
            check(not step("status")["pending"], "已完成任务未清空")
        print("3. 乙方在迁移后启动二号站自检。工作区恢复后，只有乙方能确认算力站的实际结果。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-commands-") as tmp:
        folder = Path(tmp).resolve()
        exe = folder / ("station.exe" if os.name == "nt" else "station")
        build(exe)
        count, sessions = exercise(exe, folder)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
