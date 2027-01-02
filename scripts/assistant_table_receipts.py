"""核对四类表格任务的完成回执、重开后的私聊答复和可选的 0.1.77 旧记录。"""

import argparse
import hashlib
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_pc import answer
from assistant_tables import run, setup, sheet, take, take_csv
from bootstrap import check
from demo import build
from host_files import Lab, NORMAL


V77 = "37f393ed13117ea53365b7468ec3e40fa7e7ca89f0101a2f939ac4550ede1698"


def submit(step, task, background, legacy):
    agent = "claude" if background else "codex"
    request = run(step, agent, task, "核对" + task, task + ".csv",
                  background=background, query=task == "表格查询")
    result = request[1]
    prefix = f"{result['job']}  {task}  已完成"
    expected = prefix if legacy else prefix + "  " + task + "完成"
    terminal = [line for line in result["stdout"].splitlines() if line.startswith(prefix)]
    check(terminal == [expected] and result["task"] == task and ("state" not in result or result["state"] == "done"),
          (task, "终态回执不符", terminal))
    return request


def replay(binary, submitter, root, legacy):
    before, after = Lab(submitter, root), Lab(binary, root)
    for group, tasks in (("summary", ("表格概览", "表格统计")), ("files", ("表格查询", "表格转Excel"))):
        store = root / group
        with before.session(NORMAL, store) as step:
            setup(step)
            first = submit(step, tasks[0], False, legacy)
            second = submit(step, tasks[1], True, legacy)
            check(first[1]["job"] != second[1]["job"], "两个任务共用编号")

        # A status read must preserve the old terminal message and history hash.
        history = store / "session.json"
        saved = history.read_bytes()
        with after.session(NORMAL, store) as step:
            check(not step("runtime-status")["stations"], "重开启动了算力站")
            check(history.read_bytes() == saved, "读取历史时改写了任务记录")
            if group == "summary":
                for agent, request in (("codex", first), ("claude", second)):
                    item = answer(step, request)
                    check("file" not in item and item["parts"] == [f"[{agent}] " + request[1]["result"]],
                          "私聊摘要混入表格预览或终端回执")
            else:
                _, data = take_csv(step, first)
                check(data.decode("utf-8-sig").splitlines() == ["item,qty", "hat,2", "cup,3", "hat,1"],
                      "领取的 CSV 与原查询不符")
                _, book = take(step, answer(step, second), "excel")
                sheet(book)
            check(not step("runtime-status")["stations"], "交付历史结果时重新计算")

        with after.session(NORMAL, store) as step:
            check(not step("runtime-status")["stations"] and not step("status")["pending"],
                  "结果交付后重新启动或重复排队")
    return before.count + after.count, before.sessions + after.sessions


def exercise(binary, work):
    binary = Path(binary).resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix="table-receipts-", dir=work) as tmp:
        count, sessions = replay(binary, binary, Path(tmp).resolve(), False)
    print(f"新版提交并重开通过 {count} 次交互、{sessions} 个外层会话。")
    return count, sessions


def checked_previous(path, root):
    check(os.name == "nt", "旧体验包对照需要 Windows x64")
    data = path.read_bytes()
    check(hashlib.sha256(data).hexdigest() == V77, "这不是已核验的 0.1.77 离线体验包 station.exe")
    previous = root / "station-v77.exe"
    previous.write_bytes(data)
    return previous


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--station", type=Path, help="已编译的本项目离线 station 程序，省略时使用本地 Go 禁网构建")
    parser.add_argument("--v77-station", type=Path, help="可选的 Windows x64 0.1.77 离线体验包 station.exe")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="offline-table-receipts-") as tmp:
        root = Path(tmp).resolve()
        try:
            old = checked_previous(args.v77_station, root) if args.v77_station else None
        except (OSError, RuntimeError) as exc:
            parser.error(str(exc))
        if args.station:
            binary = args.station.resolve(strict=True)
        else:
            binary = root / ("station.exe" if os.name == "nt" else "station")
            build(binary)
        count, sessions = exercise(binary, root)
        if old:
            with tempfile.TemporaryDirectory(prefix="upgrade-table-", dir=root) as upgrade:
                more, extra = replay(binary, old, Path(upgrade), True)
            print(f"0.1.77 提交后由新版重开通过 {more} 次交互、{extra} 个外层会话。")
            count += more
            sessions += extra
    print(f"表格回执共通过 {count} 次交互、{sessions} 个外层会话，临时目录已清理。")
