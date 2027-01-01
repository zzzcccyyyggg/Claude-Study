"""Keep one undelivered missing-file reply across station restarts."""

import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check
from chunks import PEER, station
from demo import build
from host_files import message
from wechat_failure_compare import fail

NAME = "整理结果.txt"


def pending(step):
    request = message(step, "missing-result", PEER, "forward", text="@codex 整理结果")
    step("act", "completed", id=request["id"], answer="已整理 data/transfer/out/" + NAME)
    body = step("dispatch-peek", "outbox")
    check(body["to"] == PEER and body["request"] == request["id"], "答复归属错误")
    step("ack", id=body["id"])
    note = step("dispatch-peek", "notice")
    file = note["file"]
    check(note["kind"] == "output" and note["to"] == file["peer"] == PEER
          and file["name"] == NAME and file["reason"] == "not-found" and file["status"] == "drop"
          and len(note["parts"]) == 1 and NAME in note["parts"][0] and "attachment" not in note,
          "缺件判断或收件人错误")
    fail(step, note["id"], False)
    step("unsent", "error", id=note["id"])
    check(not step("archive-list", mode="unsent")["entries"], "首次失败提前存档")
    return note


def archived(step, note):
    item, = step("archive-list", mode="unsent")["entries"]
    check(item["id"] == note["id"] and item["index"] == 0, "未投递存档归属错误")
    saved = step("unsent", id=note["id"])
    check(saved["to"] == PEER and saved["text"] == note["parts"][0]
          and step("archive-read", id=item["name"])["text"] == saved["text"], "缺件原文不一致")
    return item


def exercise(binary, root):
    state = root / "会话"
    with station(binary, root, state) as step:
        note = pending(step)
        count = step.count
    with station(binary, root, state) as step:
        fail(step, note["id"], True)
        item = archived(step, note)
        step("file-unlink")
        step("unsent", "error", id=note["id"])
        step("archive-read", "error", id=item["name"])
        step("dispatch-peek", "error")
        check(not step("archive-list", mode="unsent")["entries"], "撤销文件授权后仍可见")
        count += step.count
    with station(binary, root, state) as step:
        step("file-link")
        check(archived(step, note) == item, "恢复后未投递存档变化")
        warning = step("dispatch-peek", "notice")
        text, = warning["parts"]
        check(warning["to"] == PEER and "unsent/" + item["name"] in text
              and NAME not in text and "attachment" not in warning, "失败提示带有正文或收件人不符")
        fail(step, warning["id"], False)
        count += step.count
    with station(binary, root, state) as step:
        fail(step, warning["id"], True)
        step("dispatch-peek", "error")
        step("unsent", "error", id=warning["id"])
        check(archived(step, note) == item, "失败提示被再次归档")
        step("roster", roster=dict(contacts=[dict(name="接班人")]))
        count += step.count
    with station(binary, root, state) as step:
        step("unsent", "error", id=note["id"])
        step("archive-read", "error", id=item["name"])
        check(not step("archive-list", mode="unsent")["entries"], "替换联系人继承旧存档")
        count += step.count
    print("缺件消息第二次发送失败后只保存一份原文。撤销文件授权、替换联系人后均不可读取。")
    return count, 5


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-missing-output-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个会话，临时目录已清理。")
