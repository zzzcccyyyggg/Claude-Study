"""Exercise built-in text extrema and private CSV delivery through three offline zones."""

import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_folder import SECOND
from assistant_multi_get import OTHER, denied
from assistant_pc import answer, pc, submit_message
from assistant_tables import take
from bootstrap import check
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL
from reattach import supervised


# Only the excluded order makes the batch column textual. Both retained
# groups must compare digit strings by their text, even after the join.
ORDERS = "门店,批次,日期\n甲,2,2025-03-17\n乙,9,2024-06-02\n甲,10,2024-09-14\n乙,100,2025-01-21\n丙,待审,2023-11-01\n"
REGIONS = '[{"门店":"甲","区域":"东区"},{"门店":"乙","区域":"西区"},{"门店":"丁","区域":"北区"}]'
JOIN = ("SELECT 区域, min(批次) AS 首批, max(批次) AS 尾批, min(日期) AS 最早, max(日期) AS 最晚, "
        "count(*) AS 笔数 FROM 表1 JOIN 表2 USING (门店) GROUP BY 区域")
JOINED = [("区域", "首批", "尾批", "最早", "最晚", "笔数"),
          ("东区", "10", "2", "2024-09-14", "2025-03-17", "2"),
          ("西区", "100", "9", "2024-06-02", "2025-01-21", "2")]

# The same digit strings are numeric in this independent turn.
SHIPPING = "类别,城市,日期,件数\n现货,成都,2025-12-12,2\n现货,北京,2024-03-08,10\n预订,杭州,,1\n"
SINGLE = ("SELECT 类别, min(城市) AS 首城, max(城市) AS 末城, min(日期) AS 首日, max(日期) AS 末日, "
          "min(件数) AS 最少, max(件数) AS 最多 FROM 表 GROUP BY 1")
GROUPED = [("类别", "首城", "末城", "首日", "末日", "最少", "最多"),
           ("现货", "北京", "成都", "2024-03-08", "2025-12-12", "2", "10"),
           ("预订", "杭州", "杭州", None, None, "1", "1")]


def verify_preview(result, rows):
    check(result["exit_code"] == 0 and result["slot"] == 2 and result["task"] == "表格查询"
          and result["requests"][-1] == "get", "查询没有从二号站取回成果")
    preview = [f"结果行数：{len(rows) - 1}", "列名：" + json.dumps(rows[0], ensure_ascii=False)]
    for row in rows[1:]:
        preview.append("  " + "  ".join("NULL" if x is None else json.dumps(x, ensure_ascii=False) for x in row))
    check("\n".join(preview) in result["stdout"] and "待审" not in result["stdout"], result["stdout"])


def queries(step):
    step("roster", roster=dict(contacts=[dict(name=PEER, agent="codex"), dict(name=OTHER, agent="claude")]))
    connection = dict(environments=["ws01"], config=dict(outAuto=False))
    check(step("bridge-tick", tick=dict(connection=connection))["state"] == "running", "通信区未就绪")
    step("station-mode", mode="multi")
    a, inputs = submit_message(step, "codex", {"订单.csv": ORDERS.encode(), "门店.json": REGIONS.encode()},
                               "请按区域查首尾批次和日期")
    b, files = submit_message(step, "claude", {"出库.csv": SHIPPING.encode()}, "请按类别查城市、日期和件数范围")
    join = [*SECOND, "run", "表格查询", *inputs, JOIN, "--bg"]
    single = [*SECOND, "run", "表格查询", *files, SINGLE]
    pc(step, a, single)
    pc(step, b, join)
    check(not step("runtime-status")["stations"], "跨回合查表启动了算力站")
    start = pc(step, a, join, "submitted")
    check(start["slot"] == 2 and start["requests"] == ["put", "put", "run"] and start["exit_code"] == 0,
          "联表任务未按预期提交")
    wait = [*SECOND, "wait", start["job"]]
    pc(step, b, wait)
    check(not pc(step, b, [*SECOND, "jobs"], "jobs")["jobs"], "另一回合看到了后台任务")
    grouped = pc(step, b, single, "completed")
    verify_preview(grouped, GROUPED)
    step("file-unlink")
    pc(step, a, wait)
    step("file-link")
    step("restart-workspace", "restarted")
    joined = pc(step, a, wait, "completed")
    verify_preview(joined, JOINED)
    check(joined["job"] == start["job"] != grouped["job"] and step.runs == 2
          and joined["requests"][0] == "wait", "后台任务被重交或调换")
    return (a, joined, wait), (b, grouped, single)


def collect(step, request, rows, tag):
    offer = answer(step, request)
    check(offer["file"]["status"] == "offered" and "待审" not in "".join(offer["parts"]), "私聊没有收到取件提示")
    # take first requests the same live file as OTHER and requires not-found.
    # Only PEER then receives and acknowledges the base64-decoded attachment.
    name, data = take(step, offer, tag)
    expected = "".join(",".join(x or "" for x in row) + "\n" for row in rows).encode()
    check(name.endswith(".csv") and data == expected, "私聊实际领取的 CSV 与分组预览不符")
    return name


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="extrema-", dir=work) as tmp:
        root = Path(tmp)
        store = root / "会话"
        with supervised(binary, root, store) as step:
            joined, grouped = queries(step)
            count = step.count
        print("1. 二号站联表保留整列的文本判断，单表件数按数值比较。工作区重启后继续等待同一任务。")
        lab = Lab(binary, root)
        with lab.session(NORMAL, store) as step:
            check(not step("runtime-status")["stations"], "读取完成记录时启动了站端")
            names = [collect(step, joined, JOINED, "join"), collect(step, grouped, GROUPED, "group")]
            check(names[0] != names[1] and not step("runtime-status")["stations"], "两个结果串单或被重算")
        with lab.session(NORMAL, store) as step:
            for i, name in enumerate(names):
                denied(step, "duplicate-" + str(i), PEER, name)
        print("2. 另一位联系人不能取件。原私聊领取的两份 CSV 与预览一致，重开会话后不能重复领取。")
        return count + lab.count, 1 + lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-query-extrema-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        count, sessions = exercise(station, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
