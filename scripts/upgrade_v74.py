"""Replay both outcomes from v0.1.74, then issue the same two table queries afresh."""

import argparse
import hashlib
import os
from pathlib import Path
import shutil
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_folder import SECOND
from assistant_multi_get import OTHER, denied
from assistant_pc import answer, pc, submit_message
from assistant_query_extrema import GROUPED, ORDERS, REGIONS, SHIPPING, SINGLE, collect, verify_preview
from bootstrap import check
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL
from reattach import supervised
from upgrade_v71 import history


V74 = "79f721e3b1c7fbc8b6162b2c3c678745b532d0eacbfef234121101ae04c14629"
JOIN = "SELECT 区域, min(批次) AS 首批, max(批次) AS 尾批 FROM 表1 JOIN 表2 USING (门店) GROUP BY 区域"
HEADER = ("区域", "首批", "尾批")
OLD = [HEADER, ("东区", "2", "10"), ("西区", "9", "100")]
NEW = [HEADER, ("东区", "10", "2"), ("西区", "100", "9")]


def submit(step, *, previous):
    step("roster", roster=dict(contacts=[dict(name=PEER, agent="codex"), dict(name=OTHER, agent="claude")]))
    connection = dict(environments=["ws01"], config=dict(outAuto=False))
    check(step("bridge-tick", tick=dict(connection=connection))["state"] == "running", "通讯区未就绪")
    step("station-mode", mode="multi")
    a, orders = submit_message(step, "claude", {"订单.csv": ORDERS.encode(), "门店.json": REGIONS.encode()},
                               "请按区域查首尾批次")
    b, goods = submit_message(step, "codex", {"出库.csv": SHIPPING.encode()}, "按类别查城市和日期")
    joined = [*SECOND, "run", "表格查询", *orders, JOIN]
    grouped = [*SECOND, "run", "表格查询", *goods, SINGLE]
    one = pc(step, a, joined, "completed")
    verify_preview(one, OLD if previous else NEW)
    two = pc(step, b, grouped, "failed" if previous else "completed")
    if previous:
        check(two["slot"] == 2 and two["state"] == "failed" and two["exit_code"] == 1
              and two["requests"] == ["put", "run"] and "算力任务未完成" in two["result"], "旧失败样本不符")
    else:
        verify_preview(two, GROUPED)
    check(step.runs == 2 and one["job"] != two["job"], "查询次数或编号异常")
    return (a, one, joined), (b, two, grouped)


def receive(lab, state, inputs, *, previous):
    one, two = inputs
    names = []
    with lab.session(NORMAL, state) as step:
        check(not step("runtime-status")["stations"], "重开时启动了算力站")
        if previous:
            failure = answer(step, two)
            check(not failure.get("file") and failure["parts"] == ["[codex] " + two[1]["result"]],
                  "旧失败被改写成新结果")
        else:
            names.append(collect(step, two, GROUPED, "grouped"))
        names.append(collect(step, one, OLD if previous else NEW, "joined"))
        check(not step("runtime-status")["stations"] and not step("status")["pending"], "回执重算或遗漏")
    with lab.session(NORMAL, state) as step:
        for i, name in enumerate(names):
            denied(step, "duplicate-" + str(i), PEER, name)
        check(not step("runtime-status")["stations"], "重复取件触发新任务")
    return names


def exercise(binary, root, previous):
    if os.name != "nt":
        raise RuntimeError("旧版程序对照仅支持 Windows x64")
    data = previous.read_bytes()
    check(hashlib.sha256(data).hexdigest() == V74, "需要已核验的 v0.1.74 Windows x64 离线体验包 station.exe")
    old = root / "station-v74.exe"
    with old.open("xb") as out:
        out.write(data)
    before, after = Lab(old, root), Lab(binary, root)
    original, copied, fresh = root / "旧任务", root / "旧任务副本", root / "同一输入新提交"
    with supervised(old, root, original) as step:
        inputs = submit(step, previous=True)
        count = step.count
    prefix = history(original / "session.json")
    check(prefix and all(row["Revision"] == 44 for row in prefix), "旧历史版本不符")
    shutil.copytree(original, copied)
    old_names = receive(before, copied, inputs, previous=True)
    check(receive(after, original, inputs, previous=True) == old_names, "升级后旧文件名或数量改变")
    for folder in (original, copied):
        current = history(folder / "session.json")
        check(len(current) > len(prefix) and current[:len(prefix)] == prefix, "续写时改写了旧任务")
    with supervised(binary, root, fresh) as step:
        new_inputs = submit(step, previous=False)
        count += step.count
    check(len(set(receive(after, fresh, new_inputs, previous=False))) == 2, "新版没有交付两份独立的 CSV")
    return count + before.count + after.count, 2 + before.sessions + after.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--v74-station", type=Path, required=True, help="本项目 v0.1.74 体验包的 station.exe")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="offline-query-upgrade-") as tmp:
        root = Path(tmp).resolve()
        station = root / "station.exe"
        build(station)
        count, sessions = exercise(station, root, args.v74_station)
    print("旧查询保留原数值排序和失败答复。新版重新提交后，批次按文本比较，另交付城市与日期范围。")
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
