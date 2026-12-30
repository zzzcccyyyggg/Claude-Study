"""Check the per-turn station folder across workspace and full offline restarts."""

import base64
import hashlib
import io
import json
import os
from pathlib import Path
import re
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_pc import answer, pc, submit_message, unpacked_path
from assistant_stations import output
from bootstrap import check
from chunks import PEER, station
from demo import build
from host_files import message
from native_targets import FILES
from reattach import supervised
from results import delivery


SECOND = ["pc", "--站", "2"]
INPUT_SIZE = sum(map(len, FILES.values()))
OTHER = {"核对.txt": b"Another assistant's file.\n"}


def query(step, key, command, path=None, *, default=False, literal=False):
    args = [command] if default else ["--站", "2", command]
    if literal:
        args.extend(["--json", "--", path])
    else:
        if path is not None:
            args.append(path)
        args.append("--json")
    value = output(step, key, "pc-" + command, 1 if default else 2, *args)
    body = json.loads(value) if literal else value
    expected = re.sub(r"^(?:\./)+", "", path or "").strip("/")
    check(body["path"].rstrip("/") == ("" if expected == "." else expected) and not body.get("truncated"), body)
    return body


def listing(step, key, path=None, *, directory=True, **options):
    body = query(step, key, "ls", path, **options)
    entries = body["entries"]
    check(body["dir"] is directory and len(entries) == len({r["name"] for r in entries})
          and all(r["mtime"] and not r.get("other") for r in entries), body)
    return {r["name"]: None if r.get("dir") else r.get("size", 0) for r in entries}


def usage(step, key, path, files, dirs, size, **options):
    body = query(step, key, "du", path, **options)
    check((body["files"], body["dirs"], body["bytes"]) == (files, dirs, size), body)


def empty(step, key, *, default=False):
    check(not listing(step, key, default=default), "空目录列出了其他任务的文件")
    usage(step, key, ".", 0, 0, 0, default=default)


def deny(step, key, args):
    reply = pc(step, key, [*SECOND, *args])
    check("stdout" not in reply and "entries" not in reply, reply)


def materials(step, key, files):
    check(listing(step, key, "/") == {"素材": None}, "等待结果期间出现了额外目录")
    batches = listing(step, key, "././素材", literal=True)
    batch, = batches
    check(re.fullmatch(r"批次-[1-9][0-9]*", batch) and batches[batch] is None, batches)
    base = "素材/" + batch
    sizes = {k: len(v) for k, v in files.items()}
    size = sum(sizes.values())
    check(listing(step, key, "/" + base) == sizes, "批次内容与本回合附件不符")
    usage(step, key, None, len(files), 2, size)
    usage(step, key, "素材", len(files), 1, size)
    usage(step, key, base, len(files), 0, size)
    name = next(iter(files))
    path = base + "/" + name
    check(listing(step, key, path, directory=False) == {name: sizes[name]}, path)
    usage(step, key, "./" + path, 1, 0, sizes[name], literal=True)
    return base


def restart(step, jobs):
    row = step("restart-workspace", "restarted")
    check(row["stations"] == 1 and row["jobs"] == jobs and not row["uploads"] and step.runs == 2, row)
    worker, = step("runtime-status")["stations"]
    check(worker["process"] and worker["connected"] and worker["slot"] == 2
          and worker["outstanding"] == bool(jobs), worker)


def observe_result(step, key, other, name):
    path = "成果/" + name
    check(listing(step, key) == {"素材": None, "成果": None}, "成果目录缺失")
    contents = listing(step, key, "成果")
    check(list(contents) == [name] and contents[name] > 0, contents)
    size = contents[name]
    check(listing(step, key, path, directory=False) == contents, path)
    usage(step, key, "成果", 1, 0, size)
    usage(step, key, path, 1, 0, size)
    usage(step, key, "/", len(FILES) + 1, 3, INPUT_SIZE + size)
    deny(step, other, ["ls", path, "--json"])
    deny(step, other, ["du", "成果", "--json"])
    return size


def run_tasks(step, checkpoint):
    check(step("station-mode", mode="multi")["slot"] == 1, "初始站点错误")
    pack, paths = submit_message(step, "codex", FILES, "请打包这两份资料")
    verify, inputs = submit_message(step, "claude", OTHER, "请核对这份资料的校验值")
    before = checkpoint.read_bytes()
    empty(step, pack)
    deny(step, pack, ["ls", "../其他"])
    deny(step, pack, ["du", "--unknown"])
    deny(step, pack, ["ls", "素材", "成果"])
    check(before == checkpoint.read_bytes() and not step("runtime-status")["stations"], "空目录查询产生了副作用")

    archive = [*SECOND, "run", "ZIP打包", *paths, "--bg"]
    start = pc(step, pack, archive, "submitted")
    check(start["slot"] == 2 and start["requests"] == ["put", "put", "run"], start)
    digest = hashlib.sha256(OTHER["核对.txt"]).hexdigest()
    checksum = [*SECOND, "run", "文件校验", *inputs, digest]
    hashed = pc(step, verify, checksum, "completed")
    check(hashed["slot"] == 2 and digest in hashed["result"], hashed)
    before = checkpoint.read_bytes()
    batch = materials(step, pack, FILES)
    separate = materials(step, verify, OTHER)
    check(batch != separate, "两个回合共用批次")
    deny(step, verify, ["ls", batch, "--json"])
    deny(step, pack, ["du", separate, "--json"])
    deny(step, dict(pack, handle=verify["handle"]), ["ls", "--json"])
    deny(step, dict(pack, thread=verify["thread"]), ["du", "--json"])
    deny(step, pack, ["ls", "成果", "--json"])
    empty(step, pack, default=True)
    pc(step, pack, ["pc", "ls", batch, "--json"])
    check(checkpoint.read_bytes() == before, "查看素材改写了历史")
    step("file-unlink")
    deny(step, pack, ["ls", "--json"])
    deny(step, verify, ["du", "--json"])
    step("file-link")
    restart(step, 1)
    check(materials(step, pack, FILES) == batch, "管理进程重启后批次发生变化")
    print("1. 二号站同时处理两个回合。各自只能查看自己的附件，切换站点、撤权和错配回执均未泄露文件。")

    done = pc(step, pack, [*SECOND, "wait", start["job"]], "completed")
    check(done["job"] == start["job"] and done["slot"] == 2 and done["requests"][-1] == "get", done)
    name = f"packed-{done['job']}.zip"
    before = checkpoint.read_bytes()
    size = observe_result(step, pack, verify, name)
    check(checkpoint.read_bytes() == before, "查看成果改写了历史")
    restart(step, 0)
    check(observe_result(step, pack, verify, name) == size, "重启后成果大小发生变化")
    print(f"2. 收取任务后看到 {size} 字节的 ZIP。两次管理进程重启均保留二号站，任务各提交一次。")
    return (pack, done, archive), (verify, hashed, checksum), name, size


def claim(step, pack, verify, name, size):
    empty(step, pack[0])
    deny(step, pack[0], ["ls", "成果/" + name, "--json"])
    check(not step("runtime-status")["stations"], "冷启动后查询重建了站端文件")
    offer = answer(step, pack)
    check(offer["file"]["name"] == name and offer["file"]["status"] == "offered"
          and offer["file"]["size"] == size, offer)
    reply = message(step, "claim", PEER, "reply", text="/取 " + name)
    check(reply["to"] == PEER and reply["attachment"]["name"] == name, "收件人或文件名有误")
    raw = base64.b64decode(reply["attachment"]["data"], validate=True)
    check(len(raw) == size, "领取长度与站点统计不同")
    with zipfile.ZipFile(io.BytesIO(raw)) as package:
        check(sorted(package.namelist()) == sorted(FILES) and all(package.read(k) == v for k, v in FILES.items()),
              "领取内容与原始附件不符")
    delivery(step, reply["receipt"], PEER, "ack")
    check("file" not in answer(step, verify), "校验答复带出了其他回合的附件")
    deny(step, pack[0], ["du", "--json"])
    step("dispatch-peek", "error")
    live, route = step("runtime-status"), step("status")
    stats = live["assistant"]["stats"]
    check(not live["stations"] and stats["submissions"] == 0 and stats["recovered"] == 2
          and not route["pending"] and not route["notices"] and route["slot"] == 1, (live, route))


def unpack(step, agent, name, data):
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w") as zipout:
        zipout.writestr(zipfile.ZipInfo("内层/汇总.txt"), data)
    key, paths = submit_message(step, agent, {name: buf.getvalue()}, "请解包并取回汇总")
    task = pc(step, key, [*SECOND, "run", "ZIP解包", *paths], "completed")
    check(task["task"] == "ZIP解包" and task["slot"] == 2 and "get" not in task["requests"], task)
    base = unpacked_path(task, 1, len(data)) + "内层/"
    check(listing(step, key, base) == {"汇总.txt": len(data)}, base)
    usage(step, key, base, 1, 0, len(data))
    return key, task["job"], base + "汇总.txt", data


def get_member(step, task, destination):
    key, job, path, data = task
    name = destination.rsplit("/", 1)[-1] or "汇总.txt"
    argv = [*SECOND, "get", path, destination]
    got = pc(step, key, argv, "pc-get")
    trace = ["get", "xfer.pc", "want", "sum"] if len(data) > 256 << 10 else ["get"]
    check(got["job"] == job and got["slot"] == 2 and got["name"] == name and got["size"] == len(data)
          and got["sha256"] == hashlib.sha256(data).hexdigest() and got["path"] == path
          and got["exit_code"] == 0 and got["stdout"] and got["requests"] == trace, got)
    deny(step, key, ["get", path])
    return key, path, name, data


def extract(step, checkpoint):
    check(step("station-mode", mode="multi")["slot"] == 1, "初始站点错误")
    connection = dict(environments=["ws01"], config=dict(outAuto=False))
    ready = step("bridge-tick", tick=dict(connection=connection))
    check(ready["state"] == "running" and not ready["why"], ready)
    first = unpack(step, "claude", "原始资料.zip", "第一份合成汇总。\n".encode())
    large = b"".join(f"Row {i:05d} - sample text.\n".encode("ascii") for i in range(12_288))
    check(len(large) == 300 << 10, "大文本样本长度错误")
    other = unpack(step, "codex", "说明.zip", large)
    key, _, path, _ = first
    check(path != other[2], "解包任务共用了路径")
    before = checkpoint.read_bytes()
    deny(step, key, ["get", other[2]])
    deny(step, other[0], ["get", path])
    deny(step, key, ["get", path, "data/transfer/out/汇总.csv"])
    deny(step, key, ["get", path, "data/transfer/in/汇总.txt"])
    pc(step, key, ["pc", "get", path])
    check(before == checkpoint.read_bytes(), "拒绝取件时改写了历史")
    step("file-unlink")
    deny(step, key, ["get", path])
    step("file-link")
    restart(step, 0)
    return get_member(step, first, "data/transfer/out/核对后的汇总.txt"), get_member(step, other, "data/transfer/out/")


def collect_members(step, members):
    for key, path, name, data in members:
        deny(step, key, ["get", path])
        completed = step("assistant", id=key["id"], assistant=dict(use_result=True))
        check(completed["steps"] == ["wait", "after"] and completed["next"] == "completed"
              and all(completed[k] == v for k, v in key.items()), completed)
        step("advance", "flushed", seconds=3)
        offer = step("dispatch-peek", "outbox")
        check(offer["to"] == PEER and offer["request"] == key["id"] and offer["file"]["name"] == name
              and offer["file"]["size"] == len(data) and offer["file"]["status"] == "offered", offer)
        step("ack", id=offer["id"])
        reply = message(step, "get-" + key["id"], PEER, "reply", text="/取 " + name)
        check(reply["to"] == PEER and reply["attachment"]["name"] == name
              and base64.b64decode(reply["attachment"]["data"], validate=True) == data, "取回的文本不属于原任务")
        delivery(step, reply["receipt"], PEER, "ack")
    step("dispatch-peek", "error")
    live, route = step("runtime-status"), step("status")
    stats = live["assistant"]["stats"]
    check(not live["stations"] and not route["pending"] and not route["notices"]
          and stats["recovered"] == 2 and not stats["submissions"], (live, route))


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="folder-", dir=root) as tmp:
        folder = Path(tmp)
        store = folder / "state"
        with supervised(binary, folder, store) as step:
            requests = run_tasks(step, store / "session.json")
            count = step.count
        with station(binary, folder, store) as step:
            claim(step, *requests)
            count += step.count
        print("3. 整站冷启动后在线目录为空，原私聊仍能领取已收取的 ZIP，长度和内容均已核对。")
        unpacked = folder / "unpacked"
        with supervised(binary, folder, unpacked) as step:
            members = extract(step, unpacked / "session.json")
            count += step.count
        with station(binary, folder, unpacked) as step:
            collect_members(step, members)
            count += step.count
        print("4. 管理进程重启后从原站取回同名文本，小文件直接取回，300 KiB 文件分块校验。整站重启后均已领取。")
    return count, 4


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-folder-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
