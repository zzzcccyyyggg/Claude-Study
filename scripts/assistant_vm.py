"""Exercise the fixed task list and two private guest-file round trips offline."""

import base64
import hashlib
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND, deny, listing, usage
from assistant_pc import answer, pc, submit_message
from assistant_put import LARGE, put
from bootstrap import check
from chunks import PEER, station
from demo import build
from host_files import message
from results import delivery
from vm_files import policy, vm_session


TASKS = set("""
自检 工具自检 文件校验 ZIP打包 ZIP解包 表格概览 表格统计 表格转Excel 表格查询
图片改尺寸 图片转格式 图片裁剪 图片放大 图片批量 OCR文字识别 文档转Word 文档转PDF
PDF合并 PDF拆分 PDF转图片 视频信息 视频抽帧 视频截取 视频转码 视频预览 视频缩略图 视频拼接
提取音频 按剪辑单渲染 字幕直显 加字幕 响度统一 音频切分 语音转文字
""".split())
SMALL = "第一回合的合成资料。\n".encode()
SOURCE = "素材/资料/汇总.txt"
GUEST = "子目录/汇总.txt"
SEND = ["vm", "放", "--yes", SOURCE, "子目录/"]
READ = ["vm", "取", "--yes", GUEST]


def catalogue(step, checkpoint):
    key, paths = submit_message(step, "codex", {"核对.txt": SMALL}, "请查找文件校验任务并核对附件")
    request = dict(thread=key["thread"], handle=key["handle"], argv=["pc", "tasks"])
    before = checkpoint.read_bytes()
    result = step("assistant-pc", "pc-tasks", id=key["id"], pc=request)
    names = result["tasks"]
    check(result["slot"] == 1 and result["work"] == "ws01" and result["exit_code"] == 0
          and len(names) == 34 and set(names) == TASKS and all(s in result["stdout"] for s in names), result)
    pc(step, key, ["pc", "tasks", "extra"])
    pc(step, dict(key, thread="ext-claude"), ["pc", "tasks"])
    check(not step("runtime-status")["stations"] and checkpoint.read_bytes() == before, "查询任务清单产生了副作用")
    digest = hashlib.sha256(SMALL).hexdigest()
    task = next(s for s in names if s == "文件校验")
    argv = ["pc", "run", task, *paths, digest]
    job = pc(step, key, argv, "completed")
    check(job["slot"] == 1 and job["task"] == task and digest in job["result"]
          and job["requests"][:2] == ["put", "run"], job)
    check("file" not in answer(step, (key, job, argv)), "校验回执不应附带文件")
    step("dispatch-peek", "error")


def guest(step, key, mode, data, *, restart=False):
    send = mode == "put"
    argv = SEND if send else READ
    reply = pc(step, key, [*SECOND, *argv], "pc-vm-" + mode)
    trace = reply["requests"]
    check(reply["slot"] == 2 and reply["exit_code"] == 0 and reply["stdout"]
          and reply["bytes"] == len(data) and trace.count("vm.files." + mode) == 1
          and not {"put", "get", "run"}.intersection(trace), reply)
    if restart:
        check("vm.ensure" in trace and trace.index("vm.ensure") < trace.index("vm.files." + mode), trace)
    if send:
        check(reply["path"] == "/home/dev/" + GUEST, reply)
    else:
        path = reply["path"]
        check(path.startswith("成果/汇总") and path.endswith(".txt")
              and reply["renamed"] is (path != "成果/汇总.txt"), reply)
    return reply["path"]


def prepare(step):
    check(step("station-mode", mode="multi")["slot"] == 1, "当前站点有误")
    connection = dict(environments=["ws01"], config=dict(outAuto=False))
    check(step("bridge-tick", tick=dict(connection=connection))["state"] == "running", "工作区未就绪")
    first, paths = submit_message(step, "codex", {"汇总.txt": SMALL}, "请经客机取回第一份文件")
    other, second = submit_message(step, "claude", {"记录.txt": LARGE}, "请经客机取回第二份文件")
    check(all(first[k] != other[k] for k in first) and SMALL != LARGE, "两个回合必须独立")
    policy(step, ["task"])
    put(step, first, paths, "素材/资料/", [SOURCE], [len(SMALL)])
    put(step, other, second, SOURCE, [SOURCE], [len(LARGE)])
    deny(step, first, SEND)
    policy(step, ["task", "native"])
    pc(step, first, ["pc", *SEND])
    deny(step, first, READ)
    deny(step, first, ["vm", "stop"])
    guest(step, first, "put", SMALL)
    deny(step, other, READ)
    deny(step, other, ["vm", "stop"])
    deny(step, dict(first, handle=other["handle"]), READ)
    stop = pc(step, first, [*SECOND, "vm", "stop"], "pc-vm-stop")
    check(stop["slot"] == 2 and stop["state"] == "off" and stop["exit_code"] == 0
          and stop["requests"] == ["vm.stop"], stop)
    guest(step, other, "put", LARGE, restart=True)
    deny(step, first, ["vm", "stop"])
    deny(step, other, ["vm", "stop"])
    removed = pc(step, first, [*SECOND, "rm", SOURCE], "pc-rm")
    check(removed["removed"] == 1 and removed["requests"] == ["rm"], removed)
    deny(step, first, ["ls", SOURCE])
    usage(step, other, SOURCE, 1, 0, len(LARGE))
    pc(step, first, ["pc", *READ])
    step("file-unlink")
    deny(step, first, READ)
    deny(step, other, READ)
    step("file-link")
    return first, other


def retrieve(step, key, data, name):
    path = guest(step, key, "get", data)
    leaf = path.split("/", 1)[1]
    check(listing(step, key, "成果") == {leaf: len(data)}, "同名客机文件未按回合隔离")
    usage(step, key, path, 1, 0, len(data))
    argv = ["get", path, "data/transfer/out/" + name]
    pc(step, key, ["pc", *argv])
    reply = pc(step, key, [*SECOND, *argv], "pc-get")
    expected = ["get", "xfer.pc", "want", "sum"] if len(data) > 256 << 10 else ["get"]
    check(reply["slot"] == 2 and reply["exit_code"] == 0 and reply["path"] == path
          and reply["name"] == name and reply["size"] == len(data) and reply["requests"] == expected
          and reply["sha256"] == hashlib.sha256(data).hexdigest(), reply)
    deny(step, key, argv)
    return key, name, data


def deliver(step, key, name, data):
    done = step("assistant", id=key["id"], assistant=dict(use_result=True))
    check(done["steps"] == ["wait", "after"] and done["next"] == "completed"
          and all(done[k] == v for k, v in key.items()), done)
    step("advance", "flushed", seconds=3)
    out = step("dispatch-peek", "outbox")
    check(out["request"] == key["id"] and out["to"] == PEER and out["file"]["status"] == "offered"
          and out["file"]["name"] == name and out["file"]["size"] == len(data), out)
    step("ack", id=out["id"])
    claim = message(step, "claim-" + key["id"], PEER, "reply", text="/取 " + name)
    check(claim["to"] == PEER and claim["attachment"]["name"] == name
          and base64.b64decode(claim["attachment"]["data"], validate=True) == data, "原私聊收到的内容不符")
    delivery(step, claim["receipt"], PEER, "ack")
    deny(step, key, READ)


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="assistant-vm-", dir=root) as tmp:
        folder = Path(tmp)
        store = folder / "state"
        with station(binary, folder, store) as step:
            catalogue(step, store / "session.json")
            count = step.count
        print("1. 助手查询 34 个固定任务并选用文件校验，查询本身没有启动算力站或改写历史。")
        with vm_session(binary, folder) as step:
            first, other = prepare(step)
            print("2. 二号站客机停机后恢复，两个回合使用相同路径。移除第一份站端素材后，客机副本仍待取回。")
            first_file = retrieve(step, first, SMALL, "第一份.txt")
            other_file = retrieve(step, other, LARGE, "第二份.txt")
            deliver(step, *first_file)
            deliver(step, *other_file)
            step("dispatch-peek", "error")
            live, route = step("runtime-status"), step("status")
            worker, = live["stations"]
            check(worker["slot"] == 2 and worker["process"] and not worker["outstanding"]
                  and live["assistant"]["stats"]["submissions"] == 2 and not live["files"]["results"]
                  and route["slot"] == 1 and not route["pending"] and not route["notices"], (live, route))
            count += step.count
        print("3. 原私聊领回两份文件，小文件和 300 KiB 大文件分别与各自原件逐字节一致。")
    return count, 2


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-vm-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
