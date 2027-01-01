"""Verify that v0.1.73 file receipts survive the change to completion messages."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import sys
import tempfile
import time

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_file_results import collect, extract, failure_reply, mismatch, no_repeat, prepare, receive
from bootstrap import check
from bridge_files import tree
from demo import build
from host_files import Lab, NORMAL
from reattach import supervised
from turns import transfer
from upgrade_v71 import history
from wechat_comm_profiles import limits, refresh, roster


V73 = "159132a9d66247f8892cd6154da4c7237ce40490ac4823abc87a9fded4ee643f"


def events(folder):
    return history(folder / "session.json")


def fork(folder, tasks):
    previous = events(folder)
    completed = set()
    for event in previous:
        check(event["Revision"] == 43, "旧记录版本不符")
        job = (event.get("Outcome") or {}).get("Job") or {}
        if job.get("state") != "done" or event["Request"]["op"] not in ("compute", "wait"):
            continue
        progress = job["table_receipt"]["progress"]
        check(progress[-1]["state"] == "done" and not progress[-1].get("message"),
              "预期旧版没有文件完成说明")
        completed.add(job["task"])
    check(completed == set(tasks), "旧历史缺少指定文件任务")
    copy = folder.with_name(folder.name + "-copy")
    shutil.copytree(folder, copy)
    return previous, copy


def preserved(folder, previous, *, upgraded):
    current = events(folder)
    check(len(current) > len(previous) and current[:len(previous)] == previous,
          "重开改写了旧文件任务或没有记录后续确认")
    if upgraded:
        check(all(r["Revision"] >= 44 for r in current[len(previous):]), "新事件没有使用更新的版本")


def group_seed_upgrade(before, after):
    # Only write a fixture in this run's new temporary directory. No saved
    # host or WeChat data is opened here.
    root = before.cwd
    initial = root / "profile"
    with before.session(NORMAL, initial) as step:
        roster(step)
        check(step("bridge-tick", tick={})["state"] == "running", "旧通讯区未就绪")
        refresh(step, limits("group"), comm=1)
    exported = root / "ordinary"
    transfer(before, "host-export", initial, exported)
    records = tree(exported)
    native = root / "native"
    bridge = "home/ws02/.wxbridge/"
    # Model an old folder without our host and bridge indexes or mounted
    # control directory. Only six fixed synthetic host records are copied.
    names = ("etc/workspace-mgr/limits.conf", "run/workspace-compute/ws01/stations.json",
             "study/stations/ws01.json", "var/lib/workspace-ctl/state.json",
             "var/lib/workspace-compute/ws01/policy.json", "var/lib/workspace-compute/ws01/stations.json")
    files = {n: records[n] for n in names}
    files[bridge + "group-slots.json"] = json.dumps({"slots": {"项目组": 7}, "next": 8}, ensure_ascii=False).encode()
    files[bridge + "peers/g7/inflight.json"] = json.dumps(
        {"t": int(time.time()) - 10, "text": "核对数据"}, ensure_ascii=False).encode()
    for name, body in files.items():
        path = native / name
        path.parent.mkdir(parents=True, exist_ok=True)
        with path.open("xb") as out:
            out.write(body)

    for name, owner, expected in (("old", before, []), ("current", after, ["restarted"])):
        state = root / ("seed-" + name)
        check(transfer(owner, "host-import", native, state) == len(files) and tree(native) == files,
              "导入旧目录时记录数量或源目录发生变化")
        for index, reader in enumerate((owner, after, after)):
            with reader.session(NORMAL, state) as step:
                status = step("bridge-status")
                delivery = step("delivery-status")
                check(status["notes"] == expected and (delivery["problems"] or []) == expected
                      and status["sendq"] == 0 and step("status")["pending"] == 0, "旧标记恢复结果或收件人错误")
                step("dispatch-peek", "error")
                if index < 2:
                    step("advance", "flushed", seconds=1)
            saved = events(state)
            if index == 0:
                check(len(saved) == 1 and saved[0]["Revision"] == (43 if owner is before else 44),
                      "导入版本与程序不符")
                prefix = saved
            else:
                check(len(saved) == 2 and saved[:1] == prefix and saved[1]["Revision"] >= 44,
                      "种子版本混淆或重开重复写入")


def exercise(binary, root, previous):
    if os.name != "nt":
        raise RuntimeError("旧版程序对照仅支持 Windows x64")
    data = previous.read_bytes()
    check(hashlib.sha256(data).hexdigest() == V73, "只接受本项目已核验的 v0.1.73 Windows x64 离线体验包")
    old = root / "station-v73.exe"
    with old.open("xb") as out:
        out.write(data)
    before, after = Lab(old, root), Lab(binary, root)
    first, second = root / "第一批", root / "解包"
    with supervised(old, root, first) as step:
        requests = prepare(step, legacy=True)
        check(step.runs == 2, "旧站端任务提交次数异常")
        count = step.count
    prefix, copy = fork(first, ["ZIP打包", "文件校验"])
    archives = []
    for reader, folder in ((before, copy), (after, first)):
        with reader.session(NORMAL, folder) as step:
            raw, name, receipt = receive(step, requests)
            archives.append(raw)
        with after.session(NORMAL, folder) as step:
            no_repeat(step, name, receipt)
        preserved(folder, prefix, upgraded=reader is after)
    check(archives[0] == archives[1], "同一份已完成的 ZIP 在升级后发生变化")
    with before.session(NORMAL, second) as step:
        request = extract(step, archives[0], legacy=True)
    unpacked, duplicate = fork(second, ["ZIP解包"])
    for reader, folder in ((before, duplicate), (after, second)):
        with reader.session(NORMAL, folder) as step:
            collect(step, request)
        preserved(folder, unpacked, upgraded=reader is after)
    # Feed the very same ZIP into a new task and require the additional text.
    fresh = root / "再次解包"
    with after.session(NORMAL, fresh) as step:
        result = extract(step, archives[1])
    with after.session(NORMAL, fresh) as step:
        collect(step, result)
    failure = root / "旧校验失败"
    with before.session(NORMAL, failure) as step:
        failed = mismatch(step, legacy=True)
    original = events(failure)
    check(original and all(r["Revision"] == 43 for r in original), "旧失败记录版本错误")
    with after.session(NORMAL, failure) as step:
        failure_reply(step, failed)
    preserved(failure, original, upgraded=True)
    group_seed_upgrade(before, after)
    return count + before.count + after.count, 1 + before.sessions + after.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--v73-station", type=Path, required=True, help="本项目 v0.1.73 Windows x64 体验包的 station.exe")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="offline-upgrade-") as tmp:
        root = Path(tmp).resolve()
        binary = root / "station.exe"
        build(binary)
        count, sessions = exercise(binary, root, args.v73_station)
    print("升级后旧版的打包、校验、解包回执保持原样。新提交的解包任务显示完成说明，领回的汇总内容一致。")
    print("同一份旧群目录分别导入，旧记录维持原状。新版只记一次中断，重开不补发或重派。")
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
