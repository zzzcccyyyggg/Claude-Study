"""Check five synthetic pointer tracks and a static, in-memory test panel."""

import base64
import json
import os
from pathlib import Path
import struct
import subprocess
import sys
import tempfile
import zlib

sys.dont_write_bytecode = True
from bootstrap import check
from demo import build


def example():
    window = dict(x=130, y=-40, w=800, h=600)
    points = [[415, -5], [350, 30], [908, 449], [680, 503], [240, -2]]
    tracks = [[[0, 0]] + [point] * 9 for point in points]
    return dict(op="calibrate", calibration=dict(window=window, tracks=tracks))


def panel(*texts, width=800):
    def block(kind, data):
        return struct.pack(">I", len(data)) + kind + data + struct.pack(">I", zlib.crc32(kind + data))

    header = [dict(x0=260, y0=25, x1=323, y1=44, score=.99, text="主控")]
    lines, evidence = [], []
    rows = [bytearray([232]) * width for _ in range(600)]
    for i, text in enumerate(texts):
        top = 100 + i * 65
        for row in rows[top:top + 41]:
            row[272:451] = b"\xff" * 179
        lines.append(dict(x0=284, y0=top + 10, x1=433, y1=top + 31, score=.99, text=text))
        evidence.append(dict(index=i, copied=text))
    raster = b"".join(b"\x00" + r for r in rows)
    image = (b"\x89PNG\r\n\x1a\n" + block(b"IHDR", struct.pack(">IIBBBBB", width, 600, 8, 0, 0, 0, 0))
             + block(b"IDAT", zlib.compress(raster)) + block(b"IEND", b""))
    return dict(png=base64.b64encode(image).decode("ascii"), header=header, lines=lines, evidence=evidence)


def exercise(binary, root):
    count = 0
    env = dict(os.environ, TEMP=str(root), TMP=str(root), TMPDIR=str(root))

    def session(*events):
        nonlocal count
        proc = subprocess.run([binary, "-offline-zones-store", root / "state"], cwd=root, env=env,
                              input=b"".join(json.dumps(e).encode() + b"\n" for e in events),
                              stdout=subprocess.PIPE, check=True, timeout=45)
        replies = [json.loads(line) for line in proc.stdout.splitlines()]
        check(len(replies) == len(events), "缺少站端回复")
        count += len(events)
        return replies

    query = dict(op="calibration")
    moved = dict(op="calibration", calibration=dict(window=dict(x=-200, y=100, w=800, h=600)))
    old = dict(op="observe", id="old", panel=panel("已有气泡"))
    timeout = example()
    timeout["calibration"]["tracks"][1] = [[310, 138]] * 361
    fresh, before, saved, relocated, denied, baseline = session(query, old, example(), moved, timeout, old)
    check(not fresh["calibrated"] and before["action"] == "error", (fresh, before))
    check(saved["elapsed_ms"] == 16250 and saved["points"]["title"] == [285, 35], saved)
    check(relocated["msg_bbox"] == [20, 170, 578, 589] and relocated["numbers"] == saved["numbers"], relocated)
    check("90 秒" in denied.get("error", "") and baseline["alignment"] == "first" and not baseline["items"], denied)
    print("1. 按五点校准，平移后保留相对位置。第二次采样超时，原配置和首屏仍然有效。")

    resized = dict(op="observe", id="resized", panel=panel("已有气泡", width=801))
    tick = dict(op="bridge-tick", tick=dict(panel=panel("已有气泡", "@codex 测试"), failed=["项目组"]))
    loaded, bad, observed = session(query, resized, tick)
    check(loaded["window"] == saved["window"] and loaded["points"] == saved["points"], loaded)
    check("重新校准" in bad.get("error", ""), bad)
    item, = observed["items"]
    check(item["action"] == "forward" and item["agent"] == "codex" and item["body"] == "测试", observed)
    print("2. 重启后拒绝宽度变化的图像。尺寸匹配时，合成聊天图只转交新增的一条消息。")

    active, repeat, status = session(query, tick, dict(op="status"))
    check(active == loaded and not repeat["items"] and status["pending"] == 1, (active, repeat, status))
    print("3. 再次重启，重复画面未重复转交。")
    return count


def main():
    with tempfile.TemporaryDirectory(prefix="calibration-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count = exercise(binary, root)
    print(f"通过 {count} 次离线交互和两次进程重启，临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
