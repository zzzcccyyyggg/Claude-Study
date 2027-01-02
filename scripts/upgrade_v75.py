"""Replay v0.1.75 histories before recovery, between identical replies and after confirmation."""

import argparse
import hashlib
import os
from pathlib import Path
import shutil
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_lost_jobs import idle, outstanding, peek, reject_replay, submit, wrong
from bootstrap import check
from demo import build
from host_files import EMPTY, Lab, NORMAL, message, panel
from reattach import supervised
from upgrade_v71 import history
from workers import verify


V75 = "4c7d587790b19ede62848a940062b57c77d4e56afaa90ee273c8084037fc49c6"


def records(store, jobs, prefix, *, recovered):
    rows = history(store / "session.json")
    check(rows and all(row["Revision"] == 44 for row in rows)
          and rows[:len(prefix)] == prefix, "升级后旧历史或版本改变")
    requests = [row["Request"] for row in rows]
    check([r["id"] for r in requests if r["op"] == "compute"] == [j.key["id"] for j in jobs]
          and not any(r["op"] in ("wait", "cancel") for r in requests)
          and [r for r in requests if r["op"] == "lost-jobs"] == ([{"op": "lost-jobs"}] if recovered else []),
          "任务被重派、旧结果被重新领取或中断记录次数错误")
    return rows


def recover(lab, store, jobs, prefix):
    with lab.session(NORMAL, store) as step:
        idle(step, 3, 0)
        rows = records(store, jobs, prefix, recovered=True)
        check(len(rows) == len(prefix) + 1, "冷启动额外写入了历史")
        reject_replay(step, store / "session.json", jobs)
        items = []
        for job in jobs[:2]:
            item = peek(step, job)
            wrong(step, item)
            verify(step, item, job.peer, True)
            items.append(item)
        items.append(peek(step, jobs[2]))
        check(items[1]["parts"] == items[2]["parts"] and items[1]["to"] != items[2]["to"]
              and len({item["id"] for item in items}) == 3, "两个私聊的同文提示发生串用")
    return items, records(store, jobs, rows, recovered=True)


def finish(lab, store, jobs, items, partial):
    with lab.session(NORMAL, store) as step:
        idle(step, 1, 0)
        for item in items[:2]:
            step("ack", "error", id=item["id"])
        last = peek(step, jobs[2])
        check(last == items[2], "升级后已确认的同文提示替代了待确认项")
        wrong(step, last)
        verify(step, last, jobs[2].peer, True)
        step("dispatch-peek", "error")
        idle(step, 0, 0)
    return records(store, jobs, partial, recovered=True)


def closed(lab, store, jobs, items, complete):
    checkpoint = store / "session.json"
    before = checkpoint.read_bytes()
    with lab.session(NORMAL, store) as step:
        idle(step, 0, 0)
        for item in items:
            step("ack", "error", id=item["id"])
        step("dispatch-peek", "error")
    check(checkpoint.read_bytes() == before and records(store, jobs, complete, recovered=True) == complete,
          "已确认会话重新产生了回执或被改写")


def channel_upgrade(before, after, store):
    """Old private answers stay closed. Only new answers may queue a channel hint."""
    peer = "主控"
    text = "整理完成，见 data/transfer/out/报告.txt"
    hint = "答复里提到了 out/ 里的文件，但文件通道没打开（管理页面里这个通讯区的「文件通道」开关），发不回来"
    record = store / "session.json"

    def answer(step, mid):
        task = message(step, mid, peer, "forward", text="请整理资料")
        step("act", "completed", id=task["id"], answer=text)
        body = step("dispatch-peek", "outbox")
        check(body["to"] == peer and body["request"] == task["id"] and not body.get("attachment"),
              "正文收件人、请求号或附件不符")
        step("ack", id=body["id"])

    with before.session(EMPTY, store) as step:
        panel(step, "", dict(name="甲工作区"), 202)
        panel(step, "", dict(name="甲通讯区", role="comm", target="ws01"), 202)
        answer(step, "old")
        step("dispatch-peek", "error")
    prefix = history(record)
    check(prefix and all(row["Revision"] == 44 and "MissingChannel" not in row for row in prefix),
          "旧版出现新提示标记")
    with after.session(EMPTY, store) as step:
        step("dispatch-peek", "error")
        check(not step("status")["files"], "升级意外打开文件通道")
        answer(step, "new")
        item = step("dispatch-peek", "notice")
        check(item["to"] == peer and item["parts"] == [hint] and item["kind"] == "reply"
              and not any(item.get(k) for k in ("file", "name", "attachment", "receipt")),
              "新提示有误或夹带文件数据")
    with after.session(EMPTY, store) as step:
        check(step("dispatch-peek", "notice") == item, "重开时待发文字或收件人改变")
        step("ack", id=item["id"])
        step("ack", "error", id=item["id"])
    with after.session(EMPTY, store) as step:
        step("dispatch-peek", "error")
        check(not step("status")["files"], "确认提示后文件通道被打开")
    rows = history(record)
    marked = [row for row in rows if row.get("MissingChannel")]
    check(rows[:len(prefix)] == prefix and len(marked) == 1 and marked[0]["Request"]["op"] == "act",
          "升级改写旧答复或重复排入新提示")
    print(f"保留旧版 {len(prefix)} 条文件通道相关记录，旧答复未补发。新答复只提示一次，重开前后均未开通文件。")


def exercise(binary, root, previous):
    if os.name != "nt":
        raise RuntimeError("旧版程序对照仅支持 Windows x64")
    data = previous.read_bytes()
    check(hashlib.sha256(data).hexdigest() == V75, "需要已核验的 v0.1.75 Windows x64 离线体验包 station.exe")
    with tempfile.TemporaryDirectory(prefix="upgrade-v75-", dir=root) as tmp:
        work = Path(tmp).resolve()
        old = work / "station-v75.exe"
        with old.open("xb") as out:
            out.write(data)
        before, after = Lab(old, work), Lab(binary, work)
        reference, direct, midway = work / "旧版对照", work / "待收取", work / "待末条"
        with supervised(old, work, reference) as step:
            jobs = submit(step)
            outstanding(step, jobs)
            check(step.runs == 3, "旧版未提交三项独立站端任务")
            count = step.count
        prefix = records(reference, jobs, [], recovered=False)

        # Fork at each upgrade point only after closing the v0.1.75 writer.
        shutil.copytree(reference, direct)
        items, partial = recover(before, reference, jobs, prefix)
        shutil.copytree(reference, midway)
        complete = finish(before, reference, jobs, items, partial)

        check(recover(after, direct, jobs, prefix) == (items, partial), "升级后回执或对应的历史与旧版不符")
        for store in (direct, midway):
            check(finish(after, store, jobs, items, partial) == complete, "升级后最后一次确认与旧版不符")
        for store in (reference, direct, midway):
            closed(after, store, jobs, items, complete)
        print(f"三项旧任务共 {len(prefix)} 条记录。确认前两条提示后 {len(partial)} 条，"
              f"全部确认后 {len(complete)} 条。三处升级的最终历史一致。")
        channel_upgrade(before, after, work / "未开文件通道")
        return count + before.count + after.count, 1 + before.sessions + after.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--v75-station", type=Path, required=True, help="本项目 v0.1.75 体验包的 station.exe")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="offline-lost-upgrade-") as tmp:
        root = Path(tmp).resolve()
        station = root / "station.exe"
        build(station)
        count, sessions = exercise(station, root, args.v75_station)
    print("旧任务只恢复一次，两个私聊的同文提示独立确认，重开不重派也不重复通知。")
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
