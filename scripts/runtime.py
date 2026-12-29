"""Follow one attachment from a saved conversation to a separate station process."""

import base64
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from bootstrap import check
from chunks import PEER, station
from demo import build


def exercise(binary, root):
    def clean():
        check(not list(root.glob("wscompute-xfer-*")), "通信区临时文件未清理")
        check(not list(root.glob("zones-slot-*")), "旧算力站仍有临时目录")

    old = dict(side="L", text="此前的问题")
    answer = dict(side="R", text="上一轮的回答")
    raw = "Only the new attachment belongs in this ZIP.\n".encode("utf-8")
    note = dict(side="L", text="@codex 请打包这份附件")
    name = "新材料.txt"
    attachment = dict(side="L", ocr=name, attachment=dict(name=name, data=base64.b64encode(raw).decode()))
    state = root / "会话"
    total = 0
    with station(binary, root, state) as step:
        check(not step("runtime-status")["stations"], "建立基线时不应启动算力站")
        # A malformed row in an otherwise valid saved list is ignored.
        seen = step("seen-load", seen=dict(title=PEER, bubbles=[old, {}, answer]))
        check(seen["known"] and seen["count"] == 2, seen)
        step("seen-load", seen=dict(title="项目组(3)", group=True, bubbles=[]))
        step("seen-load", "error", seen=dict(title=PEER, bubbles=[]))
        step("seen-export", "error", seen=dict(title="项目组", group=True))
        snapshot = step("seen-export", seen=dict(title=PEER))
        check(snapshot["bubbles"] == [old, answer], snapshot)
        total += step.count
    clean()
    print("1. 从历史气泡建立私聊和群聊基线，旧消息未派发，重复载入被拒绝。")

    with station(binary, root, state) as step:
        check(step("seen-export", seen=dict(title=PEER)) == snapshot, "重启后旧记录发生变化")
        screen = dict(title=PEER, rows=[old, answer, attachment, note])
        items = []
        for _ in range(3):
            tick = step("bridge-tick", tick=dict(elapsed_ms=1000, screen=screen))
            items.extend(tick["items"])
        check([x["action"] for x in items] == ["buffer", "buffer"], items)
        check(len(step("seen-export", seen=dict(title=PEER))["bubbles"]) == 4, tick)
        task, = step("advance", "flushed", seconds=4)["items"]
        check(task["action"] == "forward" and task["uploaded"] == 1, task)
        rid = task["id"]
        folder_bytes = [p.read_bytes() for p in root.glob("wscompute-xfer-*/in/*") if p.is_file()]
        check(folder_bytes == [raw], "输入目录中有缺失或重复附件")
        check(step("assistant", id=rid, assistant={})["can_compute"], task)
        ack = step("dispatch-peek", "notice")
        step("ack", id=ack["id"])
        submitted = step("compute", "submitted", id=rid, task="ZIP打包", mode="background")
        view = step("runtime-status")
        worker, = view["stations"]
        check(view["transfer"]["connected"] and view["assistant"]["connected"], view)
        check(view["assistant"]["active"] == 1 and view["assistant"]["stats"] ==
              dict(calls=5, submissions=1, recovered=0), view)
        check(worker["slot"] == 1 and worker["process"] and worker["connected"] and worker["outstanding"], view)
        check(len(list(root.glob("zones-slot-*"))) == 1, view)
        check(view["files"]["disk"] and view["files"]["in"] == 1 and view["files"]["bytes"] == len(raw), view)
        step("file-unlink")
        revoked = step("runtime-status")
        check("files" not in revoked and "transfer" not in revoked, "撤权后仍然报告文件目录")
        step("file-link")
        job = step("wait", "completed", id=submitted["job"])
        after = step("runtime-status")
        check(job["id"] == rid and after["files"]["results"] == 1 and
              not after["stations"][0]["outstanding"], after)

        step("assistant", id=rid, assistant=dict(use_result=True))
        step("advance", "flushed", seconds=3)
        offer = step("dispatch-peek", "outbox")
        check(offer["file"]["status"] == "offered", offer)
        total += step.count
    clean()
    print("2. 两条新气泡合并为一个请求，核对磁盘上的入件字节，独立站端完成打包。")

    with station(binary, root, state) as step:
        view = step("runtime-status")
        check(not view["stations"] and view["files"]["results"] == 1, view)
        check(view["transfer"]["connected"] and "assistant" not in view, view)
        check(step("dispatch-peek", "outbox") == offer, "待发文件没有保留原回执")
        step("ack", id=offer["id"])
        check(step("runtime-status")["files"]["results"] == 0, "确认后没有释放临时出件")
        claim = step("message", "reply", message=dict(
            id="fetch", title=PEER, side="L", text="/取 " + offer["file"]["name"]))
        with zipfile.ZipFile(io.BytesIO(base64.b64decode(claim["attachment"]["data"], validate=True))) as z:
            check(z.namelist() == [name] and z.read(name) == raw, "领取到错误文件")
        step("verify-delivery", "ack", id=claim["receipt"],
             delivery=[dict(title=PEER, checks=[dict(changed=True, cleared=True)])])
        check(step("status")["pending"] == 0, "仍有待办")
        total += step.count
    clean()
    print("3. 恢复未确认答复时没有重启站端。私聊领取的 ZIP 内容一致，退出后临时目录已清理。")
    return total


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-runtime-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        print(f"通过 {exercise(binary, root)} 次交互和两次重启。")
