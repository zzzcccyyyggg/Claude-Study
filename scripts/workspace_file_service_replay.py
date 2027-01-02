"""Recover a synthetic file-service observation and one queued private attachment."""

import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_outputs import directory
from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, INDEX, STATE, Lab, NORMAL, message
from staged_files import evidence
from turns import transfer
from workspace_resources import admin


NAME = "交付摘要.txt"
DATA = "合成摘要，已核对。\n".encode()
ANSWER = "已核对，见 out/" + NAME
BRIDGE = "home/ws02/.wxbridge/"
FAILED = dict(active="failed", sub="failed", present=True, listening=False)
LISTENER = dict(active="inactive", sub="dead", present=True, listening=True)
UNIT = dict(active="active", sub="running", present=True, listening=False)
READY = dict(UNIT, listening=True)


def start(step, sample):
    row = admin(step, "start ws01", None if sample is None else dict(files=sample))
    check(row["id"] == "ws01" and row["state"] == "running" and row["components"]["files"],
          "可选文件服务改变了工作区启动结果或保存的选择")


def services(step, sample, notices):
    status = admin(step, "status ws01")
    detail = admin(step, "files-info ws01")
    work, comm = admin(step, "files-list")["workspaces"]
    current = sample or READY
    ok = current["active"] == "active" and current["sub"] == "running" and current["listening"]
    unit = dict(name="ws01-files.service", **{k: current[k] for k in ("active", "sub", "present")})
    observed = dict(unit=unit, ok=ok)
    check(status["state"] == status["derivedState"] == detail["state"] == work["state"] == "running"
          and status["serviceLive"] and status["lifecycle"]["enabled"] and status["failedStep"] is None
          and status["components"]["files"], "文件服务回执干扰了工作区服务")
    if sample is None:
        check("files" not in status["lifecycle"], "普通启动或冷迁移编造了显式回执")
    else:
        check(status["lifecycle"]["files"] == observed, "工作区详情丢失文件服务回执")
    check(detail["id"] == work["id"] == "ws01" and detail["files"] == work["files"]
          and {k: work["files"][k] for k in observed} == observed
          and comm["id"] == "ws02" and comm["files"]["ok"]
          and comm["files"]["unit"]["name"] == "ws02-files.service", "清单与单区回执或分区归属不符")
    route = step("status")
    check(route["work"] == "ws01" and route["comm"] == "ws02" and route["linked"] and route["files"]
          and route["pending"] == 0 and route["notices"] == notices, "原有互传授权或待发数发生变化")


def pending(step):
    note = step("dispatch-peek", "notice")
    check(note["kind"] == "output" and note["to"] == note["file"]["peer"] == PEER
          and note["file"]["status"] == "queued" and not note["parts"]
          and note["file"]["name"] == note["attachment"]["name"] == NAME
          and note["file"]["size"] == len(DATA)
          and base64.b64decode(note["attachment"]["data"], validate=True) == DATA,
          "待发附件的收件人、名称或字节不符")
    return note


def prepare(step):
    start(step, FAILED)
    services(step, FAILED, 0)
    task = message(step, "file-service-report", PEER, "forward", text="@codex 请给我交付摘要")
    placed = directory(step, "put", name=NAME, data=base64.b64encode(DATA).decode("ascii"))
    check(placed[NAME]["state"] == "pending", "合成摘要未进入原工作区")
    step("act", "completed", id=task["id"], answer=ANSWER)
    body = step("dispatch-peek", "outbox")
    check(body["request"] == task["id"] and body["to"] == PEER and body["parts"] == ["[codex] " + ANSWER]
          and "attachment" not in body, "正文与文件交付顺序不符")
    step("ack", id=body["id"])
    item = pending(step)
    check(item["request"] == task["id"], "附件未关联原请求")
    return item


def reject_plain(lab, store, target):
    before = tree(store)
    lab.transfer("host-export", store, target, False, reject=True)
    check(not target.exists() and tree(store) == before, "拒绝有损导出时留下目录或改动源会话")


def archive(lab, source, target):
    before = tree(source)
    snapshot = base64.b64decode(json.loads(before["session.json"])["snapshot"], validate=True)
    wire = lab.cwd / "backup"
    for op, src, dst in (("host-backup", source, wire), ("host-import", wire, target)):
        lab.count += 1
        result = subprocess.run([lab.binary, "-offline-" + op, src, dst], cwd=lab.cwd, env=lab.env,
                                stdin=subprocess.DEVNULL, capture_output=True, timeout=45, check=True)
        report = json.loads(result.stdout)
        check(report["action"] == op and report["history"] and report["cli"] == NORMAL
              and report["routes"] == 1 and report["zones"] == 2 and report["work"] == "ws01"
              and report["comm"] == "ws02", "带历史整机目录的恢复方式不符")
        if op == "host-backup":
            files = tree(wire)
            check(files[HISTORY] == snapshot and tree(source) == before, "备份遗漏历史或改写了源会话")
        check(report["files"] == len(files) and tree(wire) == files, "备份清单变化或文件数不符")
    check((target / "session.json").read_bytes() == before["session.json"], "恢复过程改写了事件或回执")


def ordinary(lab, source, target, waiting):
    before = tree(source)
    wire = lab.cwd / ("pending" if waiting else "delivered")
    count = transfer(lab, "host-export", source, wire)
    files = tree(wire)
    index = json.loads(files[INDEX])
    check(tree(source) == before and count == len(files) and HISTORY not in files and not index.get("with_history")
          and not index.get("replay_only")
          and index["sha256"] == {k: hashlib.sha256(v).hexdigest() for k, v in files.items() if k != INDEX},
          "普通副本依赖事件历史、改写源会话或清单不符")
    work = json.loads(files[STATE])["workspaces"]["ws01"]
    check(work["components"]["files"] and work["state"] == "running"
          and "lifecycle" not in work and "files" not in work, "普通工作区记录混入运行回执")
    queue = json.loads(files[BRIDGE + "sendq.json"])
    staged = [name for name in files if name.startswith(BRIDGE + "xfer/out/")]
    if waiting:
        item, = queue
        stage, = staged
        check(item["kind"] == item["media"] == "file" and item["to"] == PEER and item["text"] == NAME
              and item["path"] == "/" + stage and files[stage] == files["home/ws01/data/transfer/out/" + NAME] == DATA,
              "迁移遗漏原文件、暂存副本或收件人")
    else:
        check(not queue and not staged, "已经确认的附件重新进入普通目录待发队列")
    check(transfer(lab, "host-import", wire, target) == count and tree(wire) == files, "冷迁移改变了源目录")


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="file-recovery-", dir=work) as temp:
        root = Path(temp)
        lab = Lab(binary, root)
        source, restored, cold, done = (root / name for name in ("source", "restored", "cold", "done"))
        with lab.session(NORMAL, source) as step:
            original = prepare(step)
        before = tree(source)
        with lab.session(NORMAL, source) as step:
            services(step, FAILED, 1)
            check(tree(source) == before, "只读查询生成了新事件")
            check(pending(step) == original, "重开改变了原回执")
        reject_plain(lab, source, root / "lossy-failed")
        archive(lab, source, restored)
        with lab.session(NORMAL, restored) as step:
            services(step, FAILED, 1)
            admin(step, "start ws01", dict(firewallFailed=True), 3, "整机准备")
            admin(step, "start ws01", dict(files=dict(present=True)), 2, "参数校验")
            services(step, FAILED, 1)
            check(pending(step) == original, "拒绝的启动或历史恢复替换了待发附件")
            for sample in (LISTENER, UNIT):
                start(step, sample)
                services(step, sample, 1)
        reject_plain(lab, restored, root / "lossy-listener")
        with lab.session(NORMAL, restored) as step:
            services(step, UNIT, 1)
            start(step, None)
            services(step, None, 1)
            check(pending(step) == original, "重试文件服务改变了已排队的附件")
        ordinary(lab, restored, cold, True)
        with lab.session(NORMAL, cold) as step:
            services(step, None, 1)
            item = pending(step)
            check(item["id"] != original["id"], "普通迁移复用了旧会话编号")
            step("ack", "error", id=original["id"])
            wrong = step("verify-delivery", "unconfirmed", id=item["id"], delivery=evidence("其他联系人"))
            check(wrong["state"]["reason"] == "wrong-chat" and pending(step) == item, "错误会话推进了文件交付")
            ack = dict(id=item["id"], delivery=evidence(PEER))
            check(step("verify-delivery", "ack", **ack)["id"] == item["id"], "文件确认编号错误")
            step("verify-delivery", "error", **ack)
            step("dispatch-peek", "error")
        with lab.session(NORMAL, cold) as step:
            services(step, None, 0)
            start(step, READY)
            services(step, READY, 0)
        # Even a positive explicit receipt cannot be reconstructed from a
        # plain v1 record. No pending delivery remains to explain this refusal.
        reject_plain(lab, cold, root / "lossy-ready")
        with lab.session(NORMAL, cold) as step:
            services(step, READY, 0)
            change = admin(step, "set-component ws01 files on")
            check(change["applied"] and change["on"], "重新应用没有执行")
            services(step, None, 0)
        ordinary(lab, cold, done, False)
        with lab.session(NORMAL, done) as step:
            services(step, None, 0)
            step("advance", "flushed", seconds=10)
            step("dispatch-peek", "error")
            step("ack", "error", id=item["id"])
            check(directory(step, "list")[NAME]["state"] == "sent", "已确认附件重开后丢失交付状态")
        print("文件服务回执经重开和带历史恢复保留，三次有损导出均被拒绝。原私聊附件仅确认一次。")
        return lab.count, lab.sessions


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--station", type=Path, help="已编译的本项目离线 station 程序")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="offline-file-service-") as tmp:
        root = Path(tmp).resolve()
        if args.station:
            binary = args.station.resolve(strict=True)
        else:
            binary = root / ("station.exe" if os.name == "nt" else "station")
            build(binary)
        events, sessions = exercise(binary, root)
    print(f"通过 {events} 次交互和 {sessions} 个会话。")


if __name__ == "__main__":
    main()
