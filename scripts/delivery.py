"""Exercise synthetic text and media delivery across station restarts."""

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
from bootstrap import check, reply_notice
from demo import build


def exercise(start):
    proc = start()
    count = restarts = 0
    peer = "主控"

    def restart():
        nonlocal proc, restarts
        previous = proc
        proc = start()
        check(previous.returncode == 0 and previous is not proc, "离线站端重启失败")
        restarts += 1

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

    def advance(seconds=2):
        step("advance", "flushed", seconds=seconds)

    def message(key, text, action="forward"):
        return step("message", action, message=dict(id=key, title=peer, side="L", text=text))

    def answer(key, text):
        task = message(key, "请给出离线示例" + key)
        step("act", "completed", id=task["id"], answer=text)
        reply = step("dispatch-peek", "outbox")
        check(reply["request"] == task["id"] and reply["to"] == peer, reply)
        return reply

    def sent(text):
        before = [dict(side="L", text="前文")]
        after = before + [dict(side="R", text=text)]
        return dict(title=peer, before=before, checks=[dict(after=after)])

    def drain(item, evidence, status, done, index=0):
        reply = step("drain", "drained", id=item["id"], index=index, delivery=[evidence])
        check(reply["status"] == status and reply["done"] is done and
              reply["id"] == item["id"] and reply["index"] == index, reply)
        return reply["delay_ms"]

    def issue():
        note = step("dispatch-peek", "notice")
        check(note["kind"] == "delivery-issue" and note["to"] == peer and
              len(note["parts"]) == 1 and "attachment" not in note, note)
        return note

    initial = step("delivery-status")
    check(initial["timing"] is None and initial["unsent"] == initial["delay_ms"] == 0, initial)
    text = answer("first", "这是一条需要保留的合成答复。")
    wrong = dict(title="其他对话")
    check(drain(text, wrong, "retry", False) == 0, "切换对话失败不应占用发送间隔")
    restart()
    again = step("dispatch-peek", "outbox")
    check(again["id"] == text["id"] and again["parts"] == text["parts"], again)
    drain(again, wrong, "failed", True)
    saved = step("unsent", id=text["id"], index=0)
    check(saved["to"] == peer and saved["text"] == text["parts"][0], saved)
    step("unsent", "error", id=text["id"], index=1)
    notice = issue()
    check(saved["text"] not in notice["parts"][0], notice)
    drain(notice, dict(title=peer), "pending", False)
    check(drain(notice, sent(notice["parts"][0]), "sent", True) == 1500, notice)
    state = step("delivery-status")
    check(state["unsent"] == 1 and "send-failed" in state["problems"] and state["timing"] is None, state)
    print("1. 重启后继续计数，第二次标题不符时保留原文，说明消息单独确认。")

    long = answer("split", "合成段落" * 420 + "结束。")
    check(len(long["parts"]) == 2 and not long["truncated"], "分段数量不符")
    first, second = map(sent, long["parts"])
    check(drain(long, first, "wait", False) == 1500, "未执行全局发送间隔")
    advance()
    check(drain(long, first, "sent", False) == 1500, "第一段未占用发送间隔")
    state = step("delivery-status")
    timing = state["timing"]
    check(timing["ack"] == 2 and "send" not in timing and timing["read"] == 0, state)
    restart()
    check(step("delivery-status") == state, "发送间隔或计时在重启时丢失")
    left = step("dispatch-peek", "outbox")
    check(left["id"] == long["id"] and left["index"] == 1 and left["parts"] == long["parts"][1:], left)
    step("drain", "error", id=long["id"], index=0, delivery=[first])
    step("ack", "error", id=long["id"])
    check(drain(left, second, "wait", False, 1) == 1500, left)
    advance()
    drain(left, second, "sent", True, 1)
    check(step("delivery-status")["timing"] == timing, "第二段覆盖了第一段的回执计时")
    step("dispatch-peek", "error")
    print("2. 正文先到时沿用开始回执计时，重启保留第二段位置和 1.5 秒发送间隔。")

    name = "出件示例.txt"
    data = base64.b64encode(b"delivery-test").decode("ascii")
    step("workspace-output", output=dict(action="put", name=name, data=data))
    advance(10)
    advance(10)
    output = step("dispatch-peek", "notice")
    check(output["kind"] == "output" and output["to"] == peer and not output["parts"] and
          output["attachment"] == dict(name=name, data=data), output)
    evidence = dict(title=peer, checks=[dict(cleared=True)])
    drain(output, evidence, "unsure", True)
    restart()
    listing = step("workspace-output", output=dict(action="list"))
    check(len(listing["items"]) == 1 and listing["items"][0]["name"] == name and
          listing["items"][0]["state"] == "unsure", listing)
    step("drain", "error", id=output["id"], index=0, delivery=[evidence])
    status = step("delivery-status")
    check(status["unsent"] == 1 and status["timing"] == timing and
          status["problems"][-2:] == ["send-failed", "send-unsure"], status)
    check(step("unsent", id=text["id"], index=0) == saved, "未发出原文发生变化")
    notice = issue()
    check(name in notice["parts"][0] and "/取" in notice["parts"][0], notice)
    advance()
    drain(notice, sent(notice["parts"][0]), "sent", True)
    journal = message("files", "/文件", "reply")
    check(name in journal["text"] and "不确定" in journal["text"], journal)
    bridge = message("bridge", "/桥", "reply")
    check("上一条" in bridge["text"] and "不确定" in bridge["text"], bridge)
    advance(10)
    reply_notice(step, journal["to"], journal["text"])
    reply_notice(step, bridge["to"], bridge["text"])
    step("dispatch-peek", "error")
    final = step("status")
    check(final["pending"] == 0 and final.get("notices", 0) == 0, "仍有未完成请求或通知")
    print("3. 附件仅清空输入框时记为不确定，重启后只发送说明，文件记录和桥状态均可追溯。")
    return count, restarts


def main():
    with tempfile.TemporaryDirectory(prefix="delivery-") as tmp:
        folder = Path(tmp).resolve()
        binary = folder / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        args = [binary, "-offline-zones-store", folder / "state"]
        env = dict(os.environ, TEMP=str(folder), TMP=str(folder), TMPDIR=str(folder))

        @contextmanager
        def session():
            with subprocess.Popen(args, cwd=folder, env=env, stdin=subprocess.PIPE,
                                  stdout=subprocess.PIPE) as station:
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

            count, restarts = exercise(start)
    print(f"通过 {count} 次离线交互和 {restarts} 次进程重启，临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
