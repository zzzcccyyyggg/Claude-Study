"""Preserve an oversized station result summary and return a separate small CSV."""

import csv
import io
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND
from assistant_multi_get import denied
from assistant_pc import answer, pc, submit_message
from assistant_tables import setup, take_csv
from bootstrap import check
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL
from reattach import supervised

TASK = "表格查询"
DETAIL = "station-only-"
LABEL = DETAIL + "x" * (1024 - len(DETAIL))
INPUTS = {
    "说明.csv": ("k,label\n" + ("x," + LABEL + "\n") * 35).encode(),
    "编号.csv": ("k\n" + "x\n" * 600).encode(),
}
ROWS = 35 * 600
SIZE = len("label\n") + ROWS * (len(LABEL) + 1)
SMALL = {
    "金额.csv": b"k,tag,amount\n1,a,9007199254740993\n2,b,9007199254740995\n",
    "分类.csv": b"k,tag\n1,c\n2,d\n",
}
QUERY = "SELECT count(*) AS 笔数, min(amount) AS 最低, max(amount) AS 最高 FROM 表1 JOIN 表2 USING (k)"


def link(step, command, fault=None):
    fields = dict(argv=["filelink", command, "ws02"])
    if fault:
        fields["payload"] = dict(fault=fault)
    out = step("admin", admin=fields)
    if fault:
        check(not out["ok"] and out["code"] == 6 and out["step"] == "文件互传通道"
              and bool(out.get("changed")) == (command == "remove"), out)
    else:
        check(out["ok"], out)


def submit(step):
    setup(step)
    large, paths = submit_message(step, "codex", INPUTS, "核对所有说明")
    small, pair = submit_message(step, "claude", SMALL, "核对笔数与最高最低金额")
    args = [*SECOND, "run", TASK, *paths, "SELECT label FROM 表1 JOIN 表2 USING (k)", "--bg"]
    start = pc(step, large, args, "submitted")
    check(start["slot"] == 2 and start["requests"] == ["put", "put", "run"], start)
    wait = [*SECOND, "wait", start["job"]]
    reboot = step("restart-workspace", "restarted")
    check(reboot["jobs"] == reboot["stations"] == 1 and step.runs == 1, reboot)
    result = pc(step, large, wait, "completed")
    check(result["reason"] == "result-transfer-limit" and result["state"] == "done"
          and result["exit_code"] == 0 and result["job"] == start["job"] and result["size"] == SIZE
          and result["requests"] and set(result["requests"]) == {"wait"} and DETAIL in result["stdout"]
          and str(ROWS) in result["stdout"] and "未下载" in result["result"]
          and not {"attachment", "sha256", "receipt"}.intersection(result), "未正确区分完成与下载")
    get = [*SECOND, "get", result["path"], "data/transfer/out/"]
    pc(step, large, get)
    pc(step, small, get)
    query = [*SECOND, "run", TASK, *pair, QUERY]
    link(step, "add", "reconcile")
    check(step("status")["files"], "已有授权被重复开启操作破坏")
    link(step, "remove", "cleanup")
    check(not step("status")["files"], "清理失败时未保留撤权状态")
    pc(step, small, query)
    check(step.runs == 1, "撤权后仍提交了任务")
    return (large, result, wait), (small, query)


def resume(step, first, second):
    key, query = second
    check(not step("status")["files"] and not step("runtime-status")["stations"], "重启恢复了已撤销的能力")
    link(step, "add", "reconcile")
    pc(step, key, query)
    link(step, "add")
    check(not step("status")["files"], "只开启文件规则就取得传输权限")
    pc(step, key, query)
    link(step, "key")
    check(step("status")["files"], "重新授权未生效")
    item = answer(step, first)
    check("file" not in item and DETAIL not in "".join(item["parts"]), "未下载的明细被标为可领取")
    name = first[1]["path"].split("/")[-1]
    denied(step, "detail-missing", PEER, name)
    result = pc(step, key, query, "completed")
    check(result["slot"] == 2 and result["job"] != first[1]["job"] and result["requests"][-1] == "get"
          and step.runs == 1, "重启后重复计算或串单")
    return key, result, query


def exercise(binary, work, *, table_tools=None):
    with tempfile.TemporaryDirectory(prefix="limit-", dir=work) as tmp:
        root = Path(tmp)
        store = root / "state"
        with supervised(binary, root, store, table_tools=table_tools) as step:
            first, second = submit(step)
            count = step.count
        print("1. 二号站生成 21,000 行明细。保留完成状态与预览，超限文件没有下载，也不能跨回合取走。")
        with supervised(binary, root, store, table_tools=table_tools) as step:
            request = resume(step, first, second)
            count += step.count
        print("2. 清理失败后重启，文件传输仍关闭。恢复授权后，原回合只收到摘要，另一回合生成统计。")
        lab = Lab(binary, root)
        with lab.session(NORMAL, store) as step:
            name, data = take_csv(step, request)
            table = list(csv.reader(io.StringIO(data.decode("utf-8-sig"))))
            check(table == [["笔数", "最低", "最高"], ["2", "9007199254740993", "9007199254740995"]], table)
            check(not step("runtime-status")["stations"], "领取时重跑任务")
        with lab.session(NORMAL, store) as step:
            denied(step, "amount-duplicate", PEER, name)
            check(step("status")["pending"] == 0, "仍有未结回合")
        print("3. 冷启动后按原会话交付统计 CSV，逐位核对两个大整数，确认后不能重复领取。")
        return count + lab.count, 2 + lab.sessions


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="offline-limit-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        events, sessions = exercise(binary, root)
    print(f"通过 {events} 次交互和 {sessions} 个会话。")
