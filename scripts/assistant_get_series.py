"""Recover an older ZIP and its caption, then deliver separately selected members."""

import base64
import hashlib
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND, listing
from assistant_multi_get import OTHER, OUT, denied
from assistant_pc import pc, unpacked_path
from bootstrap import check, reply_notice
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, Lab, NORMAL, message
from reattach import supervised
from results import delivery
from turns import transfer


MEMBERS = {
    "甲/汇总.txt": b"".join(f"Station A, row {i:06d}\n".encode() for i in range(16384)),
    "乙/汇总.txt": "乙组的合成记录。\n".encode(),
    "甲/明细.csv": b"item,count\nblue,3\n",
    "留在站端.txt": b"not selected\n",
}
FILES = {"乙组.txt": MEMBERS["乙/汇总.txt"], "明细.csv": MEMBERS["甲/明细.csv"],
         "甲组.txt": MEMBERS["甲/汇总.txt"]}
CAPTION = "分别取回两组汇总和甲组明细"
NESTED = "原件/未取.txt"


def archive():
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w") as z:
        for path, data in MEMBERS.items():
            z.writestr(zipfile.ZipInfo(path), data, compress_type=zipfile.ZIP_DEFLATED)
    return base64.b64encode(buf.getvalue()).decode("ascii")


def intake(step):
    step("station-mode", mode="multi")
    primary = dict(name=PEER, agent="claude")
    step("roster", roster=dict(contacts=[primary]))
    rows = [dict(side="L", text="历史消息"), dict(side="R", text="历史答复")]

    def read(delay, **extra):
        screen = dict(title=PEER, rows=rows)
        tick = step("bridge-tick", tick=dict(screen=screen, elapsed_ms=delay, **extra))
        check(tick["read"] and tick["state"] == "running" and tick["to"] == PEER, tick)
        return tick["items"]

    connection = dict(environments=["ws01"], config=dict(outAuto=False))
    check(not read(1000, connection=connection), "误读旧气泡")
    fetch = dict(kind="file", name="资料.zip", data=archive())
    rows.append(dict(side="L", ocr="文件", media=True, fetch=fetch))
    stored, = read(500)
    check(stored["action"] == "buffer" and stored["inbound"]["name"] == "资料.zip", stored)
    rows.extend([dict(side="L", media=True, ocr="/暂停"), dict(side="L", text="@codex " + CAPTION)])
    retry, = read(9000)
    check(retry["action"] == "retry" and retry["inbound"]["copy_wait_ms"] == 1500, retry)
    failed, text = read(500)
    check(failed["reason"] == "not-fetched" and text["action"] == "buffer" and "before" not in text,
          "图片重试把已经可见的说明与上一份文件拆开了")
    turn, = step("advance", "flushed", seconds=4)["items"]
    path = "data/transfer/in/资料.zip"
    check(turn["action"] == "forward" and turn["attachments"] == turn["uploaded"] == 1
          and turn["comm"] == "ws02" and turn["work"] == "ws01" and turn["peer"] == PEER
          and turn["agent"] == "codex" and turn["body"] == CAPTION + " " + path, turn)
    reply_notice(step, PEER, failed["text"])
    step("roster", roster=dict(contacts=[primary, dict(name=OTHER, agent="codex")]))
    sent = step("assistant", id=turn["id"], assistant={})
    check(sent["next"] == "wait" and sent["steps"].count("send") == 1, sent)
    ack = step("dispatch-peek", "notice")
    check(ack["request"] == turn["id"] and ack["kind"] == "ack" and ack["to"] == PEER, ack)
    step("ack", id=ack["id"])
    return {k: sent[k] for k in ("id", "handle", "thread")}, path


def select(step, snapshot):
    key, path = intake(step)
    task = pc(step, key, [*SECOND, "run", "ZIP解包", path], "completed")
    root = unpacked_path(task, len(MEMBERS), sum(map(len, MEMBERS.values())))
    a, b, detail = (root + x for x in list(MEMBERS)[:3])
    check(listing(step, key, root + "乙") == {"汇总.txt": len(FILES["乙组.txt"])}, root)

    def get_one(source, name, trace):
        item = pc(step, key, [*SECOND, "get", source, OUT + name], "pc-get")
        content = FILES[name]
        check(item["path"] == source and item["name"] == name and item["slot"] == 2
              and item["job"] == task["job"] and item["requests"] == trace
              and item["size"] == len(content) and item["sha256"] == hashlib.sha256(content).hexdigest(), item)

    pc(step, key, [*SECOND, "get", b, a, OUT])
    get_one(b, "乙组.txt", ["get"])
    step("advance", "flushed", seconds=4)
    before = snapshot.read_bytes()
    for args in [[*SECOND, "get", b, OUT + "副本.txt"], [*SECOND, "get", "-f", a, OUT + "乙组.txt"],
                 ["pc", "get", a], [*SECOND, "get", a, OUT + "跨目录/甲.txt"]]:
        pc(step, key, args)
    check(before == snapshot.read_bytes(), "拒绝的命令改变历史或第一份文件")
    step("file-unlink")
    pc(step, key, [*SECOND, "get", a, OUT + "甲组.txt"])
    step("file-link")
    restarted = step("restart-workspace", "restarted")
    check(restarted["stations"] == 1 and not restarted["jobs"], restarted)
    missing = root + "不存在.txt"
    group = pc(step, key, [*SECOND, "get", missing, detail, OUT], "pc-get")
    failure, success = group["files"]
    check(group["exit_code"] == 1 and failure["reason"] == "not-found" and failure["path"] == missing
          and success["name"] == "明细.csv" and success["requests"] == ["get"] and success["exit_code"] == 0, group)
    step("advance", "flushed", seconds=1)
    get_one(a, "甲组.txt", ["get", "xfer.pc", "want", "sum"])
    live = step("runtime-status")
    check(step.runs == 1 and live["files"]["results"] == len(FILES), live)


def migrate(lab, source, target):
    export = source.parent / "directory"
    count = transfer(lab, "host-export", source, export)
    files = tree(export)
    prefix = "home/ws01/" + OUT
    selected = {k[len(prefix):]: data for k, data in files.items() if k.startswith(prefix)}
    check(HISTORY not in files and selected == FILES, "迁移目录不是所选的三份原件")
    check(transfer(lab, "host-import", export, target) == count and tree(export) == files, "迁移改写来源")


def present(step):
    check(not step("runtime-status")["stations"], "普通导入重新提交了任务")
    pending, = step("assistant-status", mode="collect")["items"]
    check(pending["has_result"] and not pending["can_compute"] and pending["origin"], pending)
    text = "可领取 " + " ".join(OUT + name for name in FILES) + "，另见 " + OUT + NESTED
    done = step("assistant", id=pending["id"], assistant=dict(answer=text))
    check(done["next"] == "completed", done)
    step("advance", "flushed", seconds=3)
    items = []
    for i in range(4):
        item = step("dispatch-peek", "outbox" if i == 0 else "notice")
        check(item["to"] == PEER and "attachment" not in item, item)
        items.append(item)
        step("ack", id=item["id"])
    visible = [item for item in items if item["file"]["status"] == "offered"]
    check([item["file"]["name"] for item in visible] == list(FILES), "交付顺序或收件名称错误")
    for item in visible:
        name = item["file"]["name"]
        check(item["file"]["size"] == len(FILES[name]) and "/取 " + name in item["parts"][-1], item)
    missing, = [item for item in items if item["file"].get("reason") == "not-found"]
    check(missing["kind"] == "output" and missing["file"]["name"] == NESTED
          and "只发直接放在 out/ 里的文件" in missing["parts"][0] and "receipt" not in missing, missing)
    step("dispatch-peek", "error")


def claim(step):
    denied(step, "not-owner", OTHER, "乙组.txt")
    denied(step, "not-selected", PEER, "留在站端.txt")
    denied(step, "not-returned", PEER, "未取.txt")
    for name, content in reversed(FILES.items()):
        response = message(step, "take-" + name, PEER, "reply", text="/取 " + name)
        attachment = response["attachment"]
        check(response["to"] == PEER and attachment["name"] == name
              and base64.b64decode(attachment["data"], validate=True) == content, name)
        delivery(step, response["receipt"], OTHER, "unconfirmed")
        delivery(step, response["receipt"], PEER, "ack")
        denied(step, "repeat-" + name, PEER, name)
    step("dispatch-peek", "error")
    check(not step("status")["pending"], "还有未完成请求")


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="series-", dir=root) as tmp:
        folder = Path(tmp)
        target = folder / "imported"
        lab = Lab(binary, folder)
        with tempfile.TemporaryDirectory(dir=folder) as original:
            store = Path(original) / "source"
            with supervised(binary, folder, store) as step:
                select(step, store / "session.json")
                count = step.count
            print("1. 图片重试期间保持先前可见的说明。一个回合只解包一次，分三批取回同名汇总与明细。")
            migrate(lab, store, target)
        with lab.session(NORMAL, target) as step:
            present(step)
        print("2. 移走原仓，普通主机目录恢复三份文件。答复中的子目录引用只产生一条缺件提醒。")
        with lab.session(NORMAL, target) as step:
            claim(step)
        print("3. 原私聊按反序领取并核对所有字节，其他联系人不能领取或代签。")
        return count + lab.count, 1 + lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-get-series-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
