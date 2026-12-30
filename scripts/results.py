"""Check a block-downloaded ZIP across offline station and host restarts."""

import base64
import io
import json
import os
from pathlib import Path
import random
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from bootstrap import check, reply_notice
from demo import build
from host_files import A, B, EMPTY, HISTORY, Lab, message, panel, start_pair


NAME = "分段回传.txt"
INLINE = 256 * 1024


def sample():
    # Keep the contents reproducible and the compressed ZIP above the inline limit.
    letters = bytes(97 + n % 26 for n in range(256))
    return random.Random(7021).randbytes(650 * 1024).translate(letters)


def submit(step, content):
    start_pair(step, "ws01", "ws02", A)
    panel(step, "/ws02/stop", {})
    start_pair(step, "ws03", "ws04", B)
    attachment = dict(name=NAME, data=base64.b64encode(content).decode("ascii"))
    uploaded = message(step, "upload", B, "buffer", attachment=attachment)["inbound"]
    check(uploaded["name"] == NAME and uploaded["attempts"] == 1, uploaded)
    message(step, "caption", B, "buffer", text="@codex 请把这份合成文本打包")
    task, = step("advance", "flushed", seconds=4)["items"]
    check(task["action"] == "forward" and task["agent"] == "codex" and task["peer"] == B
          and task["work"] == "ws03" and task["comm"] == "ws04"
          and task["uploaded"] == task["attachments"] == 1
          and task["body"].endswith("data/transfer/in/" + NAME), task)
    rid = task["id"]
    sent = step("assistant", id=rid, assistant={})
    check(sent["next"] == "wait" and sent["can_compute"] and sent["choice"]["agent"] == "codex", sent)
    early = step("dispatch-peek", "notice")
    check(early["kind"] == "ack" and early["to"] == B and early["request"] == rid, early)
    step("ack", id=early["id"])
    job = step("compute", "completed", id=rid, task="ZIP打包")
    trace = job["requests"]
    check(job["id"] == rid and job["job"] and job["task"] == "ZIP打包"
          and job["slot"] == 1 and job["work"] == "ws03", job)
    check(trace[:5] == ["put", "xfer.pc", "chunk", "commit", "run"]
          and all(op == "wait" for op in trace[5:-4])
          and trace[-4:] == ["get", "xfer.pc", "want", "sum"], trace)
    live = step("runtime-status")
    slot, = live["stations"]
    check(slot["process"] and slot["connected"] and not slot["outstanding"]
          and slot["slot"] == job["slot"] and live["assistant"]["stats"]["submissions"] == 1, live)
    files = live["files"]
    size = files["bytes"] - len(content)
    check(files["disk"] and files["in"] == files["results"] == 1 and not files["workspace"]
          and size > INLINE and str(size) in job["result"], files)
    print(f"1. 乙区提交 {len(content)} 字节合成文本，收到 {size} 字节 ZIP。")
    print("   实测请求顺序为 " + " → ".join(trace))
    return sent, size


def restored(step, content, size):
    live = step("runtime-status")
    check(live["work"] == "ws03" and live["comm"] == "ws04" and not live["stations"]
          and "assistant" not in live and live["transfer"]["connected"], live)
    files = live["files"]
    check(files["disk"] and files["in"] == files["results"] == 1 and
          not files["workspace"] and files["bytes"] == len(content) + size, files)


def present(step, sent):
    rid = sent["id"]
    pending, = step("assistant-status")["items"]
    check(pending["id"] == rid and pending["has_result"] and not pending["can_compute"], pending)
    step("compute", "error", id=rid, task="ZIP打包")
    done = step("assistant", id=rid, assistant=dict(use_result=True))
    check(done["next"] == "completed" and done["handle"] == sent["handle"]
          and done["steps"] == ["wait", "after"], done)
    live = step("runtime-status")
    check(not live["stations"] and live["assistant"]["stats"]["submissions"] == 0, live)
    step("advance", "flushed", seconds=3)
    offer = step("dispatch-peek", "outbox")
    check(offer["to"] == B and offer["request"] == rid and offer["downloaded"]
          and "attachment" not in offer and offer["file"]["status"] == "offered"
          and offer["file"]["reason"] == "confirmation" and offer["file"]["name"].endswith(".zip"), offer)
    return offer


def wrong_route(step, name):
    panel(step, "/ws04/stop", {})
    panel(step, "/ws02/start", {})
    panel(step, "/ws02/filelink", dict(on=True))
    other = step("status")
    check(other["comm"] == "ws02" and other["work"] == "ws01" and other["files"] and other["linked"], other)
    refused = message(step, "wrong-route", A, "reply", text="/取 " + name)
    check("attachment" not in refused and "receipt" not in refused
          and refused["file"]["reason"] == "not-found", "甲区能看到乙区的成果")
    reply_notice(step, A, refused["text"], wrong=B)
    panel(step, "/ws02/stop", {})
    panel(step, "/ws04/start", {})
    check(step("status")["comm"] == "ws04", "未能恢复乙区")


def delivery(step, rid, title, action):
    proof = [dict(title=title, checks=[dict(changed=True, cleared=True)])]
    return step("verify-delivery", action, id=rid, delivery=proof)


def exercise(binary, root):
    content = sample()
    lab = Lab(binary, root)
    new = root / "恢复仓"
    with tempfile.TemporaryDirectory(prefix="results-source-", dir=root) as tmp:
        old, backup = Path(tmp) / "原仓", Path(tmp) / "完整备份"
        with lab.session(EMPTY, old) as step:
            sent, size = submit(step, content)
        with lab.session(EMPTY, old) as step:
            restored(step, content, size)
            offer = present(step, sent)
        history = base64.b64decode(json.loads((old / "session.json").read_bytes())["snapshot"], validate=True)
        lab.transfer("host-backup", old, backup, True)
        check((backup / HISTORY).read_bytes() == history, "完整备份中的会话字节发生变化")
        mode = lab.transfer("host-import", backup, new, True)["cli"]
    check(not old.exists() and not backup.exists(), "旧仓或备份未清理")
    print("2. 重启后助手只领取已有结果，拒绝重复计算。保留待确认通知，备份恢复后移除旧仓和备份。")

    name = offer["file"]["name"]
    with lab.session(mode, new) as step:
        restored(step, content, size)
        check(step("dispatch-peek", "outbox") == offer, "备份恢复改变了待领取通知")
        step("ack", id=offer["id"])
        check(not step("runtime-status")["files"]["results"], "确认后未释放临时出件")
        wrong_route(step, name)
        claim = message(step, "claim", B, "reply", text="/取 " + name)
        check(claim["to"] == B and claim["file"]["status"] == "queued"
              and claim["attachment"]["name"] == name, "原收件人没有领取到 ZIP")
        data = base64.b64decode(claim["attachment"]["data"], validate=True)
        check(len(data) == size and size > INLINE, "领取的 ZIP 字节数与站端不一致")
        with zipfile.ZipFile(io.BytesIO(data)) as archive:
            check(archive.namelist() == [NAME] and archive.getinfo(NAME).file_size == len(content)
                  and archive.read(NAME) == content, "ZIP 内文本与原始字节不一致")
        receipt = claim["receipt"]
        rejected = delivery(step, receipt, A, "unconfirmed")
        check(rejected["state"]["reason"] == "wrong-chat", rejected)
        check(not step("runtime-status")["stations"], "领取回执时再次启动算力站")
    print("3. 甲区已有文件权限仍不能领取乙区的 ZIP。乙区私聊领取后逐字节核对通过，拒绝错误收件人。")

    with lab.session(mode, new) as step:
        check(delivery(step, receipt, B, "ack")["id"] == receipt, "领取回执在重启后丢失")
        delivery(step, receipt, B, "error")
        again = message(step, "again", B, "reply", text="/取 " + name)
        check("attachment" not in again and "receipt" not in again, "同一份 ZIP 被重复领取")
        reply_notice(step, B, again["text"])
        journal = message(step, "journal", B, "reply", text="/文件")["text"]
        reply_notice(step, B, journal)
        check(name in journal and "已发出" in journal, journal)
        step("dispatch-peek", "error")
        live = step("runtime-status")
        check(not live["stations"] and "assistant" not in live and not live["files"]["results"]
              and not step("status")["pending"], live)
    print("4. 再次重启后只接受一次正确回执，未重复领取或启动算力站。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-results-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次离线交互，启动了 {sessions} 个会话进程，临时目录已清理。")
