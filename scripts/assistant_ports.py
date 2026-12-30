"""Change the workspace port with a private ZIP answer and then a receipt pending."""

import base64
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_components import WORK, XFER, admin, unavailable
from assistant_mode import COMM, FILES, pack
from assistant_multi_get import OTHER, denied, idle, zip_offer
from bootstrap import check, reply_notice
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL, message
from results import delivery


def change(step, body, port):
    result = step("panel-api", api=dict(method="POST", path="/api/workspaces/ws01/port", body=body))
    if port is None:
        check(not result["ok"] and result["status"] == 400 and result["code"] == "BAD_REQUEST"
              and result["completed"] == 0 and "data" not in result, result)
        return
    check(result["ok"] and result["status"] == 200 and result["completed"] == 1, result)
    row = result["data"]
    check(row["id"] == WORK and row["port"] == port and row["state"] == "running", row)


def route(step, port, paired, pending):
    work = admin(step, "status", WORK)
    comm = admin(step, "status", COMM)
    check(work["port"] == port and work["state"] == "running" and work["components"]["files"], work)
    check(comm["port"] == 6769 and comm["state"] == "running" and comm["target"] == WORK
          and comm["link"] == dict(enabled=True, paired=paired) and comm["xfer"] == XFER, comm)
    status = step("status")
    check(status["work"] == WORK and status["comm"] == COMM and status["files"]
          and status["linked"] is paired and status["pending"] == pending, status)


def interrupt(step, store, legacy=False):
    key, name, text = pack(step)
    offer = step("dispatch-peek", "outbox")
    check(offer["request"] == key and offer["to"] == PEER and offer["downloaded"]
          and offer["file"]["name"] == name and offer["file"]["status"] == "offered"
          and offer["parts"] == ["[claude] " + text, zip_offer(name, offer["file"]["size"], legacy)]
          and "attachment" not in offer, offer)
    route(step, 6768, True, 1)
    history = store / "session.json"
    before = history.read_bytes()
    change(step, dict(port=7768), None)
    check(history.read_bytes() == before, "拒绝组外端口后会话记录改变")
    check(step("dispatch-peek", "outbox") == offer, "无效请求改变了答复")
    change(step, {}, 6770)
    route(step, 6770, False, 1)
    step("dispatch-peek", "error")
    step("ack", "error", id=offer["id"])
    unavailable(step, "unpaired", name)
    return offer


def recover(step, offer):
    route(step, 6770, False, 1)
    scan = step("pair-status", id=COMM)
    check(scan["enabled"] and not scan["paired"] and scan["scan_ms"] == 60000, scan)
    step("advance", "flushed", seconds=59)
    scan = step("pair-status", id=COMM)
    check(not scan["paired"] and not scan["heal_attempts"] and scan["scan_ms"] == 1000, scan)
    step("dispatch-peek", "error")
    step("advance", "flushed", seconds=1)
    scan = step("pair-status", id=COMM)
    check(scan["paired"] and scan["heal_attempts"] == 1 and scan["last"] == "ok", scan)
    route(step, 6770, True, 1)
    check(step("dispatch-peek", "outbox") == offer, "补配后的答复、请求或领取提示改变")
    check(step("ack", id=offer["id"])["id"] == offer["id"], "答复确认编号不符")
    step("ack", "error", id=offer["id"])
    name = offer["file"]["name"]
    denied(step, "other", OTHER, name)
    reply = message(step, "take", PEER, "reply", text="/取 " + name)
    check(reply["to"] == PEER and reply["file"]["status"] == "queued"
          and reply["attachment"]["name"] == name, "原私聊没有收到对应 ZIP")
    data = base64.b64decode(reply["attachment"]["data"], validate=True)
    check(len(data) == offer["file"]["size"], "文件长度不符")
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        check(sorted(archive.namelist()) == sorted(FILES) and all(archive.read(k) == v for k, v in FILES.items()),
              "领取的 ZIP 与原私聊附件不符")
    return reply["receipt"]


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="ports-", dir=work) as tmp:
        root = Path(tmp)
        store = root / "session"
        lab = Lab(binary, root)
        with lab.session(NORMAL, store) as step:
            offer = interrupt(step, store)
        name = offer["file"]["name"]
        print("1. 二号站打包后拒绝组外端口。工作区自动从 6768 换到 6770，原配对失效，文件授权保留。")
        with lab.session(NORMAL, store) as step:
            rid = recover(step, offer)
            idle(step)
            change(step, dict(port="6775"), 6775)
            route(step, 6775, False, 0)
            delivery(step, rid, PEER, "error")
            paired = admin(step, "orcalink", "pair", COMM)
            check(paired["link"]["paired"] and paired["xfer"] == XFER, paired)
        print("2. 重启后巡检补配，原私聊领取并逐件核对 ZIP。手动换到 6775 后回执暂停，显式配对成功。")
        with lab.session(NORMAL, store) as step:
            route(step, 6775, True, 0)
            idle(step)
            wrong = delivery(step, rid, OTHER, "unconfirmed")
            check(wrong["state"]["reason"] == "wrong-chat", wrong)
            check(delivery(step, rid, PEER, "ack")["id"] == rid, "原文件回执确认失败")
        with lab.session(NORMAL, store) as step:
            idle(step)
            delivery(step, rid, PEER, "error")
            denied(step, "repeat", PEER, name)
            history = message(step, "history", PEER, "reply", text="/文件")["text"]
            reply_notice(step, PEER, history)
            check(history.count("已发出") == 1 and "发「" + name + "」已发出" in history, history)
        print("3. 原私聊确认一次。再次重启后无重复任务、答复或领取。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-ports-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
