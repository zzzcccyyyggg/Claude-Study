"""Check an explicit private ZIP retry after synthetic delivery failures."""

import base64
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_mode import FILES, pack
from assistant_multi_get import OTHER, denied
from assistant_outputs import claim
from assistant_pending import pending
from bootstrap import check, reply_notice
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL, message
from results import delivery


def packed(step):
    request, name, text = pack(step)
    item = step("dispatch-peek", "outbox")
    check(item["request"] == request and item["to"] == PEER and item["downloaded"]
          and item["file"]["name"] == name and item["file"]["status"] == "offered"
          and text in "".join(item["parts"]) and item["parts"][-1].endswith("/取 " + name)
          and "attachment" not in item, item)
    step("ack", id=item["id"])
    first, data = claim(step, name)
    check(len(data) == item["file"]["size"], "领取长度与二号站的成果不符")
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        check(sorted(archive.namelist()) == sorted(FILES) and
              all(archive.read(k) == v for k, v in FILES.items()), "ZIP 内文件和原始字节不一致")
    denied(step, "already-queued", PEER, name)
    pending(step, "领取中", 1)
    return name, first, data


def observe(step, receipt, reason, expected):
    # A clear input box alone cannot prove that a new bubble appeared.
    view = dict(title=OTHER if reason == "switch" else PEER,
                checks=[dict(cleared=True, changed=reason != "unsure")])
    row = step("drain", "drained", id=receipt, delivery=[view])
    if expected == "wait":
        check(row["id"] == receipt and row["status"] == "wait" and row["reason"] == "paced"
              and row["delay_ms"] == 1500 and not row["done"], row)
        return
    check(row["id"] == receipt and row["index"] == 0 and row["reason"] == reason
          and row["status"] == expected and row["done"] == (expected != "retry"), row)


def issue(step, name, state):
    notice = step("dispatch-peek", "notice")
    description = ("没能发到微信（切不到这个对话）。稍后发 /取 " + name + " 再试" if state == "failed"
                   else "不确定发出去没有（微信界面没确认）。没收到的话发 /取 " + name)
    check(notice["kind"] == "delivery-issue" and notice["to"] == PEER
          and notice["parts"] == [f"文件「{name}」" + description]
          and "attachment" not in notice and "receipt" not in notice, notice)
    step("ack", id=notice["id"])
    step("dispatch-peek", "error")


def retry(step, name, first, data):
    delivery(step, first, PEER, "error")
    denied(step, "wrong-person", OTHER, name)
    pending(step, "等待手动补取", 0)
    reply = message(step, "retry", PEER, "reply", text="/取 " + name)
    check(reply["to"] == PEER and reply["file"]["status"] == "queued" and reply.get("receipt")
          and reply["receipt"] != first and reply["attachment"]["name"] == name
          and base64.b64decode(reply["attachment"]["data"], validate=True) == data,
          "原联系人未取得相同 ZIP 或复用了旧回执")
    second = reply["receipt"]
    delivery(step, first, PEER, "error")
    wrong = delivery(step, second, OTHER, "unconfirmed")
    check(wrong["state"]["reason"] == "wrong-chat", wrong)
    denied(step, "retry-queued", PEER, name)
    pending(step, "补取中", 1)
    return second


def finish(step, name, first, second, state):
    delivery(step, first, PEER, "error")
    delivery(step, second, PEER, "error")
    denied(step, "after-success", PEER, name)
    pending(step, "已确认", 0)
    log = message(step, "journal", PEER, "reply", text="/文件")["text"]
    key = f"发「{name}」"
    check(log.count(key + "已发出") == 1 and log.count(key + "排着发") == 2
          and log.count(key + ("没发出去" if state == "failed" else "不确定发出去没有")) == 1, log)
    reply_notice(step, PEER, log)
    step("dispatch-peek", "error")
    check(not step("runtime-status")["stations"] and not step("assistant-status", mode="collect")["items"],
          "重启后再次派单或重开算力站")


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="claim-retry-", dir=work) as tmp:
        root = Path(tmp)
        lab = Lab(binary, root)
        for state in ("failed", "unsure"):
            store = root / state
            with lab.session(NORMAL, store) as step:
                name, first, data = packed(step)
                if state == "failed":
                    observe(step, first, "switch", "retry")
                    step("dispatch-peek", "error")
            with lab.session(NORMAL, store) as step:
                observe(step, first, "switch" if state == "failed" else "unsure", state)
            with lab.session(NORMAL, store) as step:
                issue(step, name, state)
                second = retry(step, name, first, data)
            with lab.session(NORMAL, store) as step:
                check(not step("runtime-status")["stations"], "补取重启了算力站")
                if state == "unsure":
                    observe(step, second, "sent", "wait")
                    check(not step("advance", "flushed", seconds=2)["items"], "等待期间自动重发了附件")
                observe(step, second, "sent", "sent")
            with lab.session(NORMAL, store) as step:
                finish(step, name, first, second, state)
            event = "两次切错会话" if state == "failed" else "输入框清空但消息区未变化"
            print(f"{1 if state == 'failed' else 2}. {event}后，原私聊手动补取二号站 ZIP，字节一致，重启后仅确认一次。")
        store = root / "expired"
        with lab.session(NORMAL, store) as step:
            name, first, _ = packed(step)
            observe(step, first, "unsure", "unsure")
            issue(step, name, "unsure")
            step("advance", "advanced", mode="offline", days=1)
        with lab.session(NORMAL, store) as step:
            delivery(step, first, PEER, "error")
            denied(step, "expired", PEER, name)
            step("dispatch-peek", "error")
        print("3. 离线一天后补取资格已过期，旧回执和文件名都不能再次使用。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-claim-retry-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个会话进程，临时目录已清理。")
