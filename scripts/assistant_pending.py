"""Count remaining private reply parts, output prompts and open receipts offline."""

import base64
from contextlib import redirect_stdout
import hashlib
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_multi_get import OTHER, denied
from assistant_partial import begin
from assistant_replies import evidence
from bootstrap import check, reply_notice
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL, message
from native_targets import FILES
from results import delivery


SHORT = "清单已登记。"


def pending(step, tag, count, queued=None):
    # The status is sampled before this query's own reply joins the queue.
    if queued is not None:
        count += len(queued)
    reply = message(step, "pending-" + tag, PEER, "reply", text="/桥")
    text = reply["text"]
    check(reply["command"] == "bridge" and reply["to"] == PEER
          and f"待发回 {count} 条" in text and "codex 0" in text and "claude 0" in text,
          f"{tag} 应有 {count} 条待发项，实际为 {text}")
    check("packed-" not in text and SHORT not in text and "领取说明" not in text, "桥状态含有答复详情")
    if queued is None:
        reply_notice(step, PEER, text)
    else:
        queued.append(text)


def send_part(step, item, index, part, *, done=False, wait=False):
    event = dict(id=item["id"], index=index, delivery=evidence(PEER, part))
    reply = step("drain", "drained", **event)
    check(reply["status"] == ("wait" if wait else "sent") and reply["index"] == index
          and reply["done"] is done and reply["id"] == item["id"], "答复段落确认错误")
    if not wait:
        step("drain", "error", **event)


def second_answer(step):
    task = message(step, "short-answer", PEER, "forward", text="@claude 请登记清单")
    check(task["agent"] == "claude" and task["thread"] == "ext-claude", "第二条请求复用了打包线程")
    sent = step("assistant", id=task["id"], assistant={})
    check(sent["next"] == "wait" and sent["steps"].count("send") == 1, "短答请求未独立提交")
    done = step("assistant", id=task["id"], assistant=dict(answer=SHORT))
    check(done["next"] == "completed" and done["steps"] == ["wait", "after"], "短答未完成")
    return task["id"]


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="pending-", dir=work) as tmp:
        root = Path(tmp)
        lab, store = Lab(binary, root), root / "store"
        queued = []
        with lab.session(NORMAL, store) as step:
            # Station 2 packs two inbox files. begin confirms the first of
            # three paragraphs and leaves the single-use ZIP prompt last.
            got, remaining = begin(step, store)
            pending(step, "首段确认", 3, queued)
            item = step("dispatch-peek", "outbox")
            check(item["index"] == 1 and item["parts"] == remaining and item["to"] == PEER,
                  "首段确认后剩余内容不符")
            send_part(step, item, 1, remaining[0], wait=True)
            pending(step, "发送间隔", 3, queued)
            short_id = second_answer(step)
            step("advance", "flushed", seconds=3)
            pending(step, "短答加入", 4, queued)
            send_part(step, item, 1, remaining[0])
            pending(step, "第二段确认", 3, queued)
        print("1. 二号站完成打包。首段确认后剩 3 条，两次 /桥 回条和短答入队后共 6 条，等待发送不扣数。")

        with lab.session(NORMAL, store) as step:
            pending(step, "重启续发", 3, queued)
            for index, text in enumerate(remaining[1:], 2):
                step("advance", "flushed", seconds=2)
                row = step("dispatch-peek", "outbox")
                check(row["id"] == item["id"] and row["index"] == index and row["to"] == PEER
                      and row["parts"] == remaining[index - 1:], "重启后续发顺序改变")
                send_part(step, row, index, text, done=index == 3)
                pending(step, "末段确认" if index == 2 else "提示确认", 4 - index, queued)
            reply_notice(step, PEER, queued.pop(0), wrong=OTHER)
            reply_notice(step, PEER, queued.pop(0))
            step("advance", "flushed", seconds=2)
            row = step("dispatch-peek", "outbox")
            check(row["request"] == short_id and row["to"] == PEER and row["parts"] == ["[claude] " + SHORT]
                  and "attachment" not in row and "file" not in row, "独立短答混入打包结果")
            send_part(step, row, 0, row["parts"][0], done=True)
            for text in queued:
                reply_notice(step, PEER, text)
            pending(step, "等待领取", 0)
            denied(step, "other", OTHER, got["name"])
            pending(step, "他人拒领", 0)
            claim = message(step, "take", PEER, "reply", text="/取 " + got["name"])
            data = base64.b64decode(claim["attachment"]["data"], validate=True)
            check(claim["to"] == PEER and claim["attachment"]["name"] == got["name"]
                  and len(data) == got["size"] and hashlib.sha256(data).hexdigest() == got["sha256"],
                  "领取文件与站端回执不符")
            with zipfile.ZipFile(io.BytesIO(data)) as archive:
                check(sorted(archive.namelist()) == sorted(FILES)
                      and all(archive.read(name) == raw for name, raw in FILES.items()), "压缩包成员不符")
            receipt = claim["receipt"]
            pending(step, "待确认文件", 1)
        print("2. 重启后末段、领取提示、/桥 回条和短答按序确认，待发归零。原私聊领取 ZIP 后新增 1 条待确认文件。")

        with lab.session(NORMAL, store) as step:
            pending(step, "重启保留回执", 1)
            check(delivery(step, receipt, OTHER, "unconfirmed")["state"]["reason"] == "wrong-chat",
                  "其他联系人确认了文件")
            pending(step, "错误联系人", 1)
            delivery(step, receipt, PEER, "ack")
            delivery(step, receipt, PEER, "error")
            denied(step, "repeat", PEER, got["name"])
            pending(step, "回执核销", 0)
            step("dispatch-peek", "error")
            check(not step("runtime-status")["stations"] and not step("assistant-status", mode="collect")["items"],
                  "冷启动重新派单或重开算力站")
        print("3. 再次重启仍保留文件回执。错误联系人无法确认，原私聊确认后清零，重复确认和领取均被拒绝。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-pending-") as tmp:
        folder = Path(tmp).resolve()
        exe = folder / ("station.exe" if os.name == "nt" else "station")
        with redirect_stdout(io.StringIO()):
            build(exe)
        exercise(exe, folder)
