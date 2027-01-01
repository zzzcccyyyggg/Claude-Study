"""Compare JSON null, empty text and long output aliases across three offline zones."""

import base64
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_folder import SECOND
from assistant_multi_get import denied
from assistant_pc import pc, submit_message
from assistant_tables import setup, take_csv
from bootstrap import check, reply_notice
from chunks import PEER, station
from demo import build
from host_files import message
from reattach import supervised

SOURCE = [{"id": 1, "备注": ""}, {"id": 2, "备注": None}, {"id": 3, "备注": "正常"}]
ALIAS = "明" * 128 + "细"


def exercise(binary, root):
    rows = [json.dumps(row, ensure_ascii=False) for row in SOURCE]
    attachments = {"明细.json": ("[" + ",".join(rows) + "]").encode()}
    attachment = dict(name="统计.jsonl", data=base64.b64encode("\n".join(rows).encode()).decode("ascii"))
    summary_file = {"统计.json": json.dumps(SOURCE, ensure_ascii=False, indent=2).encode()}
    store = root / "会话"
    with supervised(binary, root, store) as step:
        setup(step)
        # The station can query JSONL, but chat has its own input allowlist.
        refused = message(step, "declined-lines", PEER, "reply", attachment=attachment)
        check(refused["reason"] == "name-ext-mismatch" and refused["inbound"]["attempts"] == 0
              and "没有转过去" in refused["text"], "JSONL 入件被转交或无提示")
        reply_notice(step, PEER, refused["text"])
        a, left = submit_message(step, "codex", attachments, "列出每条备注")
        b, right = submit_message(step, "claude", summary_file, "有几条备注有值")
        detail = [*SECOND, "run", "表格查询", *left, f"SELECT id, 备注 AS {ALIAS} FROM 表"]
        summary = [*SECOND, "run", "表格查询", *right, "SELECT count(*) AS 全部, count(备注) AS 有值 FROM 表"]
        pc(step, b, detail)
        pc(step, a, summary)
        started = pc(step, a, [*detail, "--bg"], "submitted")
        wait = [*SECOND, "wait", started["job"]]
        pc(step, b, wait)
        totals = pc(step, b, summary, "completed")
        check(totals["exit_code"] == 0 and totals["slot"] == 2
              and '  "3"  "2"' in totals["stdout"], "空串计数丢失")
        step("file-unlink")
        pc(step, a, wait)
        step("file-link")
        step("restart-workspace", "restarted")
        result = pc(step, a, wait, "completed")
        preview = result["stdout"]
        check(result["job"] == started["job"] and result["slot"] == 2 and step.runs == 2
              and result["exit_code"] == 0 and result["job"] != totals["job"], "任务被重交或调换")
        check(ALIAS[:-1] in preview and ALIAS not in preview and '  "1"  ""' in preview
              and '  "2"  NULL' in preview and '  "3"  "正常"' in preview, "列名截断或空串预览错误")
        total = step.count
    with station(binary, root, store) as step:
        check(not step("runtime-status")["stations"], "读取完成记录时启动了站端")
        full_name, full = take_csv(step, (a, result, wait))
        check(full == (f'id,{ALIAS}\n1,""\n2,\n3,正常\n').encode(), "完整表头、空串引号和空值未保留")
        denied(step, "duplicate-detail", PEER, full_name)
        count_name, counts = take_csv(step, (b, totals, summary))
        check(count_name != full_name and counts == "全部,有值\n3,2\n".encode(), "统计有误或串回合")
        denied(step, "duplicate-count", PEER, count_name)
        total += step.count
    print("三条 JSON 中两条备注有值，空串和 null 保持不同。会话重开后完整 CSV 保留 129 字列名，预览只显示 128 字。")
    return total, 2


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-query-cells-") as tmp:
        root = Path(tmp).resolve()
        station_binary = root / ("station.exe" if os.name == "nt" else "station")
        build(station_binary)
        count, sessions = exercise(station_binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个会话，临时目录已清理。")
