"""Reboot with a full group queue and a private station reply waiting to go out."""

from contextlib import redirect_stdout
import io
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_components import admin
from assistant_desktop import ROWS
from assistant_pc import pc
from assistant_replies import evidence
from bootstrap import check, reply_notice
from bridge_files import tree
from turns import transfer
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL, message
from workers import GROUP, TITLE, verify


MEMBERS = ["张三", "李四"]
REFUSAL = "李四：排满了（已经有 5 条在排队），这条没收，等前面的处理完再发"
ANSWER = "二号站自检完成。"


def stations(step):
    rows = admin(step, "compute", "status", "ws01")["stations"]
    check([r["slot"] for r in rows] == [1, 2, 3] and rows[1]["online"]
          and rows[2]["paired"] and not rows[2]["online"], rows)
    check("lastOnline" not in rows[2] and "last_xfer" not in rows[2], "新三号站继承了配对前的传输记录")


def pair(step):
    old = dict(kind="put", bytes=123, ms=3, at="2023-11-14T22:13:20Z")
    sample = dict(id="ws01", slot=3, body=dict(online=True, last_xfer=old))
    poll = step("admin", admin=dict(argv=["fw-compat"], payload=dict(computeSeen=[sample])))
    check(poll["ok"], poll)
    step("stations", id="ws01", mode="multi", stations=[*ROWS, dict(slot=3, label="三号", online=False)])
    stations(step)


def fill(step):
    ids = []
    for i in range(6):
        text = f"@助手 核对第{i + 1}份表格"
        result = message(step, f"group-{i}", TITLE, "forward" if i < 5 else "reply",
                         sender=MEMBERS[i % 2], text=text)
        if i < 5:
            check(result["agent"] == "codex" and result["peer"] == GROUP
                  and result["position"] == i + 1 and result["thread"] == "ext-codex-g1", result)
            ids.append(result["id"])
            if not i:
                first = step("dispatch-peek", "notice")
                check(first["request"] == ids[0] and first["kind"] == "ack" and first["to"] == GROUP, first)
                step("ack", id=first["id"])
        else:
            check(result["reason"] == "queue_full" and result["to"] == GROUP and "id" not in result
                  and result["text"] == REFUSAL, result)
    return ids


def pending(step, tag, n, ids):
    state = message(step, "status-" + tag, PEER, "reply", text="/桥")
    check(state["command"] == "bridge" and state["to"] == PEER
          and f"待发回 {n} 条" in state["text"] and REFUSAL not in state["text"], state)
    items = step("assistant-status")["items"]
    check(len(items) == 5 and {r["id"] for r in items} == set(ids)
          and all(r["thread"] == "ext-codex-g1" for r in items), "群队列申请缺失或多出任务")
    return state["text"]


def private(step):
    task = message(step, "private", PEER, "forward", text="@claude 请在二号站做自检")
    check(task["work"] == "ws01" and task["comm"] == "ws02"
          and task["thread"] == "ext-claude" and task["position"] == 1, task)
    key = step("assistant", id=task["id"], assistant={})
    check(key["next"] == "wait" and key["can_compute"] and key["steps"].count("send") == 1, key)
    result = pc(step, key, ["pc", "--站", "2", "run", "自检"], "completed")
    check(result["task"] == "自检" and result["slot"] == 2 and result["result"]
          and result["requests"][0] == "run" and set(result["requests"][1:]) <= {"wait"}, result)
    done = step("assistant", id=task["id"], assistant=dict(answer=ANSWER))
    check(done["next"] == "completed" and done["steps"] == ["wait", "after"], done)


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="refusal-", dir=work) as tmp:
        root = Path(tmp)
        lab, store = Lab(binary, root), root / "store"
        with lab.session(NORMAL, store) as step:
            group = dict(name=GROUP, self="助手", members=MEMBERS, agent="codex")
            step("roster", roster=dict(contacts=[dict(name=PEER, agent="codex")], groups=[group]))
            step("bridge-tick", tick={})
            pair(step)
            ids = fill(step)
            first = pending(step, "full", 1, ids)
            private(step)
            second = pending(step, "done", 3, ids)
            note = step("dispatch-peek", "notice")
            check(note["kind"] == "queue-full" and not note.get("request") and note["to"] == GROUP
                  and note["parts"] == [REFUSAL], note)
        print("1. 三号站重新配对后无旧记录。群内第六条被拒收，私聊助手仍能在二号站完成自检。")

        with lab.session(NORMAL, store) as step:
            stations(step)
            check(step("dispatch-peek", "notice") == note, "重启后群拒收提示顺序改变")
            wrong = step("verify-delivery", "unconfirmed", id=note["id"], delivery=evidence(PEER, REFUSAL))
            check(wrong["state"]["reason"] == "wrong-chat" and step("dispatch-peek", "notice") == note,
                  "私聊误确认了群提示")
            third = pending(step, "wrong", 4, ids)
        folder, moved = root / "host", root / "moved"
        before = tree(store)
        count = transfer(lab, "host-export", store, folder)
        files = tree(folder)
        check(tree(store) == before and len(files) == count and "study/session.bin" not in files,
              "导出修改了原会话或混入历史")
        refusal, before_answer, answer, after_answer, after_wrong = json.loads(files["home/ws02/.wxbridge/sendq.json"])
        check(refusal == dict(id=note["id"], to=GROUP, text=REFUSAL)
              and answer["to"] == PEER and answer["text"] == "[claude] " + ANSWER,
              "普通待发目录丢失顺序或泄漏了内部字段")
        replies = (before_answer, after_answer, after_wrong)
        check(all(row == dict(id=row["id"], to=PEER, text=text)
                  for row, text in zip(replies, (first, second, third), strict=True)), "桥状态回条顺序或归属改变")
        index = json.loads(files["study/bridges/ws02.json"])
        check(len(index["replies"]) == 3 and set(index["replies"]) == {r["id"] for r in replies},
              "三份桥状态回条未独立登记")
        check(transfer(lab, "host-import", folder, moved) == count and tree(folder) == files, "导入改变了原目录")
        print("2. 重启后，私聊无法确认群消息。普通整机目录按顺序保留群提示、三份 /桥 回条和自检答复。")

        # A plain host migration allocates new delivery IDs. Only use the
        # current queue head for verification, including after another boot.
        with lab.session(NORMAL, moved) as step:
            stations(step)
            note = step("dispatch-peek", "notice")
            check(note["kind"] == "queue-full" and note["to"] == GROUP
                  and not note.get("request") and note["parts"] == [REFUSAL], note)
            verify(step, note, TITLE, True)
            reply_notice(step, PEER, first, wrong=TITLE)
            fourth = pending(step, "group", 3, ids)
            reply = step("dispatch-peek", "notice")
            check(reply["kind"] == "answer" and reply["to"] == PEER and reply["parts"] == ["[claude] " + ANSWER], reply)
        with lab.session(NORMAL, moved) as step:
            step("ack", "error", id=note["id"])
            check(step("dispatch-peek", "notice") == reply, "群回执重复出现或私聊答复丢失")
            verify(step, reply, PEER, True)
            for text in (second, third, fourth):
                reply_notice(step, PEER, text)
            reply_notice(step, PEER, pending(step, "empty", 0, ids))
            step("dispatch-peek", "error")
            check(not step("runtime-status")["stations"], "重启重新派发了自检")
        print("3. 再次重启后原私聊确认自检答复，待发归零。原群只有五条业务请求，未重派自检。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-refusal-") as tmp:
        folder = Path(tmp).resolve()
        exe = folder / ("station.exe" if os.name == "nt" else "station")
        with redirect_stdout(io.StringIO()):
            build(exe)
        exercise(exe, folder)
