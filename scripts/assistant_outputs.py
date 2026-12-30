"""Reuse a real station ZIP in a separate synthetic workspace output directory."""

import base64
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_mode import FILES, pack
from assistant_multi_get import OTHER, denied, zip_offer
from bootstrap import check, reply_notice
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL, message
from results import delivery


ARCHIVE = "材料归档.zip"
FAULTS = {
    "not-found": ("项目记录.zip", "工作区 out/ 里已经没有这个文件了"),
    "too-big": ("完整材料.zip", "文件太大"),
    "fetch": ("补充材料.zip", "文件通道出错（fetch）"),
}


def claim(step, name):
    item = message(step, "claim-" + name, PEER, "reply", text="/取 " + name)
    check(item["to"] == PEER and item["file"]["status"] == "queued" and item["receipt"]
          and item["attachment"]["name"] == name, "原私聊没有收到对应 ZIP")
    return item["receipt"], base64.b64decode(item["attachment"]["data"], validate=True)


def station_zip(step):
    request, name, text = pack(step)
    offer = step("dispatch-peek", "outbox")
    check(offer["request"] == request and offer["to"] == PEER and offer["downloaded"]
          and offer["file"]["name"] == name and offer["file"]["status"] == "offered"
          and offer["parts"] == ["[claude] " + text, zip_offer(name, offer["file"]["size"])]
          and "attachment" not in offer, offer)
    step("ack", id=offer["id"])
    rid, data = claim(step, name)
    check(len(data) == offer["file"]["size"] and len(data) < 1024, "小型 ZIP 长度异常")
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        check(sorted(archive.namelist()) == sorted(FILES) and all(archive.read(k) == v for k, v in FILES.items()),
              "二号站的 ZIP 内容与原私聊附件不同")
    check(delivery(step, rid, PEER, "ack")["id"] == rid, "站端文件交付确认失败")
    denied(step, "station-repeat", PEER, name)
    return data


def directory(step, action, **fields):
    result = step("workspace-output", output=dict(action=action, **fields))
    check(result["work"] == "ws01" and result["comm"] == "ws02" and "attachment" not in result, result)
    if action == "fault":
        check(result["fault"] == fields.get("fault", ""), result)
    return {item["name"]: item for item in result["items"]}


def scan(step, name, state):
    step("advance", "flushed", seconds=10)
    item = directory(step, "list")[name]
    check(item["state"] == state, (item, state))
    if state in ("pending", "retry"):
        step("dispatch-peek", "error")


def publish(step, name, data):
    # Only the second contact has an active turn. No peer is supplied to put.
    task = message(step, "request-" + name, PEER, "forward", text="请整理这份材料")
    step("act", "completed", id=task["id"], answer="材料已整理好。")
    answer = step("dispatch-peek", "outbox")
    check(answer["request"] == task["id"] and answer["to"] == PEER, answer)
    step("ack", id=answer["id"])
    item = directory(step, "put", name=name, data=base64.b64encode(data).decode("ascii"))[name]
    check(item == dict(name=name, size=len(data), state="pending"), item)
    scan(step, name, "pending")


def notice(step, name, status, reason, text):
    row = step("dispatch-peek", "notice")
    file = row["file"]
    check(row["kind"] == "output" and row["to"] == file["peer"] == PEER and not row["request"]
          and file["name"] == name and file["status"] == status and file["reason"] == reason
          and row["parts"] == [text] and "attachment" not in row and "receipt" not in row, row)
    step("ack", id=row["id"])
    step("dispatch-peek", "error")
    denied(step, "other-" + name, OTHER, name)


def ordinary(step, data):
    step("roster", roster=dict(contacts=[dict(name=OTHER, agent="claude"), dict(name=PEER, agent="codex")]))
    ready = step("bridge-tick", tick=dict(connection=dict(environments=["ws01"], config=dict(outAuto=True))))
    check(ready["state"] == "running" and not ready["why"], ready)
    publish(step, ARCHIVE, data)
    scan(step, ARCHIVE, "offered")
    notice(step, ARCHIVE, "offered", "confirmation", zip_offer(ARCHIVE, len(data)))
    rid, copy = claim(step, ARCHIVE)
    check(copy == data, "普通出件与二号站原 ZIP 不同")
    return rid


def refused(step, name, code, text):
    reply = message(step, "refused-" + code, PEER, "reply", text="/取 " + name)
    file = reply["file"]
    check(reply["to"] == file["peer"] == PEER and file["status"] == "failed" and file["reason"] == code
          and file["name"] == name and not file.get("id")
          and reply["text"] == text and "attachment" not in reply and "receipt" not in reply, reply)
    reply_notice(step, PEER, text)


def fault_case(step, code, data):
    name, why = FAULTS[code]
    directory(step, "fault", fault=code)
    publish(step, name, data)
    if code == "fetch":
        scan(step, name, "retry")
        scan(step, name, "retry")
    scan(step, name, "failed")
    notice(step, name, "failed", code, f"工作区里生成了文件「{name}」，但没取下来（{why}）。稍后发 /取 {name} 再试")
    scan(step, name, "failed")
    step("dispatch-peek", "error")
    refused(step, name, code, f"没取到「{name}」：{why}，稍后再发一次 /取 {name}")
    if code == "fetch":
        directory(step, "fault", fault="stage")
        refused(step, name, "stage", f"文件「{name}」取下来了，但通讯区存不下（磁盘满了？），没有发")
    directory(step, "fault")
    rid, copy = claim(step, name)
    check(copy == data, "故障恢复后 ZIP 内容变了")
    check(delivery(step, rid, PEER, "ack")["id"] == rid, "补取确认失败")
    return rid


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="outputs-", dir=work) as tmp:
        root = Path(tmp)
        lab = Lab(binary, root)
        with lab.session(NORMAL, root / "station") as step:
            data = station_zip(step)
        print("1. 二号站实际打包两份合成附件。原私聊领取后核对每个文件，重复领取站端成果被拒绝。")
        store = root / "directory"
        with lab.session(NORMAL, store) as step:
            first = ordinary(step, data)
        with lab.session(NORMAL, store) as step:
            check(directory(step, "list")[ARCHIVE]["state"] == "queued", "重启丢失待确认文件")
            wrong = delivery(step, first, OTHER, "unconfirmed")
            check(wrong["state"]["reason"] == "wrong-chat", wrong)
            check(delivery(step, first, PEER, "ack")["id"] == first, "原私聊确认失败")
            print("2. 独立工作区用同一 ZIP 发布普通出件。仅活跃的第二联系人得到提示，领取后重启再确认。")
            receipts = [first] + [fault_case(step, code, data) for code in FAULTS]
            check(len(set(receipts)) == len(receipts), "不同文件复用了回执")
            check(not step("runtime-status")["stations"], "发布副本又启动了算力站")
        with lab.session(NORMAL, store) as step:
            step("advance", "flushed", seconds=10)
            step("dispatch-peek", "error")
            rows = directory(step, "list")
            check(set(rows) == {ARCHIVE, *(name for name, _ in FAULTS.values())}
                  and all(r["state"] == "sent" for r in rows.values()), rows)
            for rid in receipts:
                delivery(step, rid, PEER, "error")
            check(not step("runtime-status")["stations"], "普通出件又启动了算力站")
        print("3. 找不到文件和文件过大首次即失败，下载故障第三次终止。暂存失败未误发，恢复后可手动领取。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-outputs-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
