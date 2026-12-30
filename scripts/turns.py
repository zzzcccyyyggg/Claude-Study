"""Migrate completed turns and check delayed workspace file ownership offline."""

import base64
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

sys.dont_write_bytecode = True
from bootstrap import check, reply_notice
from bridge_files import tree
from demo import build
from host_files import B, HISTORY, Lab, NORMAL, message


A = "主控"
CONTACTS = [dict(name=A, agent="claude"), dict(name=B, agent="codex")]


def finish(step, peer, **fields):
    task = message(step, "ask-" + peer, peer, "forward", text="核对当前状态")
    done = step("act", "completed", id=task["id"], **fields)
    if "task" in fields:
        check(done["slot"] == 1 and done["job"] and "run" in done["requests"], done)
    answer = step("dispatch-peek", "outbox")
    check(answer["request"] == task["id"] and answer["to"] == peer, answer)
    step("ack", id=answer["id"])


def prepare(step, gap):
    step("roster", roster=dict(contacts=CONTACTS))
    finish(step, B, answer="已完成核对。")
    if gap:
        step("advance", "flushed", seconds=gap)
        finish(step, A, task="自检")
    else:
        finish(step, A, answer="已完成汇总。")
    # Move the first peer to the second position without changing its slot.
    step("roster", roster=dict(contacts=CONTACTS[::-1]))
    check(step("status")["pending"] == 0, "仍有未结束的请求")
    step("dispatch-peek", "error")


def transfer(lab, op, source, target):
    lab.count += 1
    result = subprocess.run([lab.binary, "-offline-" + op, source, target],
                            cwd=lab.cwd, env=lab.env, stdin=subprocess.DEVNULL,
                            capture_output=True, timeout=45)
    check(result.returncode == 0 and len(result.stdout.splitlines()) == 1,
          (op, result.returncode, result.stderr.decode("utf-8", "replace")))
    report = json.loads(result.stdout)
    check(report["action"] == op and report["comm"] == "ws02" and report["work"] == "ws01", report)
    if op.startswith("host-"):
        check(report["history"] is False and report["routes"] == 1 and report["cli"] == NORMAL, report)
    return report["files"]


def inspect(files, mode, gap):
    check(HISTORY not in files, "目录中意外包含完整历史")
    prefix = ("home/ws02/" if mode == "host" else "") + ".wxbridge/"
    slots = json.loads(files[prefix + "peers.json"])["slots"]
    check(slots == {A: 1, B: 2}, slots)
    first, = json.loads(files[prefix + "turns.json"])
    second, = json.loads(files[prefix + "peers/2/turns.json"])
    for item, agent in ((first, "claude"), (second, "codex")):
        check(item == dict(target=agent, start=item["start"], end=item["start"])
              and item["end"] > 0, item)
    check(abs(first["end"] - second["end"] - gap) < 0.000001, (first, second))


def publish(step, name):
    data = base64.b64encode(("合成内容 " + name).encode()).decode("ascii")
    saved = step("workspace-output", output=dict(action="put", name=name, data=data))
    check(any(f["name"] == name and f["state"] == "pending" for f in saved["items"]), saved)
    return data


def scan(step):
    step("advance", "flushed", seconds=10)
    step("dispatch-peek", "error")
    step("advance", "flushed", seconds=10)


def states(step, expected):
    rows = step("workspace-output", output=dict(action="list"))["items"]
    check({item["name"]: item["state"] for item in rows} == expected, (rows, expected))


def unavailable(step, peer, name):
    reply = message(step, "claim-" + peer + name, peer, "reply", text="/取 " + name)
    check("attachment" not in reply and "receipt" not in reply
          and reply["file"]["reason"] == "not-found", reply)
    reply_notice(step, peer, reply["text"])


def boundary(step):
    check(step("status")["pending"] == 0, "已完成的请求重新入队")
    step("dispatch-peek", "error")
    wanted = {}
    for delay in (59, 60, 61):
        step("advance", "flushed", seconds=59 if delay == 59 else 1)
        name = f"第{delay}秒.txt"
        data = publish(step, name)
        if delay <= 60:
            wanted[name] = data
    scan(step)
    states(step, {"第59秒.txt": "queued", "第60秒.txt": "queued", "第61秒.txt": "unclaimed"})
    while wanted:
        note = step("dispatch-peek", "notice")
        check(note["kind"] == "output" and note["file"]["status"] == "queued" and note["to"] == A, note)
        packet = note["attachment"]
        check(wanted.pop(packet["name"]) == packet["data"], packet)
        step("ack", id=note["id"])
        step("ack", "error", id=note["id"])
    step("dispatch-peek", "error")
    unavailable(step, B, "第60秒.txt")
    unavailable(step, A, "第61秒.txt")


def overlap(step):
    step("advance", "flushed", seconds=1)
    publish(step, "共同.txt")
    scan(step)
    states(step, {"共同.txt": "ambiguous"})
    recipients = []
    for _ in CONTACTS:
        notice = step("dispatch-peek", "notice")
        check(notice["kind"] == "output" and notice["file"]["status"] == "ambiguous"
              and "attachment" not in notice and "共同.txt" in "".join(notice["parts"]), notice)
        recipients.append(notice["to"])
        step("ack", id=notice["id"])
    check(sorted(recipients) == sorted([A, B]), recipients)
    step("dispatch-peek", "error")


def revoke(step):
    step("advance", "flushed", seconds=1)
    publish(step, "移除前.txt")
    step("roster", roster=dict(contacts=[CONTACTS[1]]))
    step("roster", roster=dict(contacts=CONTACTS))
    step("advance", "flushed", seconds=1)
    publish(step, "恢复后.txt")
    scan(step)
    states(step, {"移除前.txt": "revoked", "恢复后.txt": "unclaimed"})
    step("dispatch-peek", "error")
    unavailable(step, A, "移除前.txt")
    unavailable(step, B, "移除前.txt")
    unavailable(step, A, "恢复后.txt")


def pending_migration(lab):
    name = "待归属.txt"
    restored = {}
    results = {}

    def resume(store):
        with lab.session(NORMAL, store) as step:
            states(step, {name: "pending"})
            step("advance", "flushed", seconds=1)
            finish(step, A, answer="甲已核对。")
            for _ in range(2):
                step("advance", "flushed", seconds=10)
            item, = step("workspace-output", output=dict(action="list"))["items"]
            check(item["name"] == name, item)
            notices = []
            for _ in range(2 if item["state"] == "ambiguous" else 1):
                note = step("dispatch-peek", "notice")
                check(note["kind"] == "output" and note["file"]["name"] == name, note)
                notices.append((note["to"], note["file"]["status"], "attachment" in note))
                step("ack", id=note["id"])
            step("dispatch-peek", "error")
            return item["state"], sorted(notices)

    with tempfile.TemporaryDirectory(prefix="pending-", dir=lab.cwd) as tmp:
        source = Path(tmp) / "source"
        with lab.session(NORMAL, source) as step:
            step("roster", roster=dict(contacts=CONTACTS))
            finish(step, B, answer="乙已核对。")
            step("advance", "flushed", seconds=10)
            publish(step, name)
        for mode in ("bridge", "host"):
            directory = Path(tmp) / mode
            count = transfer(lab, mode + "-export", source, directory)
            check(HISTORY not in tree(directory), "待归属文件迁移意外带入完整历史")
            restored[mode] = lab.cwd / f"{mode}-pending"
            check(transfer(lab, mode + "-import", directory, restored[mode]) == count, mode)
        results["source"] = resume(source)
    # The same next turn can change ownership before the second stable scan.
    for mode, store in restored.items():
        results[mode] = resume(store)
    expected = ("ambiguous", sorted((peer, "ambiguous", False) for peer in (A, B)))
    check(all(result == expected for result in results.values()), results)


def exercise(exe, root):
    lab = Lab(exe, root)
    cases = []
    with tempfile.TemporaryDirectory(prefix="origins-", dir=root) as tmp:
        for gap in (120, 0):
            source = Path(tmp) / f"source-{gap}"
            with lab.session(NORMAL, source) as step:
                prepare(step, gap)
            for mode in ("bridge", "host"):
                directory = Path(tmp) / f"{mode}-{gap}"
                count = transfer(lab, mode + "-export", source, directory)
                files = tree(directory)
                check(count == len(files), (mode, count, len(files)))
                inspect(files, mode, gap)
                for case in ((boundary, revoke) if gap else (overlap,)):
                    store = root / f"{mode}-{case.__name__}"
                    check(transfer(lab, mode + "-import", directory, store) == count, mode)
                    cases.append((mode, case, store))
    check(not Path(tmp).exists(), "原会话与中转目录仍存在")
    print("1. 两位联系人均已完成答复。通信区和整机导出均按固定编号保存处理时间。")
    for mode, case, store in cases:
        with lab.session(NORMAL, store) as step:
            case(step)
        if case == boundary:
            with lab.session(NORMAL, store) as step:
                states(step, {"第59秒.txt": "sent", "第60秒.txt": "sent", "第61秒.txt": "unclaimed"})
                step("advance", "flushed", seconds=10)
                step("dispatch-peek", "error")
    print("2. 两种迁移后，第 59、60 秒的文件均只交给自检发起人，第 61 秒无人匹配。重启未重发。")
    print("3. 会话重叠时两人只收到提醒。移除联系人再加回，旧文件和旧回合均未恢复授权。")
    pending_migration(lab)
    print("4. 迁移前放入的文件在甲开始前 1 秒生成。原会话和两种迁移均只提醒甲乙，无附件。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="turns-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次离线交互，启动了 {sessions} 个会话进程，临时目录已清理。")
