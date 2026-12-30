"""Publish a station CSV at both sides of 1 MiB and migrate its receipts."""

import base64
import hashlib
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND
from assistant_multi_get import OTHER, denied
from assistant_outputs import directory, notice, publish, scan
from assistant_pc import pc, submit_message
from assistant_tables import setup, take_csv
from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, Lab, NORMAL, message
from results import delivery
from turns import transfer

FULL = "发货明细.csv"
NEAR = "无末行换行.csv"
SIZE = 1 << 20
LONG = b"batch-" + b"9" * 1017
SHORT = b"single-" + b"2" * 1010


def make_csv(step):
    setup(step)
    files = {"说明.csv": b"k,label\nx," + LONG + b"\ny," + SHORT + b"\n",
             "索引.csv": b"k\n" + b"x\n" * 1023 + b"y\n"}
    key, paths = submit_message(step, "claude", files, "请按索引生成发货明细")
    args = [*SECOND, "run", "表格查询", *paths, "SELECT label FROM 表1 JOIN 表2 USING (k)"]
    result = pc(step, key, args, "completed")
    check(result["slot"] == 2 and result["requests"].count("run") == 1
          and "结果行数：1024" in result["stdout"], "二号站查询结果异常")
    name, data = take_csv(step, (key, result, args))
    lines = data.splitlines()
    check(len(data) == SIZE and data.endswith(b"\n") and lines[0] == b"label"
          and lines.count(LONG) == 1023 and lines.count(SHORT) == 1, "站端 CSV 长度或记录内容有误")
    denied(step, "no-second-station-result", PEER, name)
    return {FULL: data, NEAR: data[:-1]}


def take(step, name, files, mid):
    reply = message(step, mid, PEER, "reply", text="/取 " + name)
    check(reply["to"] == PEER and reply["file"]["status"] == "queued"
          and reply["attachment"]["name"] == name and reply["receipt"]
          and base64.b64decode(reply["attachment"]["data"], validate=True) == files[name],
          "普通出件内容或收件人错误")
    return reply["receipt"]


def migrate(lab, mode, source, target, files, pending):
    folder = source.parent / mode
    before = tree(source)
    count = transfer(lab, mode + "-export", source, folder)
    snapshot = tree(folder)
    check(tree(source) == before and count == len(snapshot) and HISTORY not in snapshot,
          "迁移依赖原始历史或改写了原会话")
    host = mode == "host"
    prefix = ("home/ws01/" if host else "") + "data/transfer/out/"
    meta = json.loads(snapshot["study/bridges/ws02.json" if host else "snapshot.json"])
    outputs = {r["name"]: r for r in meta["outputs"]}
    check(outputs.keys() == files.keys(), "普通出件列表不一致")
    for name, data in files.items():
        row = outputs[name]
        check(snapshot[prefix + name] == data and row["sha256"] == hashlib.sha256(data).hexdigest()
              and not row.get("once") and row.get("claim") == pending.get(name),
              "目录字节或待确认回执不一致")
    count = transfer(lab, mode + "-import", folder, target)
    check(count == len(snapshot) and tree(folder) == snapshot, "导入改写了中转目录")


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="directory-", dir=work) as tmp:
        root = Path(tmp)
        lab = Lab(binary, root)
        initial, second, third = root / "initial", root / "second", root / "third"
        with lab.session(NORMAL, initial) as step:
            files = make_csv(step)
            # Model the workspace saving the delivered report and a copy
            # without its last LF. No recipient is supplied to publication.
            config = dict(restart=True, environments=["ws01"], config=dict(outAuto=False))
            check(step("bridge-tick", tick=dict(connection=config))["state"] == "running", "连接未恢复")
            publish(step, NEAR, files[NEAR])
            scan(step, NEAR, "offered")
            notice(step, NEAR, "offered", "manual", f"工作区里生成了文件「{NEAR}」（csv，1023 KB）。要的话发 /取 {NEAR}")
            publish(step, FULL, files[FULL])
            scan(step, FULL, "offered")
        print("1. 二号站生成 1,024 行明细。工作区分别发布原表和少一个换行的副本，第一份提示为 1023 KB。")
        migrate(lab, "bridge", initial, second, files, {})
        with lab.session(NORMAL, second) as step:
            # The native queue preserves the rendered text, not the
            # live process's diagnostic file decision.
            reminder = step("dispatch-peek", "notice")
            check(reminder["kind"] == "output" and reminder["to"] == PEER and "attachment" not in reminder
                  and reminder["parts"] == [f"工作区里生成了文件「{FULL}」（csv，1.0 MB）。要的话发 /取 {FULL}"],
                  "通信区未恢复原领取提示")
            step("ack", id=reminder["id"])
            step("dispatch-peek", "error")
            denied(step, "other-full", OTHER, FULL)
            rid = take(step, FULL, files, "full-first")
            check(not step("runtime-status")["stations"], "通信区迁移后重复计算")
        print("2. 通信区迁移恢复 1.0 MB 提示，另一位联系人不能领取。原私聊领到原始 CSV。")
        migrate(lab, "host", second, third, files, {FULL: rid})
        with lab.session(NORMAL, third) as step:
            check(delivery(step, rid, OTHER, "unconfirmed")["state"]["reason"] == "wrong-chat", "错聊确认生效")
            delivery(step, rid, PEER, "ack")
            delivery(step, rid, PEER, "error")
            denied(step, "other-near", OTHER, NEAR)
            near = take(step, NEAR, files, "near-first")
            check(near != rid, "不同版本重复使用回执")
            delivery(step, near, PEER, "ack")
        with lab.session(NORMAL, third) as step:
            step("advance", "flushed", seconds=10)
            step("dispatch-peek", "error")
            rows = directory(step, "list")
            check(all(rows[k]["state"] == "sent" for k in files), "自动投递状态丢失")
            repeated = take(step, FULL, files, "full-again")
            check(repeated not in (rid, near), "再次领取复用了旧回执")
            delivery(step, repeated, PEER, "ack")
            check(not step("runtime-status")["stations"], "冷启动重复计算")
        print("3. 整机迁移保留待确认回执。确认后不会自动重发，原私聊再次明确领取会得到新的回执。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="offline-directory-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        events, sessions = exercise(binary, root)
    print(f"通过 {events} 次交互和 {sessions} 个外层会话。")
