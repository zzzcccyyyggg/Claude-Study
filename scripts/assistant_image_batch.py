"""Run one image batch and claim both converted pictures in the original private chat."""

import base64
import hashlib
import json
import os
from pathlib import Path
import struct
import sys
import tempfile
import zlib

sys.dont_write_bytecode = True
from assistant_multi_get import OTHER, denied, idle
from assistant_pc import pc, submit_message
from bootstrap import check, reply_notice
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL, message
from results import delivery
from turns import transfer


SECOND = ["pc", "--站", "2"]
SHAPES = {"横图.png": (64, 32), "竖图.png": (32, 48)}
TAG = b"synthetic-image-batch"


def png(width, height):
    """Create a real RGBA input with opaque, translucent and transparent areas."""
    def chunk(kind, body):
        return struct.pack(">I", len(body)) + kind + body + struct.pack(">I", zlib.crc32(kind + body))

    rows = bytearray()
    for y in range(height):
        rows.append(0)
        for x in range(width):
            rows.extend((x * 3, y * 4, 125, (0, 128, 255)[x * 3 // width]))
    header = struct.pack(">IIBBBBB", width, height, 8, 6, 0, 0, 0)
    return (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", header) + chunk(b"tEXt", b"Comment\x00" + TAG)
            + chunk(b"IDAT", zlib.compress(rows)) + chunk(b"IEND", b""))


def check_jpeg(raw, source, job):
    check(len(raw) == job["size"] and hashlib.sha256(raw).hexdigest() == job["sha256"], job["name"])
    check(raw.startswith(b"\xff\xd8") and raw.endswith(b"\xff\xd9") and TAG not in raw, "JPEG 首尾或元数据异常")
    # Walk the baseline JPEG header. A renamed PNG or the other task's
    # picture cannot pass the frame size and scan checks.
    pos, frame = 2, None
    while pos + 4 <= len(raw) - 2:
        marker, size = struct.unpack_from(">HH", raw, pos)
        end = pos + 2 + size
        check(marker >> 8 == 255 and size >= 2 and end <= len(raw) - 2, "JPEG 段长度异常")
        if marker == 0xFFC0:
            check(frame is None and size >= 8, "JPEG 帧头异常")
            bits, height, width, channels = struct.unpack_from(">BHHB", raw, pos + 4)
            check(bits == 8 and channels == 3 and size == 8 + 3 * channels, "JPEG 颜色分量异常")
            frame = width, height
        if marker == 0xFFDA:
            check(frame == SHAPES[source] and end < len(raw) - 2, "JPEG 尺寸或扫描数据不符")
            return
        pos = end
    raise RuntimeError("JPEG 缺少扫描数据")


def convert(step, checkpoint):
    check(step("station-mode", mode="multi")["slot"] == 1, "初始站点错误")
    contacts = [dict(name=PEER, agent="claude"), dict(name=OTHER, agent="codex")]
    step("roster", roster=dict(contacts=contacts))
    ready = step("bridge-tick", tick=dict(connection=dict(environments=["ws01"], config=dict(outAuto=False))))
    check(ready["state"] == "running" and not ready["why"], ready)
    images = {name: png(*shape) for name, shape in SHAPES.items()}
    key, paths = submit_message(step, "claude", images, "把两张图都转成 JPG")
    run = ["run", "图片批量", "转格式", "jpg", *paths]
    args = [*SECOND, *run]
    before = checkpoint.read_bytes()
    pc(step, key, args[:-1])
    pc(step, key, [*SECOND, "run", "图片批量", "转格式", "gif", *paths])
    pc(step, key, [*args[:-1], "data/transfer/in/未上传.png"])
    pc(step, key, ["pc", "--站", "3", *run])
    pc(step, dict(key, handle="other-terminal"), args)
    check(checkpoint.read_bytes() == before, "被拒绝的批次改写了历史")
    step("file-unlink")
    pc(step, key, args)
    step("file-link")
    live = step("runtime-status")
    check(not live["stations"] and not live["files"]["results"], "失败的请求启动了任务或留下了成果")
    done = pc(step, key, args, "completed")
    jobs = done["jobs"]
    check(done["task"] == "图片转格式" and done["slot"] == 2 and done["exit_code"] == 0
          and [j["source"] for j in jobs] == paths and len({j["job"] for j in jobs}) == 2, done)
    for item in jobs:
        trace = item["requests"]
        check(item["state"] == "done" and item["name"] == "image-" + item["job"] + ".jpg"
              and trace[:2] == ["put", "run"] and trace[-1] == "get" and set(trace[2:-1]) <= {"wait"}, item)
    pc(step, key, args)
    listed = pc(step, key, [*SECOND, "jobs"], "jobs")
    rows = listed["jobs"]
    check(listed["slot"] == 2 and len(rows) == len(jobs) and {v["id"] for v in rows} == {j["job"] for j in jobs}
          and all(v["task"] == "图片转格式" and v["state"] == "done" for v in rows), listed)
    live = step("runtime-status")
    worker, = live["stations"]
    check(worker["slot"] == 2 and worker["process"] and worker["connected"] and not worker["outstanding"]
          and live["files"]["results"] == 2 and live["assistant"]["stats"]["submissions"] == 1, live)
    return key, jobs


def present(step, key, jobs):
    live = step("runtime-status")
    check(not live["stations"] and live["files"]["results"] == 2 and "assistant" not in live, live)
    task, = step("assistant-status")["items"]
    check(task["id"] == key["id"] and task["has_result"] and not task["can_compute"], task)
    done = step("assistant", id=key["id"], assistant=dict(use_result=True))
    check(done["next"] == "completed" and done["steps"] == ["wait", "after"]
          and all(done[k] == v for k, v in key.items()), done)
    step("advance", "flushed", seconds=3)
    first = step("dispatch-peek", "outbox")
    check(first["request"] == key["id"] and first["to"] == PEER and "attachment" not in first
          and first["file"]["status"] == "offered" and first["file"]["media"] == "image"
          and first["file"]["name"] == jobs[0]["name"] and first["file"]["size"] == jobs[0]["size"]
          and "/取 " + jobs[0]["name"] in first["parts"][-1], first)
    step("ack", id=first["id"])
    second = step("dispatch-peek", "notice")
    check(second["kind"] == "output" and second["to"] == PEER and "attachment" not in second
          and second["id"] != first["id"] and "/取 " + jobs[1]["name"] in second["parts"][-1], second)
    step("ack", id=second["id"])
    step("dispatch-peek", "error")
    live = step("runtime-status")
    check(not live["stations"] and not live["files"]["results"] and not live["assistant"]["stats"]["submissions"]
          and live["assistant"]["stats"]["recovered"] == 1, live)


def migrate(lab, store, target, jobs):
    folder = store.parent / "bridge"
    before = tree(store)
    count = transfer(lab, "bridge-export", store, folder)
    files = tree(folder)
    check(count == len(files) and tree(store) == before, "导出改变了原仓或文件数量不符")
    meta = json.loads(files["snapshot.json"])
    outputs = meta["outputs"]
    check(not meta.get("claims") and not json.loads(files[".wxbridge/sendq.json"])
          and sorted(r["name"] for r in outputs) == sorted(j["name"] for j in jobs), "待领图片清单不符")
    for source, job in zip(SHAPES, jobs):
        row, = [r for r in outputs if r["name"] == job["name"]]
        check(row["owners"] == [PEER] and row["state"] == "offered" and row["once"]
              and row["sha256"] == job["sha256"], row)
        check_jpeg(files["data/transfer/out/" + job["name"]], source, job)
    check(transfer(lab, "bridge-import", folder, target) == count and tree(folder) == files, "迁移目录发生变化")


def claim(step, source, job):
    name = job["name"]
    denied(step, "other-" + source, OTHER, name)
    reply = message(step, "take-" + source, PEER, "reply", text="/取 " + name)
    check(reply["to"] == PEER and reply["file"]["status"] == "queued" and reply["file"]["media"] == "image"
          and reply["attachment"]["name"] == name, "图片领取对象或文件名有误")
    check_jpeg(base64.b64decode(reply["attachment"]["data"], validate=True), source, job)
    denied(step, "repeat-" + source, PEER, name)
    return reply["receipt"]


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="images-", dir=root) as tmp:
        work = Path(tmp)
        lab = Lab(binary, work)
        target = work / "restored"
        with tempfile.TemporaryDirectory(dir=work) as original:
            store = Path(original) / "source"
            with lab.session(NORMAL, store) as step:
                key, jobs = convert(step, store / "session.json")
            print("1. 原私聊提交两张不同尺寸的 PNG。二号站分配两个任务号，逐张转成 JPEG。")
            with lab.session(NORMAL, store) as step:
                present(step, key, jobs)
            migrate(lab, store, target, jobs)
        check(not Path(original).exists(), "原仓或中转目录仍存在")
        print("2. 冷启动后按输入顺序给出两条领取提示。迁移通信区并移除原目录，核对两张图片的归属与摘要。")
        first, second = SHAPES
        with lab.session(NORMAL, target) as step:
            idle(step)
            receipt = claim(step, second, jobs[1])
        with lab.session(NORMAL, target) as step:
            idle(step)
            denied(step, "repeat-after-restart", PEER, jobs[1]["name"])
            other = claim(step, first, jobs[0])
            check(receipt != other, "两个任务共用了领取回执")
            for rid in (other, receipt):
                wrong = delivery(step, rid, OTHER, "unconfirmed")
                check(wrong["state"]["reason"] == "wrong-chat", wrong)
                check(delivery(step, rid, PEER, "ack")["id"] == rid, "回执编号不符")
                delivery(step, rid, PEER, "error")
            journal = message(step, "history", PEER, "reply", text="/文件")["text"]
            reply_notice(step, PEER, journal)
            check(all(j["name"] in journal for j in jobs) and journal.count("已发出") == 2, journal)
            status = step("status")
            check(not status["notices"] and not status["pending"], status)
        print("3. 原私聊先领竖图，重启后再领横图。尺寸和摘要均与各自任务一致，另一私聊和重复领取都被拒绝。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-images-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
