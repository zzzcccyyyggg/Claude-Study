"""Keep pc jobs details scoped to each turn, even across a workspace restart."""

import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
if sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_folder import SECOND
from assistant_pc import answer, pc, submit_message
from assistant_tables import setup
from bootstrap import check
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL, message
from reattach import supervised


def start(step):
    setup(step)
    bad, files = submit_message(step, "codex", {"清单.csv": b"a,b\n1\n"}, "检查和导出这份表")
    task = message(step, "selfcheck", PEER, "forward", text="@claude 请在二号站做自检")
    sent = step("assistant", id=task["id"], assistant={})
    good = {k: sent[k] for k in ("id", "thread", "handle")}
    check(sent["can_compute"] and sent["steps"].count("send") == 1 and
          all(v != bad[k] for k, v in good.items()), sent)
    notice = step("dispatch-peek", "notice")
    check(notice["request"] == good["id"] and notice["kind"] == "ack" and notice["to"] == PEER, notice)
    step("ack", id=notice["id"])
    rows = []
    for key, task, args, trace in (
        (bad, "表格查询", [*files, "SELECT * FROM 表"], ["put", "run"]),
        (good, "自检", [], ["run"]),
    ):
        reply = pc(step, key, [*SECOND, "run", task, *args, "--bg"], "submitted")
        check(reply["slot"] == 2 and reply["requests"] == trace and reply["exit_code"] == 0, reply)
        rows.append((key, reply["job"], task))
    check(rows[0][1] != rows[1][1] and step.runs == 2, "任务没有独立提交")
    return rows


def listing(step, row, finished=None):
    key, job, name = row
    out = pc(step, key, [*SECOND, "jobs"], "jobs")
    item, = out["jobs"]
    state = item["state"]
    check(set(out) == {"action", "work", "slot", "jobs", "stdout", "exit_code"} and
          out["slot"] == 2 and out["exit_code"] == 0 and
          item == dict(id=job, task=name, state=state) and
          out["stdout"].startswith(f"{job}  {name}  ") and len(out["stdout"].splitlines()) == 1, out)
    if finished is not None:
        check(state == finished["state"] and out["stdout"] == finished["stdout"].splitlines()[-1], out)
        detail = "列数一致" if state == "failed" else "离线任务目录读写校验通过"
        check(detail in out["stdout"], out)
    return out


def collect(step, store, rows):
    checkpoint = store / "session.json"
    before = checkpoint.read_bytes()
    for key, job, task in rows:
        listing(step, (key, job, task))
        empty = pc(step, key, ["pc", "jobs"], "jobs")
        check(not empty["jobs"] and empty["slot"] == 1 and empty["stdout"] == "还没有任务", empty)
    for i in (0, 1):
        other = rows[1 - i]
        pc(step, rows[i][0], [*SECOND, "wait", other[1]])
        pc(step, dict(rows[i][0], handle=other[0]["handle"]), [*SECOND, "jobs"])
    check(before == checkpoint.read_bytes(), "查询或错误回执改写了会话")
    reboot = step("restart-workspace", "restarted")
    check(reboot["jobs"] == 2 and reboot["stations"] == 1 and not reboot["uploads"], reboot)
    step("file-unlink")
    pc(step, rows[0][0], [*SECOND, "jobs"])
    listing(step, rows[1])
    check([r["id"] for r in step("jobs", slot=2)["jobs"]] == [rows[1][1]], "文件授权已撤销")
    step("file-link")
    receipts = []
    for row in reversed(rows):
        key, job, name = row
        fail = name == "表格查询"
        wait = [*SECOND, "wait", job]
        result = pc(step, key, wait, "failed" if fail else "completed")
        check(result["job"] == job and result["slot"] == 2 and result["exit_code"] == int(fail)
              and set(result["requests"]) == {"wait"} and "path" not in result and result["result"], result)
        before = checkpoint.read_bytes()
        listing(step, row, result)
        pc(step, key, wait)
        check(before == checkpoint.read_bytes(), "查单或重复领取改写了会话")
        receipts.append((key, result, wait))
    public = step("jobs", slot=2)
    check({r["id"] for r in public["jobs"]} == {r[1] for r in rows}
          and all(set(r) == {"id", "state", "task"} for r in public["jobs"]) and
          len(public["jobs"]) == 2 and "stdout" not in public and step.runs == 2, public)
    return receipts


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="details-", dir=work) as tmp:
        root = Path(tmp)
        store = root / "host"
        with supervised(binary, root, store) as step:
            rows = start(step)
            receipts = collect(step, store, rows)
            count = step.count
        print("1. 二号站并行接到自检和表格查询。重启工作区后分别查到自检说明和失败原因，其他回合不能查看。")
        lab = Lab(binary, root)
        with lab.session(NORMAL, store) as step:
            old_jobs = [result["job"] for _, result, _ in receipts]
            for key, result, wait in receipts:
                empty = pc(step, key, [*SECOND, "jobs"], "jobs")
                check(not empty["jobs"] and empty["stdout"] == "还没有任务", empty)
                reply = answer(step, (key, result, wait))
                text = "".join(reply["parts"])
                check(all(job not in text for job in old_jobs) and "列数一致" not in text
                      and "attachment" not in reply, reply)
                pc(step, key, [*SECOND, "jobs"])
            check(not step("runtime-status")["stations"] and not step("status")["pending"], "冷启动触发了补算")
            step("dispatch-peek", "error")
        print("2. 整机冷启动后不再列出旧进程的任务。两个已保存的短答复分别送回原私聊，没有重算。")
        return count + lab.count, 1 + lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-job-details-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
