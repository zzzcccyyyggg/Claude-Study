"""Pause a pending private delivery and migrate the two mode sequences offline."""

import base64
import io
import json
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND
from assistant_multi_get import OTHER, denied, idle
from assistant_pc import pc, submit_message
from bootstrap import check, reply_notice
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, Lab, NORMAL, message, panel
from results import delivery
from turns import transfer


FILES = {"说明.txt": "这是离线打包的说明。\n".encode(), "清单.csv": b"id,count\n12,34\n"}
COMM = "ws02"
REQUEST = "etc/workspace-mgr/wxbridge/ws02/mode.json"
HOME = "home/ws02/.wxbridge/"


def mode(row, current, requested, sequence, applied):
    expected = dict(comm=COMM, mode=current, requested=requested, sequence=sequence,
                    have_applied=applied is not None, applied=applied or 0,
                    pending=bool(requested) and (applied is None or sequence > applied))
    check(all(row[k] == v for k, v in expected.items()), (row, expected))


def desktop(step, answer, changed):
    result = step("bridge-pause", params=["--here"], answer=answer)
    check(result["code"] == 0 and result["changed"] is changed and "输入 y" in result["text"], result)
    if changed:
        check(result["mode"] == "auto" and "现在是：运行中" in result["text"], result)
    else:
        check(result["mode"] == "manual" and "没有改。还是人工模式。" in result["text"], result)


def blocked(step, mid, name):
    result = message(step, mid, PEER, "drop", text="/取 " + name)
    check(result["reason"] == "paused" and "attachment" not in result and "receipt" not in result, result)


def pack(step):
    mode(step("mode-status"), "auto", "", 0, None)
    check(step("station-mode", mode="multi")["slot"] == 1, "默认站点异常")
    step("roster", roster=dict(contacts=[dict(name=PEER, agent="claude"), dict(name=OTHER, agent="codex")]))
    check(step("bridge-tick", tick={})["state"] == "running", "微信桥没有启动")
    key, paths = submit_message(step, "claude", FILES, "请把说明和清单打包")
    result = pc(step, key, [*SECOND, "run", "ZIP打包", *paths], "completed")
    trace = result["requests"]
    check(result["slot"] == 2 and result["task"] == "ZIP打包" and result["job"]
          and trace[:3] == ["put", "put", "run"] and trace[-1] == "get" and set(trace[3:-1]) <= {"wait"}, result)
    live = step("runtime-status")
    station, = live["stations"]
    check(station["slot"] == 2 and station["connected"] and station["process"] and not station["outstanding"]
          and live["assistant"]["stats"]["submissions"] == 1 and live["files"]["results"] == 1, live)
    finished = step("assistant", id=key["id"], assistant=dict(use_result=True))
    check(finished["next"] == "completed" and finished["steps"] == ["wait", "after"]
          and all(finished[k] == v for k, v in key.items()), finished)
    step("advance", "flushed", seconds=3)
    return key["id"], "packed-" + result["job"] + ".zip", result["result"]


def pause_before_delivery(step, request_id, name, text):
    # The manager writes a control file. The bridge has not polled it yet.
    request = step("admin", admin=dict(argv=["wxbridge-mode", COMM, "manual"]))
    check(request["ok"] and request["data"] == dict(id=COMM, mode="manual"), request)
    waiting = step("mode-status")
    first = waiting["sequence"]
    check(first > 0, waiting)
    mode(waiting, "auto", "manual", first, None)
    tick = step("bridge-tick", tick={})
    check(tick["state"] == tick["result"] == "paused" and not tick["items"], tick)
    mode(step("mode-status"), "manual", "manual", first, first)
    step("dispatch-peek", "error")
    blocked(step, "paused-before-offer", name)
    desktop(step, "", False)
    step("dispatch-peek", "error")
    desktop(step, " 是 ", True)
    stale = step("mode-poll")
    check(stale["result"] == "stale", stale)
    mode(stale, "auto", "manual", first, first)
    offer = step("dispatch-peek", "outbox")
    check(offer["request"] == request_id and offer["to"] == PEER and offer["downloaded"]
          and offer["file"]["status"] == "offered" and offer["file"]["reason"] == "confirmation"
          and offer["file"]["name"] == name and "attachment" not in offer
          and text in "".join(offer["parts"]) and offer["parts"][-1].endswith("/取 " + name), offer)
    step("ack", id=offer["id"])
    step("advance", "flushed", seconds=2)
    reply = panel(step, "/" + COMM + "/wxbridge-mode", dict(mode="manual"))
    check(reply == dict(id=COMM, mode="manual"), reply)
    pending = step("mode-status")
    second = pending["sequence"]
    check(second > first, pending)
    mode(pending, "auto", "manual", second, first)
    return first, second, offer["file"]["size"]


def migrate(lab, store, root, first, second, name, size):
    folder, target = root / "host", root / "restored"
    count = transfer(lab, "host-export", store, folder)
    snapshot = tree(folder)
    check(HISTORY not in snapshot and HOME + "pause" not in snapshot, "导出夹带会话历史或提前暂停")
    check(json.loads(snapshot[REQUEST]) == dict(mode="manual", seq=second)
          and json.loads(snapshot[HOME + "modeseq.json"]) == dict(seq=first), "已应用和待处理序号混淆")
    archive = snapshot["home/ws01/data/transfer/out/" + name]
    check(len(archive) == size, "迁移前打包成果长度异常")
    check(transfer(lab, "host-import", folder, target) == count and tree(folder) == snapshot, "导入改动了源目录")
    return target, archive


def interrupted_poll(step, first, second):
    mode(step("mode-status"), "auto", "manual", second, first)
    for fault, current in (("pause-error", "auto"), ("sequence-error", "manual")):
        failed = step("mode-poll", mode=fault)
        check(failed["result"] == fault, failed)
        mode(failed, current, "manual", second, first)
    # Only the flag was written. A desktop override cannot consume the pending request.
    desktop(step, "Y", True)
    mode(step("mode-status"), "auto", "manual", second, first)


def claim(step, first, second, name, archive):
    mode(step("mode-status"), "auto", "manual", second, first)
    tick = step("bridge-tick", tick={})
    check(tick["result"] == tick["state"] == "paused" and not tick["items"], tick)
    mode(step("mode-status"), "manual", "manual", second, second)
    blocked(step, "paused-after-import", name)
    resume = message(step, "resume", PEER, "reply", text="/继续")
    check(resume["to"] == PEER and resume["command"] == "resume" and "已恢复" in resume["text"], resume)
    reply_notice(step, PEER, resume["text"])
    stale = step("mode-poll")
    check(stale["result"] == "stale", stale)
    mode(stale, "auto", "manual", second, second)
    denied(step, "other-peer", OTHER, name)
    item = message(step, "take", PEER, "reply", text="/取 " + name)
    check(item["to"] == PEER and item["file"]["status"] == "queued" and item["attachment"]["name"] == name
          and base64.b64decode(item["attachment"]["data"], validate=True) == archive, "原私聊领取的文件不符")
    with zipfile.ZipFile(io.BytesIO(archive)) as package:
        check(sorted(package.namelist()) == sorted(FILES) and all(package.read(k) == v for k, v in FILES.items()),
              "ZIP 与发来的两个附件不一致")
    rid = item["receipt"]
    wrong = delivery(step, rid, OTHER, "unconfirmed")
    check(wrong["state"]["reason"] == "wrong-chat", wrong)
    check(delivery(step, rid, PEER, "ack")["id"] == rid, "交付回执不匹配")
    return rid


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="mode-", dir=work) as tmp:
        root = Path(tmp)
        lab = Lab(binary, root)
        store = root / "original"
        with lab.session(NORMAL, store) as step:
            request_id, name, text = pack(step)
            first, second, size = pause_before_delivery(step, request_id, name, text)
        print("1. 二号站打包完成。管理员请求在下一轮生效，人工模式下没有发出成果。空回车保持暂停，桌面确认后原私聊收到领取提示。")
        restored, archive = migrate(lab, store, root, first, second, name, size)
        with lab.session(NORMAL, restored) as step:
            interrupted_poll(step, first, second)
        print("2. 普通主机目录保留了待处理请求和旧序号。模拟两种写入失败，均未提前确认请求。")
        with lab.session(NORMAL, restored) as step:
            rid = claim(step, first, second, name, archive)
        with lab.session(NORMAL, restored) as step:
            mode(step("mode-status"), "auto", "manual", second, second)
            idle(step)
            denied(step, "repeat", PEER, name)
            delivery(step, rid, PEER, "error")
            journal = message(step, "history", PEER, "reply", text="/文件")["text"]
            reply_notice(step, PEER, journal)
            check(name in journal and journal.count("已发出") == 1, journal)
        print("3. 重启后重试成功。私聊发 /继续 后领取 ZIP，核对原始字节并确认一次。再重启未补算或重发。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-mode-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
