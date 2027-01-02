"""A new private route with text only, across real offline station restarts.

All names, answers and delivery observations are synthetic. The two paths in the
answer are text only. We never create either file, register a compute station,
invoke an assistant or open a WeChat client.
"""

import json
import os
from pathlib import Path
import re
import sys
import tempfile
from types import SimpleNamespace
import urllib.parse

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check, reply_notice
from demo import build
from host_files import EMPTY, Lab, message, panel
from wechat_source_compare import extract
from workers import verify


ANSWER = "整理完成，见 data/transfer/out/报告.txt，再见 transfer/out/说明.pdf 和 transfer/out/说明.pdf"
HINT = "答复里提到了 out/ 里的文件，但文件通道没打开（管理页面里这个通讯区的「文件通道」开关），发不回来"
PEER = "乙方"
COMM = "甲通讯区"


def verify_original_hint():
    """Run the pinned text-only branch with no directory or transfer interface."""
    files = extract("outfiles.py", "wants_files _variants", "_OUT_AT _NAMED",
                    re=re, TypeError=TypeError, urllib=urllib)
    handler = extract("outfiles.py", "answered _mention", "WHY", owner="OutFiles",
                      wants_files=files.wants_files, _NAMED=files._NAMED, _variants=files._variants)
    for text, expected in ((ANSWER, [HINT]), ("见 transfer/out/汇总.csv", [HINT]),
                           ("我把资料放在 out/ 了", []), ("已经完成整理", [])):
        output, queue = [], []
        peer = SimpleNamespace(outbox=SimpleNamespace(put=output.append))
        service = SimpleNamespace(requests=SimpleNamespace(put=queue.append),
                                  client=SimpleNamespace(configured=lambda: False))
        handler.answered(service, peer, text)
        for target, operation, body in queue:
            check(target is peer and operation == "mention" and body == text, "原版提及记录归属不符")
            handler._mention(service, target, body)
        check(output == expected, "通道未配置时的提示与原版不符")


def text_only(item):
    check(not {"file", "attachment", "receipt", "name"}.intersection(item), item)


def route(step, notices):
    status = step("status")
    check(status["work"] == "ws01" and status["comm"] == "ws02" and status["mode"] == "auto"
          and status["linked"] and not status["files"] and not status["pending"]
          and status["notices"] == notices, status)
    runtime = step("runtime-status")
    check(runtime["work"] == "ws01" and runtime["comm"] == "ws02" and runtime["stations"] == []
          and "files" not in runtime and "transfer" not in runtime and "assistant" not in runtime, runtime)


def create_comm(step):
    comm = panel(step, "", dict(name=COMM, role="comm", target="ws01"), 202)
    check(comm["id"] == "ws02" and comm["state"] == "running" and comm["target"] == "ws01"
          and comm["link"]["paired"] and comm["xfer"] == dict(enabled=False, keyed=False), comm)
    route(step, 0)


def fresh(step):
    work = panel(step, "", dict(name="甲工作区"), 202)
    check(work["id"] == "ws01" and work["state"] == "running", work)
    create_comm(step)


def contacts(step, first):
    step("roster", roster=dict(contacts=[dict(name=first), dict(name=PEER)], groups=[]))


def answer(step, mid, peer, wrong=None):
    request = message(step, mid, peer, "forward", text="@codex 确认任务")
    check(request["work"] == "ws01" and request["comm"] == "ws02" and request["position"] == 1, request)
    step("act", "completed", id=request["id"], answer=ANSWER)
    body = step("dispatch-peek", "outbox")
    text_only(body)
    check(body["to"] == peer and body["request"] == request["id"] and body["parts"] == ["[codex] " + ANSWER],
          body)
    # A hint can be queued already. Only the body may be dispatched before its acknowledgement.
    check(step("dispatch-peek", "outbox") == body, "正文尚未确认就被补充提示抢先")
    if wrong:
        verify(step, body, wrong, False)
    verify(step, body, peer, True)
    return body["id"]


def hint(step, peer, previous):
    route(step, 1)
    note = step("dispatch-peek", "notice")
    text_only(note)
    check(note["kind"] == "reply" and note["to"] == peer and note["id"] and note["id"] != previous
          and not note.get("request") and note["parts"] == [HINT], note)
    wire = json.dumps(note, ensure_ascii=False)
    check(all(label not in wire for label in ("报告.txt", "说明.pdf", "transfer/out/")), "补充提示泄露了文件名或路径")
    return note


def empty(step):
    route(step, 0)
    step("dispatch-peek", "error")
    step("workspace-output", "error", output=dict(action="list"))


def private_and_revoke(lab, store):
    with lab.session(EMPTY, store) as step:
        fresh(step)
        contacts(step, "主控")
        body = answer(step, "private", PEER, wrong="主控")
        note = hint(step, PEER, body)
        verify(step, note, "主控", False)
        contacts(step, "另一主控")

    with lab.session(EMPTY, store) as step:
        check(hint(step, PEER, body) == note, "重开后补充提示改变或转给了新主控")
        verify(step, note, "另一主控", False)
        # verify also rejects a second acknowledgement of the same ID.
        verify(step, note, PEER, True)
        empty(step)

    with lab.session(EMPTY, store) as step:
        step("ack", "error", id=note["id"])
        empty(step)
        denied = message(step, "manual", PEER, "reply", text="/取 报告.txt")
        check(denied["reason"] == "not-configured", denied)
        text_only(denied)
        text_only(reply_notice(step, PEER, denied["text"], wrong="另一主控"))
        empty(step)
        body = answer(step, "before-off", PEER)
        withdrawn = hint(step, PEER, body)
        check(withdrawn["id"] != note["id"], "两次提示复用了同一回执")
        # Even an explicit off on a never-enabled route withdraws its pending hint.
        step("file-unlink")

    with lab.session(EMPTY, store) as step:
        step("ack", "error", id=withdrawn["id"])
        empty(step)
        answer(step, "after-off", PEER)
        empty(step)


def reallocate(lab, store):
    with lab.session(EMPTY, store) as step:
        fresh(step)
        body = answer(step, "same-chat-id", "主控")
        old = hint(step, "主控", body)
        panel(step, "/ws02/destroy", dict(name=COMM, deleteHome=True))
        create_comm(step)

    with lab.session(EMPTY, store) as step:
        step("ack", "error", id=old["id"])
        empty(step)
        # The same area number, contact, message ID and answer now belong to a new allocation.
        body = answer(step, "same-chat-id", "主控")
        new = hint(step, "主控", body)
        check(new["id"] != old["id"], "同号重建复用了旧提示回执")
        step("ack", "error", id=old["id"])
        check(step("dispatch-peek", "notice") == new, "旧确认推进了新配属的提示")
        verify(step, new, "主控", True)
        empty(step)


def exercise(binary, work):
    verify_original_hint()
    lab = Lab(binary, work)
    private_and_revoke(lab, work / "原私聊")
    reallocate(lab, work / "同号重建")
    print("未开通文件通道时，确认正文后原私聊只收到一次无文件名提示。撤权和同号重建均作废旧提示，未投递附件或算力任务。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-missing-channel-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        count, sessions = exercise(station, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
