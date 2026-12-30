"""Exercise dispatch, an offline station job and ordered receipt delivery across two restarts."""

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

    def restart():
        nonlocal proc
        state = step("status")
        check(state["pending"] == 1, state)
        old = proc
        proc = start()
        check(old is not proc and old.returncode == 0, "上个站端进程没有正常退出")
        check(step("status") == state, "重启后分区或待处理数量改变")

    def message(mid, text, action="forward", group=False):
        data = dict(id=mid, side="L", title="主控", text=text)
        if group:
            data.update(title="项目组(3)", sender="张三")
        return step("message", action, message=data)

    def command(mid, text):
        reply = message(mid, text, "reply")
        check(reply["to"] == "主控", reply)
        return reply

    def peek(task, kind, to, contains):
        item = step("dispatch-peek", "outbox" if kind == "final" else "notice")
        check(item["request"] == task["id"] and item["to"] == to
              and item.get("kind", "final") == kind and contains in item["parts"][0], item)
        return item

    def verify(item, wrong=False):
        title = "项目组(3)" if item["to"] == "项目组" else "主控"
        if wrong:
            title = "主控" if title == "项目组(3)" else "项目组(3)"
        evidence = []
        for part in item["parts"]:
            before = [dict(side="L", text="模拟前文")]
            after = before + [dict(side="R", text=part)]
            evidence.append(dict(title=title, before=before, checks=[dict(after=after)]))
        result = step("verify-delivery", "unconfirmed" if wrong else "ack",
                      id=item["id"], delivery=evidence)
        check(result["id"] == item["id"], result)
        if wrong:
            check(result["state"]["reason"] == "wrong-chat", result)
            check(step("dispatch-peek", item["action"]) == item, "错误会话推进了待发队列")
        else:
            step("ack", "error", id=item["id"])

    before = ["› Ask Codex to do anything", "90% context left"]
    idle = dict(wait=dict(satisfied=True, status="running"))

    def handle(task):
        return "term_group" if task["peer"] == "项目组" else "term_private"

    def frame(task, kind, next_kind, **fields):
        data = dict(kind=kind)
        if kind not in ("open", "list", "create"):
            data["handle"] = handle(task)
        if fields:
            data["envelope"] = dict(ok=True, result=fields)
        state = step("backend", id=task["id"], backend=data)["state"]
        check(state["next"] == next_kind, (kind, state))
        return state

    def send(task):
        frame(task, "open", "list")
        frame(task, "list", "create", terminals=[])
        frame(task, "create", "before", pane=dict(handle=handle(task)))
        frame(task, "before", "idle", terminal=dict(source="screen", tail=before))
        frame(task, "idle", "send", **idle)
        accepted = frame(task, "send", "wait", send=dict(accepted=True, prompt=dict(stages=["turn_started"])))
        check(accepted["signal"] == "started", accepted)

    def finish(task, text):
        frame(task, "wait", "after", **idle)
        after = ["› " + task["body"], "• " + text, "─ Worked for 3s", *before]
        frame(task, "after", "completed", terminal=dict(source="screen", tail=after))

    host = step("status")
    check(host["work"] == "ws01" and host["comm"] == "ws02" and host["linked"]
          and host["slot"] == 1 and host["pending"] == 0, host)
    record = message("record", "请登记今天的自检计划")
    early = peek(record, "ack", "主控", "已开始处理")
    step("peek", "error")
    first = message("check", "@codex 执行算力站自检")
    tail = message("later", "重复自检留在队尾")
    check(first["position"] == 1 and tail["position"] == 2
          and first["thread"] == tail["thread"] == "ext-codex"
          and first["session"] != record["session"], (record, first, tail))
    listing = command("list", "/列表")["text"]
    check("* codex" in listing and "队列 2 条" in listing and "队列 1 条" in listing, listing)
    bridge = command("summary", "/桥")["text"]
    check("claude 1" in bridge and "codex 2" in bridge, bridge)
    step("act", "completed", id=record["id"], answer="计划已登记。")
    step("ack", "error", id=early["id"])
    started = peek(first, "ack", "主控", "[codex] 已开始处理")
    verify(started, wrong=True)
    verify(started)
    verify(peek(tail, "queued", "主控", "前面还有 1 条"))
    reply_notice(step, "主控", listing)
    reply_notice(step, "主控", bridge)
    verify(peek(record, "final", "主控", "计划已登记"))
    step("dispatch-peek", "error")
    print("1. 两个助手有三个回合。已完成的答复替代本回合的早期回执，其他助手的开始和排队通知按序保留。")

    def compute(action):
        return step("compute", action, id=first["id"], task="自检")

    compute("error")
    step("act", "error", id=tail["id"], answer="不允许越过队首")
    send(first)
    result = compute("completed")
    check(result["id"] == first["id"] and result["work"] == host["work"]
          and result["slot"] == host["slot"] and result["job"] and result["task"] == "自检"
          and result["requests"].count("run") == 1 and result["result"] == "算力站自检已完成。", result)
    compute("error")
    step("advance", "flushed", seconds=120)
    status = command("check-status", "/状态")
    check(status["pending"] == 2 and "等答复（2 分钟）" in status["text"], status)
    stop = command("stop", "/停")
    check(stop["pending"] == 2 and stop["discarded"] == 1 and stop["retained"] == 1, stop)
    reply_notice(step, "主控", status["text"])
    reply_notice(step, "主控", stop["text"])
    step("act", "error", id=tail["id"], answer="已被清除")
    step("dispatch-peek", "error")
    print("2. 工作区收到后端送达信号后，站端自检成功。/停 清掉队尾，保留已送达的任务和自检结果。")

    restart()
    compute("error")
    step("act", "error", id=first["id"], answer="不允许重复完成")
    step("act", "error", id=tail["id"], answer="被清除的任务不能恢复")
    retained = command("retained", "/状态")
    check(retained["pending"] == 1 and "等答复（2 分钟）" in retained["text"], retained)
    reply_notice(step, "主控", retained["text"])
    finish(first, result["result"])
    private = peek(first, "final", "主控", result["result"])
    verify(private, wrong=True)
    verify(private)
    step("advance", "flushed", seconds=120)
    prior = command("prior", "/状态")
    check(prior["pending"] == 0 and "上次答复：2 分钟前" in prior["text"], prior)
    reply_notice(step, "主控", prior["text"])
    print("3. 第一次重启后拒绝重复执行，完成原回合。群聊证据无法确认私聊答复，主控确认后回合结束。")

    group = message("group", "@助手 请汇总进度", group=True)
    check(group["thread"] == "ext-codex-g1" and group["session"] != first["session"], group)
    initial = peek(group, "ack", "项目组", "张三：已开始处理")
    verify(initial, wrong=True)
    verify(initial)
    send(group)
    step("advance", "flushed", seconds=180)
    group_status = command("group-status", "/状态 项目组")
    check(group_status["pending"] == 1 and "群「项目组」" in group_status["text"]
          and "等答复（3 分钟）" in group_status["text"], group_status)
    reply_notice(step, "主控", group_status["text"], wrong="项目组(3)")
    for _ in range(2):
        frame(group, "wait", "wait", wait=dict(satisfied=False, status="running"))
    progress = peek(group, "waiting", "主控", "[群「项目组」的 codex] 还在处理（已 3 分钟）")
    verify(progress, wrong=True)
    for _ in range(2):
        state = frame(group, "wait", "wait", wait=dict(blockedReason="agent-approval-prompt", status="running"))
        check(state["delay"] == 10, state)
        step("advance", "flushed", seconds=10)
    finish(group, "本轮汇总已完成。")
    final = step("peek", "outbox")
    check(final["to"] == "项目组" and final["request"] == group["id"]
          and "张三" in final["parts"][0] and "本轮汇总已完成" in final["parts"][0], final)
    check(step("dispatch-peek", "notice") == progress, "最终答复越过了待确认的主控通知")
    print("4. 群聊先收到开始回执。三分钟进度与等待确认的提醒只给主控，最终答复仍指向原群。")

    restart()
    check(step("dispatch-peek", "notice") == progress, "重启后进度通知改变")
    check(step("peek", "outbox") == final, "重启后群答复改变")
    verify(progress)
    blocked = peek(group, "blocked", "主控", "在问要不要批准")
    verify(blocked, wrong=True)
    verify(blocked)
    check(step("dispatch-peek", "outbox") == final, "重复的等待观测产生了多余通知")
    verify(final, wrong=True)
    verify(final)
    step("dispatch-peek", "error")
    step("peek", "error")
    check(step("status")["pending"] == 0, "仍有回合未结束")
    print("5. 第二次重启保留进度、提醒与最终答复。核对每条收件人后确认，重复确认被拒绝，两条队列均已清空。")
    return count


def main():
    with tempfile.TemporaryDirectory(prefix="dispatch-") as tmp:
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
    print(f"通过 {count} 次离线交互和两次进程重启，临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
