"""Check WebP intake, station conversion and delivery in the original private chat."""

import base64
import hashlib
import os
from pathlib import Path
import struct
import sys
import tempfile
import zlib

sys.dont_write_bytecode = True
from assistant_image_batch import SECOND, present
from assistant_multi_get import OTHER, denied, idle
from assistant_pc import pc, submit_message
from bootstrap import check, reply_notice
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL, message
from results import delivery


# Tiny synthetic rasters encoded once with Pillow 12.3 / libwebp 1.6.
# VP8: RGB=(t+10,t+64,t+96), t=12+16*x+24*y, quality=95, method=4.
# VP8L: the six RGBA tuples in REFERENCE, lossless=True.
# The test itself uses only the Python standard library.
LOSSY, LOSSLESS = "色阶.webp", "透明.webp"
SAMPLES = {
    LOSSY: base64.b64decode(
        "UklGRkgAAABXRUJQVlA4IDwAAABwAgCdASoEAAMAAIAIJZgCdLoB+AH4gAMyrEZg"
        "AP7qX+Zffb/HKOf/3OAuaD3+CH/8Gd8h+DO/8EEAAAA="),
    LOSSLESS: base64.b64decode(
        "UklGRlAAAABXRUJQVlA4TEQAAAAvAkAAEC9AJEBCp1p961oXKWrbBurFp+9CH5lh"
        "UdA2CnRWXkA2UgmybYq2+0M9APh+d9K3mz0Mato2YEOdfzk1ov+xXg=="),
}
BMP = base64.b64decode("Qk0+AAAAAAAAADYAAAAoAAAAAgAAAAEAAAABABgAAAAAAAgAAADEDgAAxA4AAAAAAAAAAAAAllwMMtLSAAA=")

# Independent decoded references, in row order. Compare VP8 with its
# decoded image rather than the pre-compression RGB values.
REFERENCE = {
    LOSSY: (4, 3, [
        (23, 77, 108), (39, 93, 125), (54, 108, 140), (70, 124, 156),
        (47, 101, 133), (62, 116, 148), (78, 132, 164), (94, 148, 179),
        (70, 124, 156), (85, 139, 171), (102, 156, 188), (117, 171, 203),
    ]),
    LOSSLESS: (3, 2, [
        (0, 0, 0, 0), (222, 11, 35, 255), (3, 170, 50, 128),
        (70, 60, 235, 255), (255, 192, 17, 64), (23, 40, 75, 255),
    ]),
}


def paeth(left, up, diagonal):
    estimate = left + up - diagonal
    return min((left, up, diagonal), key=lambda v: abs(estimate - v))


def check_png(raw, source, job):
    """Decode the station's 8-bit non-interlaced RGB/RGBA PNG and check every pixel."""
    check(len(raw) == job["size"] and hashlib.sha256(raw).hexdigest() == job["sha256"], job["name"])
    width, height, want = REFERENCE[source]
    tolerance = 1 if source == LOSSY else 0  # Allow one level of YUV conversion rounding.
    check_pixels(raw, source, width, height, want, tolerance)


def check_pixels(raw, source, width, height, want, tolerance=0):
    check(raw.startswith(b"\x89PNG\r\n\x1a\n"), "成果缺少 PNG 文件头")
    channels = len(want[0])
    header = struct.pack(">IIBBBBB", width, height, 8, 2 if channels == 3 else 6, 0, 0, 0)
    pos, compressed = 8, bytearray()
    while True:
        check(pos + 12 <= len(raw), "PNG 数据块被截断")
        size, kind = struct.unpack_from(">I4s", raw, pos)
        end = pos + 8 + size
        data = raw[pos + 8:end]
        check(end + 4 <= len(raw) and zlib.crc32(kind + data) == struct.unpack_from(">I", raw, end)[0],
              "PNG 数据块长度或校验错误")
        if pos == 8:
            check(kind == b"IHDR" and data == header, (source, "PNG 尺寸或通道错误"))
        elif kind == b"IDAT":
            compressed.extend(data)
        else:
            check(kind == b"IEND" and not size and end + 4 == len(raw), "PNG 尾部或附加数据异常")
            break
        pos = end + 4

    stride = width * channels
    count = (stride + 1) * height
    decoder = zlib.decompressobj()
    rows = decoder.decompress(compressed, count + 1)
    check(len(rows) == count and decoder.eof and not decoder.unused_data, "PNG 像素数据长度错误")
    above = bytearray(stride)
    for y in range(height):
        offset = y * (stride + 1)
        method = rows[offset]
        check(method <= 4, "PNG 行滤镜无效")
        row = bytearray(rows[offset + 1:offset + 1 + stride])
        for i in range(stride):
            left = row[i - channels] if i >= channels else 0
            up = above[i]
            diagonal = above[i - channels] if i >= channels else 0
            delta = (0, left, up, (left + up) // 2, paeth(left, up, diagonal))[method]
            row[i] = (row[i] + delta) & 255
        for x in range(width):
            actual = tuple(row[x * channels:(x + 1) * channels])
            expected = want[y * width + x]
            check(max(abs(a - b) for a, b in zip(actual, expected)) <= tolerance,
                  (source, x, y, actual, expected))
        above = row


def convert(step):
    check(step("station-mode", mode="multi")["slot"] == 1, "初始站点错误")
    step("roster", roster=dict(contacts=[dict(name=PEER, agent="claude"), dict(name=OTHER, agent="codex")]))
    ready = step("bridge-tick", tick=dict(connection=dict(environments=["ws01"], config=dict(outAuto=False))))
    check(ready["state"] == "running" and not ready["why"], ready)
    for name, raw, reason in (("色样.bmp", BMP, "type"), ("改名.webp", BMP, "type"),
                              ("错名.bmp", SAMPLES[LOSSY], "name-ext-mismatch")):
        packet = dict(name=name, data=base64.b64encode(raw).decode("ascii"))
        refused = message(step, "reject-" + name, PEER, "reply", attachment=packet)
        check(refused["to"] == PEER and refused["reason"] == reason and refused["inbound"]["attempts"] == 0
              and "name" not in refused["inbound"], refused)
        reply_notice(step, PEER, refused["text"])

    def intake(op, *args, **kw):
        reply = step(op, *args, **kw)
        if "attachment" in kw.get("message", {}):
            check(reply["inbound"]["kind"] == "image" and reply["inbound"]["prepared"], reply)
        return reply

    key, paths = submit_message(intake, "claude", SAMPLES, "把两张图都转成 PNG")
    args = [*SECOND, "run", "图片批量", "转格式", "png", *paths]
    pc(step, dict(key, thread="ext-codex"), args)
    pc(step, key, [*args[:-1], "data/transfer/in/色样.bmp"])
    check(not step("runtime-status")["stations"], "被拒绝的请求启动了算力站")
    done = pc(step, key, args, "completed")
    jobs = done["jobs"]
    check(done["task"] == "图片转格式" and done["slot"] == 2 and done["exit_code"] == done["remaining"] == 0
          and [j["source"] for j in jobs] == paths and len({j["job"] for j in jobs}) == 2, done)
    for item in jobs:
        trace = item["requests"]
        check(item["state"] == "done" and item["job"] and item["name"] == "image-" + item["job"] + ".png"
              and trace[:2] == ["put", "run"] and trace[-1] == "get" and set(trace[2:-1]) <= {"wait"}, item)
    pc(step, key, args)
    live = step("runtime-status")
    worker, = live["stations"]
    check(worker["slot"] == 2 and worker["process"] and worker["connected"] and not worker["outstanding"]
          and live["files"]["results"] == 2 and live["assistant"]["stats"]["submissions"] == 1, live)
    return key, jobs


def claim(step, source, job):
    name = job["name"]
    denied(step, "other-" + source, OTHER, name)
    reply = message(step, "take-" + source, PEER, "reply", text="/取 " + name)
    check(reply["to"] == PEER and reply["file"]["status"] == "queued" and reply["file"]["media"] == "image"
          and reply["file"]["size"] == job["size"] and reply["attachment"]["name"] == name,
          "领取图片的会话、大小或文件名不符")
    check_png(base64.b64decode(reply["attachment"]["data"], validate=True), source, job)
    denied(step, "repeat-" + source, PEER, name)
    return reply["receipt"]


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="webp-", dir=work) as tmp:
        root = Path(tmp)
        lab = Lab(binary, root)
        store = root / "state"
        with lab.session(NORMAL, store) as step:
            key, jobs = convert(step)
        print("1. 微信通信区拒绝 BMP，接收两张 WebP。隔离区助手向二号站提交两个任务，取得两份 PNG。")
        with lab.session(NORMAL, store) as step:
            present(step, key, jobs)
        with lab.session(NORMAL, store) as step:
            idle(step)
            alpha = claim(step, LOSSLESS, jobs[1])
        print("2. 冷启动后原私聊先领无损图，核对 3 × 2 个像素及四级透明度。")
        with lab.session(NORMAL, store) as step:
            idle(step)
            denied(step, "repeat-after-restart", PEER, jobs[1]["name"])
            gradient = claim(step, LOSSY, jobs[0])
            check(gradient != alpha, "两张图共用了领取回执")
            for rid in (gradient, alpha):
                wrong = delivery(step, rid, OTHER, "unconfirmed")
                check(wrong["state"]["reason"] == "wrong-chat", wrong)
                check(delivery(step, rid, PEER, "ack")["id"] == rid, "领取回执编号错误")
                delivery(step, rid, PEER, "error")
            journal = message(step, "history", PEER, "reply", text="/文件")["text"]
            reply_notice(step, PEER, journal)
            check(all(j["name"] in journal for j in jobs) and journal.count("已发出") == 2, journal)
            status = step("status")
            check(not status["notices"] and not status["pending"], status)
        print("3. 再次启动后领取有损图，核对 4 × 3 个像素。另一私聊不能代领或确认，两份回执均只确认一次。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-webp-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
