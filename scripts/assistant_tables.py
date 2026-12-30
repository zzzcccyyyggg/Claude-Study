"""Move a CSV through two isolated assistant turns and check the returned sheet."""

import base64
import io
import os
from pathlib import Path
import sys
import tempfile
from xml.etree import ElementTree as ET
import zipfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND
from assistant_multi_get import OTHER, denied
from assistant_pc import answer, pc, submit_message
from assistant_replies import evidence
from bootstrap import check
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL, message
from results import delivery


DATA = b"item,qty,note\nhat,2,=1+2\ncup,3,\nhat,1,ok\n"


def setup(step):
    step("roster", roster=dict(contacts=[dict(name=PEER, agent="codex"), dict(name=OTHER, agent="claude")]))
    check(step("bridge-tick", tick={})["state"] == "running", "通信区未就绪")
    step("station-mode", mode="multi")


def run(step, agent, task, caption, name, *, background=False, query=False):
    key, paths = submit_message(step, agent, {name: DATA}, caption)
    args = [*SECOND, "run", task, *paths]
    if query:
        args.append("SELECT item, qty FROM 表")
    if background:
        launch = pc(step, key, [*args, "--bg"], "submitted")
        check(launch["exit_code"] == 0 and launch["slot"] == 2
              and launch["stdout"].startswith(launch["job"] + "  " + task + "  "), launch)
        args = ["pc", "wait", launch["job"]]
        step("file-unlink")
        pc(step, key, args)
        step("file-link")
    result = pc(step, key, args, "completed")
    check(result["exit_code"] == 0 and result["slot"] == 2
          and result["job"] + "  " + task + "  已完成" in result["stdout"]
          and "hat" not in result["result"], result)
    return key, result, args


def take_csv(step, request):
    key, result, argv = request
    pc(step, key, argv)
    done = step("assistant", id=key["id"], assistant=dict(use_result=True))
    check(done["steps"] == ["wait", "after"] and done["next"] == "completed", done)
    step("advance", "flushed", seconds=3)
    item = step("dispatch-peek", "outbox")
    check(item["to"] == PEER and item["request"] == key["id"] and item["file"]["status"] == "queued"
          and result["result"] in "".join(item["parts"]), "查询结果未进入自动投递")
    name = item["file"]["name"]
    data = base64.b64decode(item["attachment"]["data"], validate=True)
    check(item["attachment"]["name"] == name and len(data) == item["file"]["size"], "查询附件有误")
    proof = [evidence(PEER, text)[0] for text in item["parts"]]
    media = dict(title=OTHER, checks=[dict(changed=True, cleared=True)])
    wrong = step("verify-delivery", "unconfirmed", id=item["id"], delivery=[*proof, media])
    check(wrong["index"] == len(proof) and wrong["state"]["reason"] == "wrong-chat", wrong)
    media["title"] = PEER
    step("verify-delivery", "ack", id=item["id"], delivery=[*proof, media])
    return name, data


def take(step, item, tag):
    name = item["file"]["name"]
    denied(step, tag + "-other", OTHER, name)
    claim = message(step, tag + "-claim", PEER, "reply", text="/取 " + name)
    data = base64.b64decode(claim["attachment"]["data"], validate=True)
    check(claim["to"] == PEER and claim["attachment"]["name"] == name and len(data) == item["file"]["size"],
          "错误的文件或领取人")
    check(delivery(step, claim["receipt"], PEER, "ack")["id"] == claim["receipt"], "确认文件失败")
    return name, data


def sheet(data):
    with zipfile.ZipFile(io.BytesIO(data)) as book:
        doc = ET.fromstring(book.read("xl/worksheets/sheet1.xml"))
    cells = {c.get("r"): c for c in doc.findall(".//{*}c")}
    values = {k: "".join(v.itertext()) for k, v in cells.items()}
    check(values == dict(A1="item", B1="qty", C1="note", A2="hat", B2="2", C2="=1+2",
                         A3="cup", B3="3", A4="hat", B4="1", C4="ok"), values)
    check(sum(int(cells[f"B{i}"].findtext("{*}v")) for i in (2, 3, 4)) == 6
          and cells["C2"].get("t") == "inlineStr" and doc.find(".//{*}f") is None, "数值或文本单元格不符")


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="tables-", dir=work) as tmp:
        root = Path(tmp)
        lab = Lab(binary, root)
        first, second = root / "summary", root / "files"
        with lab.session(NORMAL, first) as step:
            setup(step)
            overview = run(step, "codex", "表格概览", "请看表头", "清单.csv")
            stats = run(step, "claude", "表格统计", "请复核数量", "明细.csv", background=True)
            check(overview[1]["stdout"].endswith('数据行数：3\n列名：["item", "qty", "note"]'), overview)
            check(all(x in stats[1]["stdout"] for x in ('"qty"（BIGINT）：不同值约 3', '最小 "1"', '最大 "3"',
                                                       '平均 "2"', '空值 33.33%')), stats)
        with lab.session(NORMAL, first) as step:
            for req in [overview, stats]:
                item = answer(step, req)
                check("file" not in item and "hat" not in "".join(item["parts"]), item)
        print("1. 同一私聊分别请求概览和统计。二号站按列汇总，撤权时无法取回，重启后聊天只收到简短答复。")
        with lab.session(NORMAL, second) as step:
            setup(step)
            query = run(step, "codex", "表格查询", "请列出明细", "查询.csv", query=True)
            check('结果行数：3\n列名：["item", "qty"]\n  "hat"  "2"\n  "cup"  "3"\n  "hat"  "1"' in query[1]["stdout"],
                  query)
            workbook = run(step, "claude", "表格转Excel", "请转成表格", "转换.csv", background=True)
            check("Excel：成果/sheet-" in workbook[1]["stdout"], workbook)
        with lab.session(NORMAL, second) as step:
            csv_name, csv = take_csv(step, query)
            check(csv.decode("utf-8-sig").splitlines() == ["item,qty", "hat,2", "cup,3", "hat,1"], "查询预览与 CSV 不符")
            xlsx_name, xlsx = take(step, answer(step, workbook), "excel")
            sheet(xlsx)
        print("2. 两个助手各交回一份成果。核对 CSV 预览和工作簿单元格，三项数量之和为 6，等号开头的内容保持文本。")
        with lab.session(NORMAL, second) as step:
            denied(step, "again-csv", PEER, csv_name)
            denied(step, "again-sheet", PEER, xlsx_name)
        print("3. 其他联系人不能领取，原私聊确认后重启也无法重复领取。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-tables-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        count, sessions = exercise(station, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
