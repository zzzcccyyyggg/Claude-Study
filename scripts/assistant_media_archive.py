"""Exercise roster repair, image copy retry and a path-preserving station ZIP."""

import base64
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_components import switch
from assistant_folder import SECOND, deny, listing
from assistant_image_batch import SHAPES, TAG, png
from assistant_multi_get import OTHER, denied
from assistant_pc import answer, pc
from assistant_webp import check_pixels
from bootstrap import check, reply_notice
from chunks import PEER, station
from demo import build
from host_files import message
from reattach import supervised
from results import delivery
from workspace_resources import admin


MEMBERS = ["甲/原图.png", "乙/原图.png"]
BUBBLE = dict(media=True, ocr="/暂停")


def repair(step):
    switch(step, "ws02", "wxbridge", False)
    failed = step("admin", admin=dict(argv=["set-component", "ws02", "wxbridge", "on"],
                                     payload=dict(fail="sync-control")))
    check(not failed["ok"] and failed["changed"] and failed["code"] == 6
          and failed["trace"] == ["save", "sync-control"], failed)
    unavailable = message(step, "before", PEER, "drop", text="/状态")
    check(unavailable["reason"] == "unavailable", unavailable)
    contacts = [dict(name=PEER, agent="claude"), dict(name=OTHER, agent="codex")]
    roster = admin(step, "set-contacts ws02", dict(contacts=contacts))
    check(roster["contacts"] == 2 and roster["discarded"] == 0, roster)
    check(step("station-mode", mode="multi")["slot"] == 1, "初始站点错误")
    status = message(step, "after", OTHER, "reply", text="/状态")
    reply_notice(step, OTHER, status["text"])
    missing = message(step, "slow", PEER, "retry", **BUBBLE)
    info = missing["inbound"]
    check(missing["reason"] == "media-copy" and "text" not in missing and info["copies"] == 1
          and info["copy_wait_ms"] == 1500 and info["attempts"] == 0, missing)
    step("dispatch-peek", "error")


def upload(step):
    sources = []
    for i, (name, size) in enumerate(SHAPES.items()):
        mid = "fast" if i else "slow"
        fetch = dict(kind="file", name=name, data=base64.b64encode(png(*size)).decode("ascii"), ready_ms=2100)
        item = message(step, mid, PEER, "buffer", **BUBBLE, retried=bool(i), fetch=fetch)
        info = item["inbound"]
        check(info["copies"] == 2 and info.get("copy_wait_ms", 0) == i * 1500
              and info["attempts"] == 1 and info["name"] == name and info["prepared"]
              and info["elapsed_ms"] == 3000 and info["polls"] == 4 and "before" not in item, info)
        sources.append("data/transfer/in/" + name)
        duplicate = message(step, mid, PEER, "drop", **BUBBLE, fetch=fetch)
        check(duplicate["reason"] == "duplicate" and "inbound" not in duplicate, duplicate)
    # Both images were already stored. The second one's ten-second window
    # starts after its own upload, independent of earlier copy and fetch delays.
    check(not step("advance", "flushed", seconds=9)["items"], "说明到达前已转发")
    caption = "按甲乙分目录打包两张图片"
    message(step, "caption", PEER, "buffer", text="@codex " + caption)
    turn, = step("advance", "flushed", seconds=4)["items"]
    check(turn["peer"] == PEER and turn["work"] == "ws01" and turn["comm"] == "ws02"
          and turn["uploaded"] == turn["attachments"] == 2 and turn["agent"] == "codex"
          and turn["body"] == " ".join([caption, *sources]), turn)
    sent = step("assistant", id=turn["id"], assistant={})
    check(sent["next"] == "wait" and sent["steps"].count("send") == 1 and sent["can_compute"], sent)
    notice = step("dispatch-peek", "notice")
    check(notice["kind"] == "ack" and notice["request"] == turn["id"] and notice["to"] == PEER, notice)
    step("ack", id=notice["id"])
    return {k: sent[k] for k in ("id", "handle", "thread")}, sources


def pack(step):
    key, sources = upload(step)
    paths = ["素材/" + m for m in MEMBERS]
    sizes = []
    for source, path in zip(sources, paths):
        result = pc(step, key, [*SECOND, "put", source, path], "pc-put")
        size, = result["sizes"]
        check(result["paths"] == [path] and result["requests"] == ["put"] and size > 0, result)
        sizes.append(size)
    check(listing(step, key, "素材") == {"甲": None, "乙": None}, "暂存目录不匹配")
    deny(step, key, ["run", "ZIP打包", paths[0], paths[0]])
    deny(step, key, ["run", "ZIP打包", paths[0], "素材/丙/原图.png"])
    command = [*SECOND, "run", "ZIP打包", *reversed(paths), "--bg"]
    start = pc(step, key, command, "submitted")
    check(start["requests"] == ["run"] and start["slot"] == 2, start)
    restart = step("restart-workspace", "restarted")
    check(restart["jobs"] == restart["stations"] == 1, restart)
    result = pc(step, key, [*SECOND, "wait", start["job"]], "completed")
    trace = result["requests"]
    check(result["job"] == start["job"] and result["state"] == "done" and step.runs == 1
          and result["slot"] == 2 and set(trace[:-1]) == {"wait"} and trace[-1] == "get", result)
    return (key, result, command), sizes


def collect(step, request, sizes):
    offer = answer(step, request)["file"]
    name = "packed-" + request[1]["job"] + ".zip"
    check(offer["name"] == name and offer["status"] == "offered", offer)
    denied(step, "wrong", OTHER, name)
    claim = message(step, "right", PEER, "reply", text="/取 " + name)
    raw = base64.b64decode(claim["attachment"]["data"], validate=True)
    check(claim["to"] == PEER and claim["attachment"]["name"] == name and len(raw) == offer["size"], name)
    with zipfile.ZipFile(io.BytesIO(raw)) as package:
        check(package.namelist() == MEMBERS[::-1], "同名文件丢失或目录、顺序不匹配")
        for member, size, (w, h) in zip(MEMBERS, sizes, SHAPES.values()):
            content = package.read(member)
            check(len(content) == size and TAG not in content, member)
            rgba = [(x * 3, y * 4, 125, (0, 128, 255)[x * 3 // w]) for y in range(h) for x in range(w)]
            check_pixels(content, member, w, h, rgba)
    delivery(step, claim["receipt"], OTHER, "unconfirmed")
    delivery(step, claim["receipt"], PEER, "ack")
    denied(step, "again", PEER, name)
    step("dispatch-peek", "error")


def failed_copy(step):
    message(step, "unreadable", PEER, "retry", **BUBBLE)
    failed = message(step, "unreadable", PEER, "reply", **BUBBLE)
    check(failed["reason"] == "not-fetched" and failed["inbound"]["copies"] == 2
          and failed["inbound"]["attempts"] == 0 and "重发" in failed["text"], failed)
    reply_notice(step, PEER, failed["text"])
    message(step, "unreadable", PEER, "drop", **BUBBLE)
    step("dispatch-peek", "error")
    state = step("status")
    check(state["mode"] == "auto" and not state["pending"] and not state["notices"], state)


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="copies-", dir=root) as tmp:
        folder = Path(tmp)
        store = folder / "session"
        with station(binary, folder, store) as step:
            repair(step)
            count = step.count
            print("1. 微信桥开关应用失败。保存名单后恢复通信，首张图复制未完成时退出。")
        with supervised(binary, folder, store) as step:
            request, sizes = pack(step)
            count += step.count
            print("2. 恢复首张图，第二张也重试一次。两张图连同说明交给隔离区，二号站按目录打包。")
        with station(binary, folder, store) as step:
            collect(step, request, sizes)
            failed_copy(step)
            count += step.count
            print("3. 重启后原私聊领回 ZIP，核对目录、顺序和每个像素。连续两次失败只提示一次。")
    return count, 3


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-media-archive-") as tmp:
        work = Path(tmp).resolve()
        executable = work / ("station.exe" if os.name == "nt" else "station")
        build(executable)
        events, sessions = exercise(executable, work)
    print(f"通过 {events} 次交互和 {sessions} 个外层会话，临时目录已清理。")
