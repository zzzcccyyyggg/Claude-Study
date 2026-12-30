"""Drive simulated assistant observations and a fixed self-check over local pipes."""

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
    count = 0
    peer = "主控"

    def step(op, action=None, **fields):
        nonlocal count
        count += 1
        proc.stdin.write(json.dumps(dict(op=op, **fields)).encode("ascii") + b"\n")
        proc.stdin.flush()
        line = proc.stdout.readline()
        check(line, f"第 {count} 步没有收到 {op} 的结果")
        reply = json.loads(line)
        check(reply.get("action") == (action or op), (count, op, reply))
        return reply

    def tick(**observations):
        return step("bridge-tick", tick=dict(elapsed_ms=1000, **observations))

    def message(mid, text, action="forward", **fields):
        incoming = dict(id=mid, title=peer, side="L", text=text)
        return step("message", action, message=incoming, **fields)

    def deliver(request, expected, notice=False):
        item = step("dispatch-peek", "notice" if notice else "outbox")
        check(item["to"] == peer and item["request"] == request and
              expected in "".join(item["parts"]), item)
        if notice:
            check(item["kind"] == "ack", item)
        evidence = []
        for part in item["parts"]:
            before = [dict(side="L", text="合成前文")]
            after = before + [dict(side="R", text=part)]
            evidence.append(dict(title=peer, before=before, checks=[dict(after=after)]))
        ack = step("verify-delivery", "ack", id=item["id"], delivery=evidence)
        check(ack["id"] == item["id"], ack)
        step("ack", "error", id=item["id"])

    first = dict(title=peer, rows=[dict(side="L", text="旧消息")])
    group = dict(title="项目组(3)", group=True,
                 rows=[dict(side="L", sender="张三", text="@助手 较早的消息")])
    new_row = dict(side="L", text="@codex 请做一次本地自检")
    screen = dict(title=peer, rows=[*first["rows"], new_row])
    route = step("status")
    check(route["linked"] and route["pending"] == 0 and route["mode"] == "auto", route)
    for snapshot in (first, group):
        prime = tick(screen=snapshot, dispatch=True)
        check(prime["selection"] == "prime" and not prime["items"] and not prime["assistants"], prime)
    check(tick(unread=[peer])["to"] == peer, "没有选中主控")
    check(not tick(screen=first)["items"], "重复读取了旧消息")
    turn = tick(screen=screen, dispatch=True)
    check(len(turn["items"]) == len(turn["assistants"]) == 1, turn)
    task, sent = turn["items"][0], turn["assistants"][0]
    rid = task["id"]
    check(task["action"] == "forward" and task["work"] == route["work"] and
          task["thread"] == "ext-codex" and task["peer"] == peer, task)
    check(sent["action"] == "assistant" and sent["id"] == rid and sent["next"] == "wait"
          and sent["steps"] == ["open", "list", "create", "before", "idle", "send"]
          and sent["choice"]["agent"] == "codex" and sent["can_compute"], sent)
    check(not step("assistant", assistant={})["items"], "同一请求被再次派发")
    step("backend", "error", id=rid, backend=dict(kind="wait", handle=sent["handle"],
                                                  envelope=dict(ok=True, result=dict(wait=dict(satisfied=True)))))
    step("assistant", "error", id=rid, assistant=dict(use_result=True))
    deliver(rid, "已开始处理", notice=True)
    print("1. 合成微信整屏只转交新消息。模拟助手已经接收，空观察没有编造答复。")

    job = step("compute", "completed", id=rid, task="自检")
    check(job["work"] == route["work"] and job["slot"] == route["slot"] and job["job"]
          and job["requests"].count("run") == 1 and job["result"] == "算力站自检已完成。", job)
    status = step("assistant-status")
    check(len(status["items"]) == 1, status)
    state = status["items"][0]
    check(state["id"] == rid and state["next"] == "wait" and state["synthetic"]
          and not state["can_compute"] and state["has_result"], state)
    previous = proc
    proc = start()
    check(previous is not proc and previous.returncode == 0, "站端未正常重启")
    check(step("assistant-status") == status, "重启后丢失原任务结果")
    step("compute", "error", id=rid, task="自检")
    done = step("assistant", id=rid, assistant=dict(use_result=True))
    check(done["next"] == "completed" and done["handle"] == sent["handle"]
          and done["steps"] == ["wait", "after"], done)
    deliver(rid, job["result"])
    check(not step("assistant-status")["items"], "自检请求未结束")
    print("2. 站端实际完成一次固定自检。重启后用原结果生成合成答复画面，核对回执并拒绝重复运行。")

    def follow(mid, model, effort, handle, replace):
        request = message(mid, "合成问题 " + mid)
        check(request["session"] == task["session"] and request["thread"] == task["thread"], request)
        answer = "合成答复 " + mid
        reply = step("assistant", id=request["id"], assistant=dict(answer=answer))
        check(reply["id"] == request["id"] and reply["next"] == "completed"
              and reply["choice"] == dict(agent="codex", model=model, effort=effort)
              and ("create" in reply["steps"]) == replace
              and (reply["handle"] != handle) == replace, reply)
        deliver(request["id"], answer)
        return reply["handle"]

    change = message("select", "/模型 TRIAL-1 HIGH", "reply")
    reply_notice(step, peer, change["text"])
    check("模型名按小写" in change["text"] and "trial-1" in change["text"], change)
    handle = follow("two", "trial-1", "high", sent["handle"], True)
    follow("three", "trial-1", "high", handle, False)
    failed = message("residual", "/模型 TRIAL-2 ULTRA", "reply", mode="close-failed")
    reply_notice(step, peer, failed["text"])
    check("旧会话没关掉" in failed["text"] and "trial-2" in failed["text"], failed)
    follow("four", "trial-2", "ultra", handle, True)
    check(step("status")["pending"] == 0, "仍有未完成的回合")
    step("dispatch-peek", "error")
    print("3. 大写模型名已归一化，同一会话多轮复用句柄。旧终端关闭失败后，新回合只使用新句柄。")
    return count


def main():
    with tempfile.TemporaryDirectory(prefix="assistant-") as tmp:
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

            count = exercise(start)
    print(f"通过 {count} 次离线交互和一次进程重启，临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
