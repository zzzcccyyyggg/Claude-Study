"""Check built-in DATE and BOOLEAN summaries in immediate and deferred offline receipts."""

import argparse
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_folder import SECOND
from assistant_pc import answer, pc, submit_message
from assistant_tables import setup
from bootstrap import check
from demo import build
from host_files import Lab, NORMAL


# The original six-column fixture from vmagent/desktop_query_windows_test.go.
# The built-in numeric formatter deliberately keeps its own exponent spelling.
SAMPLE = ("大数,日期,标志,小数,名称,空列\n"
          "9007199254740993,2024-12-12,true,1.5,二,\n"
          "9007199254740995,2024-12-13,false,3.5,一,\n"
          ",2024-12-14,,5.5,一,\n")
SAMPLE_LINES = [
    '  "大数"（BIGINT）：不同值约 2，空值 33.33%，最小 "9007199254740993"，最大 "9007199254740995"，平均 "9.007199254740994e+15"',
    '  "日期"（DATE）：不同值约 3，空值 0.00%，最小 "2024-12-12"，最大 "2024-12-14"，平均 "2024-12-13 00:00:00"',
    '  "标志"（BOOLEAN）：不同值约 2，空值 33.33%，最小 "false"，最大 "true"',
    '  "小数"（DOUBLE）：不同值约 3，空值 0.00%，最小 "1.5"，最大 "5.5"，平均 "3.5"',
    '  "名称"（VARCHAR）：不同值约 2，空值 0.00%，最小 "一"，最大 "二"',
    '  "空列"（VARCHAR）：不同值约 0，空值 100.00%',
]

# Local boundary cases, including 1/7 of a day and a late invalid date.
MIXED = ("发货日,复核,异常日,混合,件数\n" + "2024-12-01,true,2024-02-28,true,1\n" * 6
         + "2024-12-02,false,2024-02-30,待定,8\n,,,,\n")
MIXED_LINES = [
    '  "发货日"（DATE）：不同值约 2，空值 12.50%，最小 "2024-12-01"，最大 "2024-12-02"，平均 "2024-12-01 03:25:42.857143"',
    '  "复核"（BOOLEAN）：不同值约 2，空值 12.50%，最小 "false"，最大 "true"',
    '  "异常日"（VARCHAR）：不同值约 2，空值 12.50%，最小 "2024-02-28"，最大 "2024-02-30"',
    '  "混合"（VARCHAR）：不同值约 2，空值 12.50%，最小 "true"，最大 "待定"',
    '  "件数"（BIGINT）：不同值约 2，空值 12.50%，最小 "1"，最大 "8"，平均 "2"',
]


def verify(receipt, rows, lines):
    check(receipt["exit_code"] == 0 and receipt["slot"] == 2 and receipt["task"] == "表格统计"
          and receipt["result"] == f"统计完成，共 {rows} 行，{len(lines)} 列。", "统计概要与文件不符")
    text = receipt["stdout"].splitlines()
    check(text[0] == receipt["job"] + "  表格统计  已完成  表格统计完成" and text[1:] == [f"数据行数：{rows}", *lines],
          ("二号站统计明细不符", text))


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="table-calendar-", dir=work) as tmp:
        root = Path(tmp)
        lab = Lab(binary, root)
        store = root / "state"
        with lab.session(NORMAL, store) as step:
            setup(step)
            a, first = submit_message(step, "codex", {"日期统计.csv": SAMPLE.encode()}, "请核对日期与标志")
            direct = [*SECOND, "run", "表格统计", *first]
            stats = pc(step, a, direct, "completed")
            verify(stats, 3, SAMPLE_LINES)
            b, second = submit_message(step, "claude", {"发货复核.csv": MIXED.encode()}, "请核对发货日与异常列")
            submit = pc(step, b, [*SECOND, "run", "表格统计", *second, "--bg"], "submitted")
            check(submit["slot"] == 2 and submit["job"] != stats["job"], "两个统计任务串号")
            wait = ["pc", "wait", submit["job"]]
            pc(step, a, wait)
            result = pc(step, b, wait, "completed")
            check(result["job"] == submit["job"], "后台领取了错误的统计任务")
            verify(result, 8, MIXED_LINES)
        with lab.session(NORMAL, store) as step:
            check(not step("runtime-status")["stations"], "重放启动了站端")
            for agent, request in (("codex", (a, stats, direct)), ("claude", (b, result, wait))):
                out = answer(step, request)
                check(out["parts"] == [f"[{agent}] " + request[1]["result"]] and "file" not in out,
                      "私聊摘要混入表内数据")
        with lab.session(NORMAL, store) as step:
            step("dispatch-peek", "error")
            check(not step("runtime-status")["stations"] and not step("status")["pending"], "重启后重新计算或重复答复")
        print("二号站前台与后台统计保留日期和布尔列。异常值回退为文本，重开后原私聊只收到行列数。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--station", type=Path, help="已编译的本项目离线 station 程序")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="offline-calendar-") as tmp:
        root = Path(tmp).resolve()
        if args.station:
            binary = args.station.resolve(strict=True)
        else:
            binary = root / ("station.exe" if os.name == "nt" else "station")
            build(binary)
        events, sessions = exercise(binary, root)
    print(f"通过 {events} 次交互和 {sessions} 个会话。")
