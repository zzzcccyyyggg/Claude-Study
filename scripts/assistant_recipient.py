"""Recover a legacy outbox, then deliver a real local station result to the second peer."""

from contextlib import redirect_stdout
import io
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_replies import evidence
from bootstrap import check
from bridge_files import tree
from demo import build
from host_files import Lab, NORMAL, message
from turns import transfer
from workers import verify


PRIMARY, SECOND = "主控", "乙方"
LEGACY = "没有收件人的旧答复"
ADDRESSED = "第二位联系人的交接通知"
QUEUE = ".wxbridge/sendq.json"


def legacy(folder, names):
    roster = dict(contacts=[dict(name=name, agent="claude" if name == SECOND else "codex") for name in names])
    rows = [dict(id="old", text=LEGACY)]
    if len(names) == 2:
        rows.append(dict(id="known", text=ADDRESSED, to=SECOND))
    for path, body in [("control/contacts.json", roster), (QUEUE, rows)]:
        dest = folder / path
        dest.parent.mkdir(parents=True, exist_ok=True)
        dest.write_bytes(json.dumps(body, ensure_ascii=False).encode("utf8"))


def check_queue(step, peer, text):
    item = step("dispatch-peek", "notice")
    check(item["to"] == peer and item["parts"] == [text] and not item.get("request"), item)
    return item


def station(step):
    check(step("station-mode", mode="multi")["slot"] == 1, "站点选择异常")
    turn = message(step, "inspect", SECOND, "forward", text="@claude 请在二号站做自检")
    check(turn["peer"] == SECOND and turn["work"] == "ws01" and turn["comm"] == "ws02"
          and turn["agent"] == "claude" and turn["thread"] == "ext-claude-2", turn)
    key = step("assistant", id=turn["id"], assistant={})
    owner, = step("assistant-status", mode="collect")["items"]
    check(key["next"] == "wait" and key["steps"].count("send") == 1 and owner["can_compute"]
          and owner["id"] == turn["id"] and owner["handle"] == key["handle"] and owner["origin"], owner)
    args = dict(argv=["pc", "--站", "2", "run", "自检"], thread=key["thread"], handle=key["handle"])
    # A plain directory import binds new turns to this particular import.
    step("assistant-pc", "error", id=key["id"], pc=args)
    check(not step("runtime-status")["stations"], "缺少来源的请求启动了站端")
    job = step("assistant-pc", "completed", id=key["id"], pc=dict(args, origin=owner["origin"]))
    check(job["slot"] == 2 and job["task"] == "自检" and job["result"]
          and job["requests"][0] == "run" and set(job["requests"][1:]) <= {"wait"}, job)
    done = step("assistant", id=key["id"], assistant=dict(use_result=True))
    check(done["next"] == "completed" and done["steps"] == ["wait", "after"], done)
    reply = step("dispatch-peek", "outbox")
    check(reply["to"] == SECOND and reply["request"] == key["id"]
          and reply["parts"] == ["[claude] " + job["result"]], reply)
    return reply


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="unaddressed-", dir=work) as tmp:
        root = Path(tmp)
        lab = Lab(binary, root)
        single, one = root / "single", root / "one"
        legacy(single, [PRIMARY])
        check(transfer(lab, "bridge-import", single, one) == 2, "单私聊导入缺文件")
        with lab.session(NORMAL, one) as step:
            item = check_queue(step, PRIMARY, LEGACY)
            verify(step, item, PRIMARY, True)
            step("dispatch-peek", "error")
        print("1. 旧目录只有一位私聊联系人时，没有写明收件人的普通答复仍可由该人确认。")

        multi, store = root / "multi", root / "store"
        legacy(multi, [PRIMARY, SECOND])
        source = tree(multi)
        check(transfer(lab, "bridge-import", multi, store) == 2 and tree(multi) == source, "导入改写了旧目录")
        with lab.session(NORMAL, store) as step:
            check(step("status")["notices"] == 1, "旧答复被错误地分配给主控")
            item = check_queue(step, SECOND, ADDRESSED)
            wrong = step("verify-delivery", "unconfirmed", id=item["id"], delivery=evidence(PRIMARY, ADDRESSED))
            check(wrong["state"]["reason"] == "wrong-chat", wrong)
        snapshot = root / "clean"
        transfer(lab, "bridge-export", store, snapshot)
        queued, = json.loads((snapshot / QUEUE).read_bytes())
        check(queued["id"] == "known" and queued["to"] == SECOND and queued["text"] == ADDRESSED,
              "导出时丢失已指明对象的通知或重新排入旧答复")
        print("2. 双私聊导入时跳过收件人不明的答复。主控不能确认乙方通知，重新导出仅保留乙方这一条。")

        with lab.session(NORMAL, store) as step:
            check(check_queue(step, SECOND, ADDRESSED) == item, "重启改变了队首")
            verify(step, item, SECOND, True)
            step("dispatch-peek", "error")
            reply = station(step)
        with lab.session(NORMAL, store) as step:
            check(step("dispatch-peek", "outbox") == reply, "重启改变了站端答复")
            verify(step, reply, PRIMARY, False)
            verify(step, reply, SECOND, True)
            step("dispatch-peek", "error")
            check(not step("runtime-status")["stations"] and not step("assistant-status")["items"],
                  "重新打开会话后出现重复任务")
        print("3. 乙方收到二号站实际自检结果。重启后主控仍无法代收，乙方确认后队列清空。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-recipient-") as tmp:
        folder = Path(tmp).resolve()
        exe = folder / ("station.exe" if os.name == "nt" else "station")
        with redirect_stdout(io.StringIO()):
            build(exe)
        count, sessions = exercise(exe, folder)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
