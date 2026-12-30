"""Join CSV and JSON attachments on a second station, then recover both replies."""

import argparse
import csv
import io
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND
from assistant_multi_get import denied
from assistant_pc import pc, submit_message
from assistant_put import put
from assistant_tables import setup, take_csv
from bootstrap import check
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL
from reattach import supervised

TASK = "表格查询"
SALES = "门店,件数\n甲,4\n乙,2\n甲,3\n丙,8\n丁,6\n".encode()
REGIONS = '[{"门店":"甲","区域":"东区"},{"门店":"乙","区域":"西区"},{"门店":"丙","区域":"东区"}]'.encode()
SOURCE = {"门店.json": REGIONS, "销量.csv": SALES, "备注.txt": b"not a table\n"}
QUERY = "SELECT 区域, sum(件数) AS 合计 FROM 表1 JOIN 表2 USING (门店) GROUP BY 区域"
ALT = "SELECT 门店, sum(件数) AS 件数 FROM 表8 JOIN 表7 USING (门店) GROUP BY 门店"


def submit(step):
    setup(step)
    a, first = submit_message(step, "codex", SOURCE, "请统计两个区域的销量")
    b, second = submit_message(step, "claude", {"分店.csv": SALES, "位置.json": REGIONS}, "请按门店统计销量")
    args = [*SECOND, "run", TASK, first[1], first[0], QUERY, "--bg"]
    for wrong in ([second[0], first[0]], [first[0]] * 9, first, ["data/transfer/in/不存在.csv"]):
        pc(step, a, [*SECOND, "run", TASK, *wrong, QUERY])
    check(not step("runtime-status")["stations"], "无权使用的附件启动了工作进程")
    started = pc(step, a, args, "submitted")
    check(started["slot"] == 2 and started["task"] == TASK and started["exit_code"] == 0
          and started["requests"] == ["put", "put", "run"], started)
    wait = [*SECOND, "wait", started["job"]]
    pc(step, b, wait)
    empty = pc(step, b, [*SECOND, "jobs"], "jobs")
    check(not empty["jobs"] and empty["stdout"] == "还没有任务", "跨回合任务泄露")
    paths = ["素材/门店/数据.csv", "素材/区域/数据.json"]
    for raw, target, body in zip(second, paths, (SALES, REGIONS)):
        put(step, b, [raw], target, [target], [len(body)])
    staged = [*SECOND, "run", TASK, *([paths[1], paths[0]] * 4), ALT]
    pc(step, a, staged)
    pc(step, b, [*SECOND, "run", TASK, paths[1], second[0], ALT])
    step("file-unlink")
    pc(step, a, wait)
    pc(step, b, staged)
    step("file-link")
    reboot = step("restart-workspace", "restarted")
    check(reboot["stations"] == reboot["jobs"] == 1 and not reboot["uploads"] and step.runs == 1, reboot)
    return (a, wait), (b, staged)


def retrieve(step, first, second):
    out = []
    for (key, argv), expected in zip((second, first), ("门店", "区域")):
        result = pc(step, key, argv, "completed")
        trace = result["requests"]
        check(result["task"] == TASK and result["slot"] == 2 and result["exit_code"] == 0 and trace[-1] == "get"
              and trace[0] == argv[3] and set(trace[1:-1]) <= {"wait"} and expected in result["stdout"], result)
        if argv[3] == "wait":
            check(result["job"] == argv[4], "返回了错误任务")
        out.append((key, result, argv))
    check(step.runs == 2 and out[0][1]["job"] != out[1][1]["job"], "恢复时不应重新提交")
    return out[::-1]


def verify(data, header, rows):
    parsed = list(csv.reader(io.StringIO(data.decode("utf-8-sig"))))
    check(parsed[0] == header and sorted(parsed[1:]) == sorted(rows), parsed)


def exercise(binary, work, *, table_tools=None):
    with tempfile.TemporaryDirectory(prefix="join-", dir=work) as tmp:
        root = Path(tmp)
        store = root / "host"
        with supervised(binary, root, store, table_tools=table_tools) as step:
            first, second = submit(step)
            print("1. 原请求只上传两份指定表格。另一位助手独立暂存文件。撤权后不能取结果或提交新任务。")
            answers = retrieve(step, first, second)
            before = step.count
        print("2. 管理进程重启后继续领取二号站原任务，另一回合按八个位置复用两份文件。")
        lab = Lab(binary, root)
        # A saved answer must be recoverable without tools, worker or re-submission.
        with lab.session(NORMAL, store) as step:
            names = []
            for req in answers:
                name, raw = take_csv(step, req)
                if names:
                    verify(raw, ["门店", "件数"], [["甲", "7"], ["乙", "2"], ["丙", "8"]])
                else:
                    verify(raw, ["区域", "合计"], [["东区", "15"], ["西区", "2"]])
                names.append(name)
            check(names[0] != names[1] and not step("runtime-status")["stations"], "冷启动串单或重复执行")
        with lab.session(NORMAL, store) as step:
            for i, name in enumerate(names):
                denied(step, "again-join-" + str(i), PEER, name)
        print("3. 无工具重启后仍能确认两份 CSV，核对每个分组与数量。错误会话和重复领取均被拒绝。")
        return before + lab.count, 1 + lab.sessions


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--table-tools", type=Path, help="包含固定版 duckdb.exe 的本地绝对目录")
    args = parser.parse_args()
    if args.table_tools is not None and not args.table_tools.is_absolute():
        parser.error("--table-tools 需要本机绝对路径")
    with tempfile.TemporaryDirectory(prefix="offline-join-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        count, sessions = exercise(station, root, table_tools=args.table_tools)
    print(f"通过 {count} 次交互和 {sessions} 个会话。")
