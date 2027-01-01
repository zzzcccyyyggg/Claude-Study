"""Replay two v0.1.71 Windows offline histories with the current station."""

import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import shutil
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_archive_budget import claim, pack, unpack
from assistant_folder import SECOND
from assistant_pc import pc, submit_message
from bootstrap import check
from chunks import PEER, station
from demo import build
from host_files import message
from reattach import supervised
from wechat_failure_compare import fail
from wechat_missing_output import archived, pending

# This opt-in check runs only the exact station.exe from our offline v0.1.71
# Windows x64 release. Normal checks do not require a previous executable.
V71 = "ea424c76ae77a612edd2ee2fc174cb26e3fc5b05ce78c9230ed9ff5af8560dce"


def exercise(binary, root, previous):
    if os.name != "nt":
        raise RuntimeError("旧版程序对照仅支持 Windows x64")
    old = root / "station-v71.exe"
    payload = previous.read_bytes()
    check(hashlib.sha256(payload).hexdigest() == V71, "这不是已核验的 v0.1.71 离线体验包 station.exe")
    old.write_bytes(payload)
    total, sessions = missing_upgrade(binary, old, root)
    for size in (981, 982, 989):
        total += zip_upgrade(binary, old, root, size)
        sessions += 5
    return total, sessions


def zip_upgrade(binary, old, root, size):
    total = 0
    with tempfile.TemporaryDirectory(prefix="upgrade-", dir=root) as tmp:
        work = Path(tmp)
        store, copy = work / "state", work / "copy"
        with supervised(old, work, store) as step:
            request = pack(step, store / "session.json", legacy=True, size=size)
            total += step.count
        shutil.copytree(store, copy)
        with station(old, work, copy) as step:
            reference = claim(step, request, legacy=True, size=size)
            total += step.count
        with station(binary, work, store) as step:
            current = claim(step, request, legacy=True, size=size)
            total += step.count
        check(reference == current, "新版重写了旧版保存的 ZIP")
        with station(binary, work, store) as step:
            name = "packed-" + request[1]["job"] + ".zip"
            repeated = message(step, "after-upgrade", PEER, "reply", text="/取 " + name)
            check("attachment" not in repeated and "receipt" not in repeated, "重开后可以再次领取旧结果")
            total += step.count
        with supervised(binary, work, work / "fresh") as step:
            if size == 981:
                unpack(step, current)
                outcome = "仍可解包"
            else:
                step("station-mode", mode="multi")
                key, paths = submit_message(step, "claude", {"旧.zip": current}, "请解开已领取的资料")
                task = pc(step, key, [*SECOND, "run", "ZIP解包", *paths], "failed")
                check(task["task"] == "ZIP解包" and task["slot"] == 2 and task["exit_code"] == 1
                      and not task.get("path") and "get" not in task["requests"], "超限旧包解出了文件")
                outcome = "超限成员不会解出"
            total += step.count
    print(f"旧包 {len(current)} 字节，最长成员名 {size} 字节。升级前后领取一致，重开不重复发件，{outcome}。")
    return total


def history(record):
    raw = base64.b64decode(json.loads(record.read_bytes())["snapshot"], validate=True)
    check(len(raw) > 32 and hashlib.sha256(raw[32:]).digest() == raw[:32], "会话摘要不符")
    return json.loads(raw[32:])["Events"]


def missing_upgrade(binary, old, root):
    with tempfile.TemporaryDirectory(prefix="upgrade-notice-", dir=root) as tmp:
        work = Path(tmp)
        state, copy = work / "state", work / "copy"
        with station(old, work, state) as step:
            note = pending(step)
            count = step.count
        record = state / "session.json"
        prefix = history(record)
        check(prefix and all(event.get("Revision") == 41 for event in prefix), "升级前版本不符")
        shutil.copytree(state, copy)
        with station(old, work, copy) as step:
            fail(step, note["id"], True)
            step("unsent", "error", id=note["id"])
            count += step.count
        with station(binary, work, copy) as step:
            step("unsent", "error", id=note["id"])
            step("dispatch-peek", "error")
            check(not step("archive-list", mode="unsent")["entries"], "重放时改写了已结束的旧事件")
            count += step.count
        with station(binary, work, state) as step:
            fail(step, note["id"], True)
            item = archived(step, note)
            warning = step("dispatch-peek", "notice")
            check(warning["to"] == PEER and "unsent/" + item["name"] in warning["parts"][0],
                  "升级后的失败提示未引用存档")
            step("ack", id=warning["id"])
            count += step.count
        events = history(record)
        check(events[:len(prefix)] == prefix and len(events) > len(prefix)
              and all(event.get("Revision", 0) >= 42 for event in events[len(prefix):]),
              "未保留原事件或续写版本不正确")
        with station(binary, work, state) as step:
            step("dispatch-peek", "error")
            check(archived(step, note) == item, "升级后重启丢失原文")
            count += step.count
    print("v0.1.71 已结束的失败保持原状。首次失败后升级，第二次失败才保存缺件消息，旧记录不变。")
    return count, 5


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--v71-station", type=Path, required=True, help="本项目 v0.1.71 Windows x64 离线包的 station.exe")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="offline-upgrade-") as tmp:
        root = Path(tmp).resolve()
        binary = root / "station.exe"
        build(binary)
        count, sessions = exercise(binary, root, args.v71_station)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
