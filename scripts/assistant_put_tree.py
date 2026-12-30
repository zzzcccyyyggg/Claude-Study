"""Upload a private inbox as a tree and deliver one ordered archive."""

import base64
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND, deny, listing, usage
from assistant_multi_get import OTHER, denied
from assistant_pc import answer, pc, submit_message
from assistant_put import LARGE
from bootstrap import check
from chunks import PEER, station
from demo import build
from host_files import message
from reattach import supervised
from results import delivery


# Arrival order, recursive upload order and requested ZIP order all differ.
FILES = {"清单.csv": b"item,count\nblue,4\n", "a.txt": "合成说明。\n".encode(), "核对.txt": LARGE}
SIZES = {name: len(FILES[name]) for name in sorted(FILES)}
ORDER = ["核对.txt", "清单.csv", "a.txt"]
SOURCE = "data/transfer/in"
DEST = "素材/项目"


def upload(step, key, slot, repeat=False):
    prefix = SECOND if slot == 2 else ["pc"]
    flag, target = ("-r", DEST + "/") if slot == 2 else ("--recursive", DEST)
    root = DEST + "/in/" if slot == 2 else DEST + "/"
    result = pc(step, key, [*prefix, "put", flag, SOURCE, target], "pc-put")
    paths = [root + name for name in SIZES]
    trace = ["put"] * 3 if repeat else ["put", "put", "xfer.pc", "chunk", "commit", "put"]
    check(result["slot"] == slot and result["exit_code"] == 0 and "job" not in result
          and result["paths"] == paths and result["sizes"] == list(SIZES.values())
          and result["requests"] == trace, result)
    lines = result["stdout"].splitlines()
    if repeat:
        check(lines == ["共：放好 0 个（0 B），同样内容没有再传 3 个。"], lines)
    else:
        check(len(lines) == 4 and all(name in line for name, line in zip(paths, lines))
              and lines[-1].startswith("共：放好 3 个（"), lines)


def stage(step, checkpoint):
    check(step("station-mode", mode="multi")["slot"] == 1, "初始站点错误")
    contacts = [dict(name=PEER, agent="claude"), dict(name=OTHER, agent="codex")]
    step("roster", roster=dict(contacts=contacts))
    conn = dict(environments=["ws01"], config=dict(outAuto=False))
    check(step("bridge-tick", tick=dict(connection=conn))["state"] == "running", "微信桥未就绪")
    key, sources = submit_message(step, "claude", FILES, "请将整个收件目录上传，按核对、清单、说明的顺序打包")
    before = checkpoint.read_bytes()
    deny(step, key, ["put", SOURCE, DEST + "/"])
    deny(step, key, ["put", "-r", sources[0], DEST + "/"])
    deny(step, key, ["put", "-r", SOURCE, "素材/../项目/"])
    deny(step, dict(key, thread="ext-codex"), ["put", "-r", SOURCE, DEST + "/"])
    check(not step("runtime-status")["stations"], "拒绝的请求启动了算力站")
    upload(step, key, 2)
    upload(step, key, 2, repeat=True)
    upload(step, key, 1)
    check(before == checkpoint.read_bytes() and not step.runs, "上传目录写入了任务历史或触发计算")
    return key


def archive(step, key):
    restarted = step("restart-workspace", "restarted")
    check(restarted["stations"] == 2 and not restarted["jobs"] and not restarted["uploads"], restarted)
    check(listing(step, key, DEST) == {"in": None} and listing(step, key, DEST + "/in") == SIZES,
          "二号站没有保留 in 目录和三个附件")
    check(listing(step, key, DEST, default=True) == SIZES, "一号站不带尾斜杠的目标多了一层目录")
    usage(step, key, DEST, len(SIZES), 1, sum(SIZES.values()))
    paths = [DEST + "/in/" + name for name in ORDER]
    args = ["run", "ZIP打包", *paths, "--bg"]
    pc(step, key, ["pc", *args])
    command = [*SECOND, *args]
    start = pc(step, key, command, "submitted")
    check(start["slot"] == 2 and start["task"] == "ZIP打包" and start["requests"] == ["run"], start)
    done = pc(step, key, [*SECOND, "wait", start["job"]], "completed")
    trace = done["requests"]
    check(done["slot"] == 2 and done["job"] == start["job"] and done["state"] == "done"
          and set(trace[:-1]) == {"wait"} and trace[-1] == "get" and step.runs == 1, done)
    name = f"packed-{done['job']}.zip"
    files = listing(step, key, "成果")
    check(list(files) == [name] and files[name] > 0 and str(files[name]) in done["result"], files)
    return (key, done, command), name, files[name]


def collect(step, request, name, size):
    offer = answer(step, request)
    check(offer["file"]["name"] == name and offer["file"]["status"] == "offered"
          and offer["file"]["size"] == size and "/取 " + name in offer["parts"][-1], offer)
    denied(step, "not-owner", OTHER, name)
    claim = message(step, "collect", PEER, "reply", text="/取 " + name)
    check(claim["to"] == PEER and claim["attachment"]["name"] == name, "收件人或文件名不符")
    raw = base64.b64decode(claim["attachment"]["data"], validate=True)
    check(len(raw) == size, "领取字节数与二号站记录不符")
    with zipfile.ZipFile(io.BytesIO(raw)) as package:
        check(package.namelist() == ORDER and all(package.read(k) == v for k, v in FILES.items()),
              "压缩包成员顺序、名称或内容不符")
    delivery(step, claim["receipt"], OTHER, "unconfirmed")
    delivery(step, claim["receipt"], PEER, "ack")
    denied(step, "no-repeat", PEER, name)
    step("dispatch-peek", "error")
    live, route = step("runtime-status"), step("status")
    stats = live["assistant"]["stats"]
    check(not live["stations"] and not stats["submissions"] and stats["recovered"] == 1
          and route["slot"] == 1 and not route["pending"] and not route["notices"], (live, route))


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="put-tree-", dir=root) as tmp:
        folder = Path(tmp)
        store = folder / "state"
        with supervised(binary, folder, store) as step:
            key = stage(step, store / "session.json")
            print("1. 三份私聊附件按文件名排序上传。二号站重复收件时，300 KiB 文件未重传数据块。")
            result = archive(step, key)
            count = step.count
            print("2. 重启工作区后，一号站直接保留附件，二号站保留 in 目录并按指定顺序打包一次。")
        with station(binary, folder, store) as step:
            collect(step, *result)
            count += step.count
            print("3. 冷启动后原私聊领回 ZIP，成员顺序与内容一致。他人领取、代确认和重复领取均被拒绝。")
    return count, 2


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-put-tree-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
