"""Migrate a one-use ZIP offer and then its unconfirmed receipt without history."""
import base64
import hashlib
import io
import json
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
import host_files as host
import results
from bootstrap import check, reply_notice
from bridge_files import tree
from demo import build


def check_zip(data, expected, size):
    check(len(data) == size and size > results.INLINE, "ZIP 长度与算力站回传结果不符")
    with zipfile.ZipFile(io.BytesIO(data)) as package:
        check(package.namelist() == [results.NAME] and package.getinfo(results.NAME).file_size == len(expected)
              and package.read(results.NAME) == expected, "ZIP 内的文本与原始上传字节不同")


def migrate(lab, source, directory, target, offer, receipt=None):
    before = tree(source)
    exported = lab.transfer("host-export", source, directory, False)
    files = tree(directory)
    check(tree(source) == before and exported["files"] == len(files), "导出后原仓改变或文件数量不符")
    index = json.loads(files[host.INDEX])
    check(host.HISTORY not in files and not index.get("with_history") and not index.get("replay_only"),
          "普通导出不应依赖历史记录")
    bridge = json.loads(files["study/bridges/ws04.json"])
    queue = json.loads(files[f"home/{host.USERS['ws04']}/.wxbridge/sendq.json"])
    outputs = [key for key in files if "/data/transfer/out/" in key]
    name = offer["file"]["name"]
    if receipt is None:
        check([r["kind"] for r in queue] == ["answer", "output"]
              and [r["text"] for r in queue] == offer["parts"]
              and all(r["to"] == host.B and "path" not in r for r in queue),
              "原回复与领取提示没有按顺序保留")
        meta, = bridge["outputs"]
        key = f"home/{host.USERS['ws03']}/data/transfer/out/{name}"
        check(outputs == [key] and meta["name"] == name and meta["owners"] == [host.B]
              and meta["state"] == "offered" and meta["once"] and not bridge.get("claims")
              and hashlib.sha256(files[key]).hexdigest() == meta["sha256"], "成果归属、领取规则或摘要不符")
        payload = files[key]
    else:
        claim, = bridge["claims"]
        check(not outputs and not queue and not bridge.get("outputs") and not bridge.get("stages")
              and claim["id"] == receipt and claim["name"] == name and claim["peer"] == host.B,
              "应只保留乙区领取回执，不能再次提供已领的 ZIP")
        payload = None
    imported = lab.transfer("host-import", directory, target, False)
    check(tree(directory) == files and imported["files"] == len(files), "导入改动了原目录")
    return payload


def idle(step):
    runtime = step("runtime-status")
    check(runtime["comm"] == "ws04" and runtime["work"] == "ws03" and not runtime["stations"]
          and "assistant" not in runtime and not runtime["files"]["results"],
          "迁移后重启了助手或算力任务，或保留了旧的站端下载")
    check(not step("assistant-status")["items"], "已完成的助手请求再次排队")


def acknowledge_messages(step, offer):
    for index, kind in enumerate(("answer", "output")):
        row = step("dispatch-peek", "notice")
        check(row["kind"] == kind and row["to"] == host.B and row["parts"] == [offer["parts"][index]]
              and "attachment" not in row, "导入改变了收件人、顺序或消息内容")
        check(step("ack", id=row["id"])["id"] == row["id"], "通知确认编号错误")
        step("ack", "error", id=row["id"])
    step("dispatch-peek", "error")


def unavailable(step, name, key):
    reply = host.message(step, key, host.B, "reply", text="/取 " + name)
    check("attachment" not in reply and "receipt" not in reply
          and reply["file"]["reason"] == "not-found", "已领取的 ZIP 被重复提供")
    reply_notice(step, host.B, reply["text"])


def exercise(binary, root):
    lab = host.Lab(binary, root)
    content = results.sample()
    final = root / "回执仓"
    with tempfile.TemporaryDirectory(prefix="claim-", dir=root) as tmp:
        middle = Path(tmp) / "领取仓"
        with tempfile.TemporaryDirectory(prefix="offer-", dir=root) as origin:
            first = Path(origin) / "原仓"
            with lab.session(host.EMPTY, first) as step:
                sent, size = results.submit(step, content)
            with lab.session(host.EMPTY, first) as step:
                results.restored(step, content, size)
                offer = results.present(step, sent)
            name = offer["file"]["name"]
            raw = migrate(lab, first, Path(origin) / "待领取", middle, offer)
            check_zip(raw, content, size)
        check(not Path(origin).exists(), "初始目录未移除")
        print("2. 首次查看后未确认，普通导出保留了独立答复、领取提示和乙区专属的 ZIP。")
        with lab.session(host.NORMAL, middle) as step:
            idle(step)
            host.inventory(step)
            acknowledge_messages(step, offer)
            results.wrong_route(step, name)
            claim = host.message(step, "claim", host.B, "reply", text="/取 " + name)
            check(claim["to"] == host.B and claim["file"]["status"] == "queued"
                  and claim["attachment"]["name"] == name, "乙区未收到原文件")
            data = base64.b64decode(claim["attachment"]["data"], validate=True)
            check(data == raw, "领取结果与已移除目录中的 ZIP 不同")
            check_zip(data, content, size)
            receipt = claim["receipt"]
        print("3. 甲区具有文件权限仍无法领取。乙区取回的 ZIP 和解包文本均逐字节一致。")
        migrate(lab, middle, Path(tmp) / "待确认", final, offer, receipt)
    check(not Path(tmp).exists(), "领取仓及中转目录未移除")
    with lab.session(host.NORMAL, final) as step:
        idle(step)
        step("dispatch-peek", "error")
        unavailable(step, name, "before-confirm")
        wrong = results.delivery(step, receipt, host.A, "unconfirmed")
        check(wrong["state"]["reason"] == "wrong-chat", wrong)
        check(results.delivery(step, receipt, host.B, "ack")["id"] == receipt, "未能按原编号确认")
        results.delivery(step, receipt, host.B, "error")
        step("ack", "error", id=receipt)
    with lab.session(host.NORMAL, final) as step:
        results.delivery(step, receipt, host.B, "error")
        unavailable(step, name, "after-confirm")
        log = host.message(step, "journal", host.B, "reply", text="/文件")["text"]
        reply_notice(step, host.B, log)
        check(name in log and log.count("已发出") == 1, log)
        step("advance", "flushed", seconds=20)
        step("dispatch-peek", "error")
        check(not step("status")["pending"], "仍有待处理的请求")
        idle(step)
    print("4. 第二次迁移保留原回执。乙区只能确认一次，重启后没有重复领取或重新计算。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offer-files-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次离线交互，启动了 {sessions} 个会话进程，临时目录已清理。")
