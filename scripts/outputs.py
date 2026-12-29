"""Exercise offline publication, claim receipts and ambiguous recipients."""

import base64
from contextlib import contextmanager, ExitStack
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading

sys.dont_write_bytecode = True
from bootstrap import check
from demo import build


def exercise(start):
    proc = start()
    count = 0

    def step(op, action=None, **fields):
        nonlocal count
        count += 1
        proc.stdin.write(json.dumps(dict(op=op, **fields)).encode("ascii") + b"\n")
        proc.stdin.flush()
        line = proc.stdout.readline()
        check(line, f"第 {count} 步未收到 {op} 的结果")
        reply = json.loads(line)
        check(reply.get("action") == (action or op), (count, op, reply))
        return reply

    def put(name, payload):
        data = base64.b64encode(payload).decode("ascii")
        reply = step("workspace-output", output=dict(action="put", name=name, data=data))
        check(reply["work"] == "ws01" and reply["comm"] == "ws02", reply)
        check(dict(name=name, size=len(payload), state="pending") in reply["items"], reply)
        check("attachment" not in reply, reply)

    def scans():
        step("advance", "flushed", seconds=10)
        step("dispatch-peek", "error")
        step("advance", "flushed", seconds=10)

    def message(key, peer, text, action="forward"):
        return step("message", action, message=dict(id=key, side="L", title=peer, text=text))

    def check_bytes(item, name="日报.txt", payload=b"ok"):
        check(item["to"] == "主控" and item["file"]["status"] == "queued", item)
        attachment = item["attachment"]
        check(attachment["name"] == name and
              base64.b64decode(attachment["data"], validate=True) == payload, item)

    def ack(item):
        check(step("ack", id=item["id"])["id"] == item["id"], item)
        step("ack", "error", id=item["id"])

    put("日报.txt", b"ok")
    scans()
    note = step("dispatch-peek", "notice")
    check(note["kind"] == "output" and note["id"].startswith("notice-"), note)
    check_bytes(note)
    print("1. 两次扫描确认日报已稳定，主控收到原始字节。")

    old = proc
    proc = start()
    check(proc is not old and old.returncode == 0, "上个离线进程没有正常退出")
    check(step("dispatch-peek", "notice") == note, "重启后未确认的通知改变")
    ack(note)
    step("dispatch-peek", "error")
    print("2. 重启后保留未确认通知，重复确认被拒绝。")

    claim = message("manual", "主控", "/取 日报", "reply")
    check_bytes(claim)
    receipt = claim["receipt"]
    check(receipt and receipt != note["id"], claim)
    step("ack", "error", id=receipt)
    evidence = [dict(title="主控", checks=[dict(changed=True, cleared=True)])]
    check(step("verify-delivery", "ack", id=receipt, delivery=evidence)["id"] == receipt, claim)
    step("verify-delivery", "error", id=receipt, delivery=evidence)
    print("3. 私聊按文件名再次领取，独立回执经合成投递结果确认，只能确认一次。")

    put("周报.txt", b"weekly")
    task = message("mentioned", "主控", "请给我本周的工作汇总")
    step("act", "completed", id=task["id"], answer="本周汇总见 data/transfer/out/周报.txt")
    reply = step("dispatch-peek", "outbox")
    check(reply["request"] == task["id"] and reply["to"] == "主控", reply)
    ack(reply)
    mentioned = step("dispatch-peek", "notice")
    check(mentioned["request"] == task["id"] and mentioned["kind"] == "output", mentioned)
    check_bytes(mentioned, "周报.txt", b"weekly")
    ack(mentioned)
    scans()
    step("dispatch-peek", "error")
    print("4. 答复提到周报后立即补发该文件，随后扫描没有重复投递。")

    peers = ("主控", "同事")
    step("roster", roster=dict(contacts=[dict(name=p, agent="codex") for p in peers]))
    tasks = [message(f"active-{i}", peer, "请总结今日结果") for i, peer in enumerate(peers)]
    check(tasks[0]["thread"] != tasks[1]["thread"], tasks)
    for task in tasks:
        step("act", "completed", id=task["id"], answer="汇总完成")
    for task, peer in zip(tasks, peers):
        final = step("dispatch-peek", "outbox")
        check(final["to"] == peer and final["request"] == task["id"], final)
        ack(final)

    put("汇总.txt", b"summary")
    scans()
    notified = []
    for _ in peers:
        notice = step("dispatch-peek", "notice")
        check(notice["kind"] == "output" and notice["file"]["status"] == "ambiguous", notice)
        check("attachment" not in notice and "汇总.txt" in "".join(notice["parts"]), notice)
        notified.append(notice["to"])
        ack(notice)
    check(sorted(notified) == sorted(peers), notified)
    step("dispatch-peek", "error")
    step("advance", "flushed", seconds=10)
    step("dispatch-peek", "error")
    check(step("status")["pending"] == 0, "仍有待处理请求")
    print("5. 两个私聊的处理时间重叠，各收到一条提醒，均未收到附件。")
    return count


def main():
    with tempfile.TemporaryDirectory(prefix="outputs-") as tmp:
        folder = Path(tmp).resolve()
        binary = folder / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        args = [binary, "-offline-zones-store", folder / "state"]
        env = dict(os.environ, TEMP=str(folder), TMP=str(folder), TMPDIR=str(folder))

        @contextmanager
        def session():
            with subprocess.Popen(args, cwd=folder, env=env,
                                  stdin=subprocess.PIPE, stdout=subprocess.PIPE) as station:
                timer = threading.Timer(45, station.kill)
                timer.start()
                try:
                    yield station
                finally:
                    try:
                        station.stdin.close()
                        station.wait()
                    finally:
                        timer.cancel()
                check(station.returncode == 0, f"站端退出码 {station.returncode}")

        with ExitStack() as stack:
            def start():
                stack.close()
                return stack.enter_context(session())

            count = exercise(start)
    print(f"通过 {count} 次离线交互和一次进程重启，临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
