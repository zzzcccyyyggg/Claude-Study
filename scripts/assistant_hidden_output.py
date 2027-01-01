"""Follow a station CSV mentioned only in the assistant's process output."""

import base64
import hashlib
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_multi_get import OTHER, denied
from assistant_outputs import directory
from assistant_tables import run, setup, take_csv
from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, INDEX, Lab, NORMAL, message
from staged_files import evidence
from turns import transfer


NAME = "明细复核.csv"
SHOWN = "明细已复核。"
HIDDEN = "Saved to: file:///data/transfer/out/" + NAME


def attachment(step, data):
    note = step("dispatch-peek", "notice")
    file = note["file"]
    check(note["to"] == file["peer"] == PEER and not note["parts"] and note["kind"] == "output"
          and file["status"] == "queued" and file["name"] == note["attachment"]["name"] == NAME
          and file["size"] == len(data)
          and base64.b64decode(note["attachment"]["data"], validate=True) == data,
          "待发附件、收件人或字节与二号站结果不符")
    return note


def prepare(step):
    setup(step)
    query = run(step, "codex", "表格查询", "请列出明细", "查询.csv", query=True)
    _, data = take_csv(step, query)
    check(data.decode("utf-8-sig").splitlines() == ["item,qty", "hat,2", "cup,3", "hat,1"],
          "二号站返回的表格有误")

    # Model a separate assistant turn that saves the reviewed copy. The
    # reference below selects a known file. It is never opened as a URI.
    task = message(step, "audit-output", PEER, "forward", text="请复核刚才的明细，再交一份副本")
    placed = directory(step, "put", name=NAME, data=base64.b64encode(data).decode("ascii"))
    check(placed[NAME] == dict(name=NAME, size=len(data), state="pending"), "复核副本未登记")
    step("act", "completed", id=task["id"], answer=SHOWN + "\n" + HIDDEN)
    body = step("dispatch-peek", "outbox")
    check(body["request"] == task["id"] and body["to"] == PEER and body["parts"] == ["[codex] " + SHOWN]
          and "attachment" not in body, "正文泄漏过程行或提前附带出件")
    step("ack", id=body["id"])
    check(attachment(step, data)["request"] == task["id"], "出件丢失对应回合")
    return data


def migrate(lab, root, source, target, data):
    host = root / "plain"
    before = tree(source)
    count = transfer(lab, "host-export", source, host)
    files = tree(host)
    check(count == len(files) and before == tree(source) and HISTORY not in files,
          "普通导出改写源记录、依赖历史或漏文件")
    index = json.loads(files[INDEX])
    check(not index.get("with_history") and not index.get("replay_only")
          and index["sha256"] == {k: hashlib.sha256(v).hexdigest() for k, v in files.items() if k != INDEX}
          and not any(b"file:///" in v or b"Saved to:" in v for v in files.values()),
          "导出依赖回放、丢失校验或泄漏过程行")
    bridge = "home/ws02/.wxbridge/"
    entry, = json.loads(files[bridge + "sendq.json"])
    stage, = [name for name in files if name.startswith(bridge + "xfer/out/")]
    check(entry["kind"] == entry["media"] == "file" and entry["to"] == PEER
          and entry["text"] == NAME and entry["path"] == "/" + stage
          and files[stage] == files["home/ws01/data/transfer/out/" + NAME] == data,
          "暂存副本或微信队列与隔离区不符")
    check(transfer(lab, "host-import", host, target) == count and tree(host) == files,
          "导入改写目录或丢失文件")


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="output-hidden-", dir=work) as raw:
        root = Path(raw)
        lab = Lab(binary, root)
        store, restored = root / "source", root / "restored"
        with lab.session(NORMAL, store) as step:
            data = prepare(step)
        print("1. 二号站返回三行明细。复核答复只显示正文，过程行中提到的 CSV 排在正文后。")
        migrate(lab, root, store, restored, data)
        with lab.session(NORMAL, restored) as step:
            item = attachment(step, data)
            rid = item["id"]
            wrong = step("verify-delivery", "unconfirmed", id=rid, delivery=evidence(OTHER))
            check(wrong["state"]["reason"] == "wrong-chat" and attachment(step, data) == item,
                  "错误会话提前确认了文件")
            step("file-unlink")
            step("dispatch-peek", "error")
            step("verify-delivery", "error", id=rid, delivery=evidence(PEER))
            step("file-link")
            check(attachment(step, data) == item, "重新授权改变了待发项")
        print("2. 普通整机迁移保留一份待发文件。错聊和撤权期间均无法确认。")
        with lab.session(NORMAL, restored) as step:
            check(attachment(step, data) == item, "重开后附件或编号变化")
            args = dict(id=rid, delivery=evidence(PEER))
            check(step("verify-delivery", "ack", **args)["id"] == rid, "确认编号错误")
            step("verify-delivery", "error", **args)
            denied(step, "not-yours", OTHER, NAME)
            step("dispatch-peek", "error")
        with lab.session(NORMAL, restored) as step:
            step("advance", "flushed", seconds=10)
            step("dispatch-peek", "error")
            check(directory(step, "list")[NAME]["state"] == "sent"
                  and not step("runtime-status")["stations"], "重启后重复计算或丢失确认")
        print("3. 原私聊确认后，其他联系人无法领取。再次启动不重算、不重发。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="offline-hidden-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        events, sessions = exercise(binary, root)
    print(f"通过 {events} 次交互和 {sessions} 个外层会话。")
