"""Replay a task failure, a large result and a renamed output through chat."""

import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND, get_member, unpack
from assistant_multi_get import denied
from assistant_pc import pc, submit_message
from assistant_tables import setup, take, take_csv
from bootstrap import check
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL


def query(step, name, data, action):
    key, paths = submit_message(step, "codex", {name: data}, "请查询全部行")
    args = [*SECOND, "run", "表格查询", *paths, "SELECT * FROM 表"]
    return key, pc(step, key, args, action), args


def large_csv():
    # JSON encoding escapes each ampersand. The preview alone would exceed
    # the history limit even though the CSV is smaller than 46 KiB.
    header = ",".join(f"col{i}" for i in range(64))
    row = ",".join(["&" * 34] * 64)
    return ("\n".join([header] + [row] * 20) + "\n").encode("ascii")


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="receipts-", dir=work) as tmp:
        root = Path(tmp)
        lab = Lab(binary, root)
        failed, large, renamed = (root / k for k in ("failed", "large", "renamed"))
        with lab.session(NORMAL, failed) as step:
            setup(step)
            key, result, _ = query(step, "缺列.csv", b"a,b\n1\n", "failed")
            check(result["state"] == "failed" and result["exit_code"] == 1 and "列数一致" in result["stdout"]
                  and "path" not in result, "终端没有反馈列数错误")
        with lab.session(NORMAL, failed) as step:
            reply = step("assistant", id=key["id"], assistant=dict(answer="请检查每行列数。"))
            check(reply["next"] == "completed", reply)
            step("advance", "flushed", seconds=3)
            item = step("dispatch-peek", "outbox")
            check(item["request"] == key["id"] and "attachment" not in item and item["to"] == PEER
                  and "请检查每行列数。" in "".join(item["parts"]), "任务失败后不应交付文件")
            step("ack", id=item["id"])
            step("dispatch-peek", "error")
        print("1. 二号站反馈缺列，重启后原私聊收到纠正建议，没有收到附件。")

        data = large_csv()
        with lab.session(NORMAL, large) as step:
            setup(step)
            request = query(step, "大预览.csv", data, "completed")
            result = request[1]
            check(result["exit_code"] == 0 and "预览过大" in result["stdout"] and "结果行数：20" in result["stdout"]
                  and "列数：64" in result["stdout"] and "&&" not in result["stdout"], "预览未缩减")
        with lab.session(NORMAL, large) as step:
            name, raw = take_csv(step, request)
            check(raw.decode("utf-8-sig").splitlines() == data.decode().splitlines(), "完整结果与输入不符")
            denied(step, "repeat-large", PEER, name)
        print("2. 受限预览保留行列数。重启后取回全部 1,280 个值，错误聊天确认失败。")

        with lab.session(NORMAL, renamed) as step:
            setup(step)
            config = dict(environments=["ws01"], config=dict(outAuto=False))
            check(step("bridge-tick", tick=dict(connection=config))["state"] == "running", "通信区未就绪")
            step("workspace-output", output=dict(action="poll"))
            task = unpack(step, "claude", "资料.zip", "合成的汇总。\n".encode())
            destination = "data/transfer/out/核对后的汇总.txt"
            key, _, name, expected = get_member(step, task, destination)
            step("assistant", id=key["id"], assistant=dict(answer="已生成 " + destination))
            step("advance", "flushed", seconds=3)
            item = step("dispatch-peek", "outbox")
            check(item["request"] == key["id"] and item["to"] == PEER and item["file"]["name"] == name
                  and item["file"]["status"] == "offered" and "attachment" not in item, "领取提示错误")
            step("ack", id=item["id"])
        with lab.session(NORMAL, renamed) as step:
            step("dispatch-peek", "error")
            returned, raw = take(step, item, "renamed")
            check(returned == name and raw == expected, "改名后的领取内容不符")
            denied(step, "repeat-renamed", PEER, name)
            step("dispatch-peek", "error")
        print("3. 助手提及改名后的出件，原私聊只收到一次提示。重启后领取成功，没有误报缺件。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-receipts-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        count, sessions = exercise(station, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
