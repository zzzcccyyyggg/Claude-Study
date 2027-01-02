"""Recover three accepted but uncollected jobs without running them again."""

import base64
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from typing import NamedTuple

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_folder import SECOND
from assistant_multi_get import OTHER, denied
from assistant_pc import pc, submit_message
from assistant_stations import history
from assistant_tables import setup
from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, Lab, NORMAL, message
from reattach import supervised
from turns import transfer
from workers import verify


class Job(NamedTuple):
    key: dict
    peer: str
    agent: str
    argv: list
    job: str

    @property
    def warning(self):
        return f"[{self.agent}] 站端任务已提交，但连接中断，结果未知。请核对后再提交。"


def submit(step):
    setup(step)
    key, files = submit_message(step, "codex", {"订单.csv": b"item,qty\nhat,2\n"}, "请打包订单")
    tasks = [(key, PEER, "codex", ["ZIP打包", *files])]
    for mid, who in (("same", PEER), ("different", OTHER)):
        turn = message(step, mid, who, "forward", text="@claude 请做自检")
        sent = step("assistant", id=turn["id"], assistant={})
        check(sent["id"] == turn["id"] and sent["thread"] == turn["thread"]
              and sent["next"] == "wait" and sent["can_compute"] and sent["steps"].count("send") == 1, sent)
        ack = step("dispatch-peek", "notice")
        check(ack["kind"] == "ack" and ack["request"] == sent["id"] and ack["to"] == who, ack)
        step("ack", id=ack["id"])
        tasks.append(({k: sent[k] for k in ("id", "thread", "handle")}, who, "claude", ["自检"]))
    jobs = []
    for key, who, agent, args in tasks:
        argv = [*SECOND, "run", *args, "--bg"]
        row = pc(step, key, argv, "submitted")
        calls = ["put", "run"] if agent == "codex" else ["run"]
        check(row["exit_code"] == 0 and row["slot"] == 2 and row["task"] == args[0]
              and row["requests"] == calls and row["job"] and "result" not in row, row)
        jobs.append(Job(key, who, agent, argv, row["job"]))
    check(len({j.job for j in jobs}) == 3 and all(len({j.key[k] for j in jobs}) == 3
          for k in ("id", "thread", "handle")), "任务、请求、终端或助手句柄没有分开")
    return jobs


def outstanding(step, jobs):
    rows = step("assistant-status", mode="collect")["items"]
    by_id = {x["id"]: x for x in rows}
    check(len(rows) == len(by_id) == 3, rows)
    for job in jobs:
        row = by_id[job.key["id"]]
        check(row["next"] == "wait-station" and row["slot"] == 2 and row["job"] == job.job
              and row["thread"] == job.key["thread"] and row["agent"] == job.agent
              and not row["can_compute"] and not row["has_result"], row)
    station, = step("runtime-status")["stations"]
    check(station["slot"] == 2 and station["outstanding"] and station["connected"], station)


def idle(step, pending, notices, *, bridge_only=False):
    state = step("status")
    check((state["pending"], state["notices"]) == (pending, notices), state)
    check(not step("assistant-status", mode="collect")["items"], "未领取的回执被重新提交给助手")
    # A bridge-only transfer does not carry the host's multi-station configuration.
    if bridge_only:
        step("jobs", "error", slot=2)
    check(not step("jobs", slot=1 if bridge_only else 2)["jobs"], "旧任务在空站点上重新出现")
    live = step("runtime-status")
    check(not live["stations"] and "assistant" not in live and not live["files"]["results"], live)


def reject_replay(step, checkpoint, jobs):
    before = checkpoint.read_bytes()
    for job in jobs:
        pc(step, job.key, job.argv)
        pc(step, job.key, [*SECOND, "wait", job.job])
        step("assistant", "error", id=job.key["id"], assistant={})
        step("wait", "error", id=job.job, slot=2)
        step("cancel", "error", id=job.job, slot=2)
    check(checkpoint.read_bytes() == before, "拒绝旧请求时改写了历史")
    idle(step, 3, 0)


def peek(step, job, *, native=False):
    item = step("dispatch-peek", "notice" if native else "outbox")
    check(item["id"] and item["request"] == ("" if native else job.key["id"])
          and item["parts"] == [job.warning] and item["to"] == job.peer
          and not {"attachment", "file", "receipt"}.intersection(item)
          and (not native or item["kind"] == "answer"), item)
    return item


def wrong(step, item):
    verify(step, item, OTHER if item["to"] == PEER else PEER, False)


def reorder(step):
    row = step("roster", roster=dict(contacts=[dict(name=OTHER, agent="claude"), dict(name=PEER, agent="codex")]))
    check(not row["discarded"], row)


def archive(lab, source, target, jobs):
    before = tree(source)
    snapshot = base64.b64decode(json.loads(before["session.json"])["snapshot"], validate=True)
    wire = lab.cwd / "带历史"
    for op, src, dst in (("host-backup", source, wire), ("host-import", wire, target)):
        lab.count += 1
        p = subprocess.run([lab.binary, "-offline-" + op, src, dst], cwd=lab.cwd, env=lab.env,
                           stdin=subprocess.DEVNULL, capture_output=True, timeout=45, check=True)
        report = json.loads(p.stdout)
        check(report["action"] == op and report["history"] and report["comm"] == "ws02"
              and report["work"] == "ws01" and report["routes"] == 1 and report["cli"] == NORMAL, report)
        if op == "host-backup":
            files = tree(wire)
            check(tree(source) == before and files[HISTORY] == snapshot, "备份改变了原会话或遗漏历史")
            waiting(files, "home/ws02/", jobs)
        check(tree(wire) == files and report["files"] == len(files), "备份目录被改写或丢失文件")
    check(history(source / "session.json") == history(target / "session.json"), "导入时重复恢复了任务")


def waiting(files, prefix, jobs):
    q = json.loads(files[prefix + ".wxbridge/sendq.json"])
    check([(m["to"], m["target"], m["text"]) for m in q] == [(j.peer, j.agent, j.warning) for j in jobs]
          and len({m["id"] for m in q}) == len(jobs)
          and all(m["kind"] == "answer" and "path" not in m for m in q), q)
    check(all(not json.loads(v) for k, v in files.items() if "/queue/" in k and k.endswith(".json"))
          and not any(k.endswith(".zip") for k in files), "恢复产生了新助手请求或未收取的 ZIP")
    return q


def check_history(checkpoint, jobs, lost):
    requests = history(checkpoint)
    check([r["id"] for r in requests if r["op"] == "compute"] == [j.key["id"] for j in jobs]
          and not any(r["op"] in ("wait", "cancel") for r in requests)
          and requests.count({"op": "lost-jobs"}) == lost, "已提交任务数量或冷启动恢复次数不符")
    return requests


def supervised_case(lab):
    store, target = lab.cwd / "监督", lab.cwd / "历史恢复"
    checkpoint = store / "session.json"
    with supervised(lab.binary, lab.cwd, store) as step:
        jobs = submit(step)
        outstanding(step, jobs)
        warm = step("restart-workspace", "restarted")
        check((warm["stations"], warm["jobs"], warm["uploads"]) == (1, 3, 0) and step.runs == 3, warm)
        outstanding(step, jobs)
        step("dispatch-peek", "error")
        count = step.count
    before = check_history(checkpoint, jobs, 0)
    with supervised(lab.binary, lab.cwd, store) as step:
        idle(step, 3, 0)
        check(check_history(checkpoint, jobs, 1) == before + [{"op": "lost-jobs"}], "整关重开未一次收尾")
        cold = step("restart-workspace", "restarted")
        check(not any(cold[k] for k in ("stations", "jobs", "uploads")), cold)
        reject_replay(step, checkpoint, jobs)
        first = peek(step, jobs[0])
        reorder(step)
        wrong(step, first)
        uncertain = [dict(title=PEER, checks=[dict(changed=True), {}])]
        outcome = step("drain", "drained", id=first["id"], index=0, delivery=uncertain)
        check(outcome["done"] and outcome["status"] == "unsure", outcome)
        second = peek(step, jobs[1])
        check(second["id"] != first["id"] and not step.runs, "重启重发了任务或使用了旧回执")
        count += step.count
    archive(lab, store, target, jobs[1:])
    with lab.session(NORMAL, target) as step:
        idle(step, 2, 0)
        check(step("delivery-status")["problems"].count("send-unsure") == 1, "未保留送达不确定记录")
        step("ack", "error", id=first["id"])
        step("drain", "error", id=first["id"], index=0, delivery=uncertain)
        check(peek(step, jobs[1]) == second, "备份后队首或原请求号不符")
        wrong(step, second)
        verify(step, second, PEER, True)
        third = peek(step, jobs[2])
        check(third["parts"] == second["parts"] and third["id"] != second["id"], "不同私聊的同文提示被合并")
    with lab.session(NORMAL, target) as step:
        idle(step, 1, 0)
        step("ack", "error", id=second["id"])
        check(peek(step, jobs[2]) == third, "重开后串到了另一个私聊")
        wrong(step, third)
        verify(step, third, OTHER, True)
        for i, who in enumerate((PEER, OTHER)):
            denied(step, "missing-" + str(i), who, "packed-" + jobs[0].job + ".zip")
        step("dispatch-peek", "error")
    with lab.session(NORMAL, target) as step:
        idle(step, 0, 0)
        step("dispatch-peek", "error")
        step("ack", "error", id=third["id"])
    check_history(target / "session.json", jobs, 1)
    return count, 2


def ordinary(lab, mode, store, target, jobs):
    before, wire = tree(store), lab.cwd / mode
    n = transfer(lab, mode + "-export", store, wire)
    files = tree(wire)
    check(HISTORY not in files and tree(store) == before and len(files) == n, "普通导出混入了历史或改写源目录")
    q = waiting(files, "home/ws02/" if mode == "host" else "", jobs)
    check(transfer(lab, mode + "-import", wire, target) == n and tree(wire) == files, "导入改变了源目录")
    return q


def stored_case(lab):
    store, target, final = lab.cwd / "单进程", lab.cwd / "普通整机", lab.cwd / "普通通信区"
    checkpoint = store / "session.json"
    with lab.session(NORMAL, store) as step:
        jobs = submit(step)
        outstanding(step, jobs)
        reorder(step)
    before = check_history(checkpoint, jobs, 0)
    with lab.session(NORMAL, store) as step:
        idle(step, 3, 0)
        check(check_history(checkpoint, jobs, 1) == before + [{"op": "lost-jobs"}], "单进程重开未一次收尾")
        reject_replay(step, checkpoint, jobs)
        original = peek(step, jobs[0])
    rows = ordinary(lab, "host", store, target, jobs)
    check(rows[0]["id"] == original["id"] + "-0", "待发记录未保留原分段编号")
    with lab.session(NORMAL, target) as step:
        idle(step, 0, 3)
        first = peek(step, jobs[0], native=True)
        step("ack", "error", id=original["id"])
        wrong(step, first)
        verify(step, first, PEER, True)
        removed = peek(step, jobs[1], native=True)
        step("roster", roster=dict(contacts=[dict(name=OTHER, agent="claude")]))
        step("roster", roster=dict(contacts=[dict(name=PEER, agent="codex"), dict(name=OTHER, agent="claude")]))
        idle(step, 0, 1)
        step("ack", "error", id=removed["id"])
        last = peek(step, jobs[2], native=True)
        check(last["parts"] == removed["parts"] and last["id"] != removed["id"], "撤销一个私聊时影响了同文提示")
    check(ordinary(lab, "bridge", target, final, jobs[2:]) == rows[2:], "迁移后剩余提示的编号或归属变化")
    with lab.session(NORMAL, final) as step:
        idle(step, 0, 1, bridge_only=True)
        restored = peek(step, jobs[2], native=True)
        for expired in (first, removed, last):
            step("ack", "error", id=expired["id"])
        wrong(step, restored)
        verify(step, restored, OTHER, True)
    with lab.session(NORMAL, final) as step:
        idle(step, 0, 0, bridge_only=True)
        step("dispatch-peek", "error")
        step("ack", "error", id=restored["id"])


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="lost-jobs-", dir=work) as tmp:
        lab = Lab(binary, Path(tmp))
        count, sessions = supervised_case(lab)
        print("1. 工作区重启保留三项原任务。监督进程完全重开后只记录一次中断，送达不明的提示不重发。")
        stored_case(lab)
        print("2. 普通整机与通信区先后迁移。撤回原私聊权限后，另一位联系人仍能确认自己的同文提示。")
        return count + lab.count, sessions + lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-lost-jobs-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        count, sessions = exercise(station, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
