"""Run offline bridge ticks with synthetic rows and one fixed self-check."""

import json
import os
from contextlib import contextmanager, ExitStack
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
    peer = "主控"
    old = dict(side="L", text="先前的消息")
    private = dict(title=peer, rows=[old])
    question = dict(title=peer, rows=[old, dict(side="L", text="请做一次本地自检")])
    group = dict(title="项目组(3)", group=True,
                 rows=[dict(side="L", sender="张三", text="@助手 这是较早的发言")])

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

    def tick(ms=1000, **observations):
        return step("bridge-tick", tick=dict(elapsed_ms=ms, **observations))

    def deliver(item):
        check(item["to"] == peer and item["parts"], item)
        for index, text in enumerate(item["parts"]):
            before = [dict(side="L", text="请做一次本地自检")]
            after = before + [dict(side="R", text=text)]
            evidence = dict(title=peer, before=before, checks=[dict(after=after)])
            receipt = dict(id=item["id"], index=index, evidence=evidence)
            result = tick(2000, screen=question, receipt=receipt)
            sent = result["delivery"]
            check(sent["id"] == item["id"] and sent["index"] == index and
                  sent["status"] == "sent" and sent["done"] == (index == len(item["parts"]) - 1), result)

    route = step("status")
    check(route["linked"] and route["comm"] != route["work"] and route["mode"] == "auto", route)
    first = tick(screen=private)
    other = tick(screen=group)
    check(first["selection"] == "prime" and first["to"] == peer and not first["items"], first)
    check(other["selection"] == "prime" and other["to"] == "项目组" and not other["items"], other)
    current = tick(unread=[peer])
    check(current["selection"] == "switch-unread" and current["to"] == peer and
          not current["items"] and not current["read"], current)
    normal = tick(screen=private)
    check(not normal["items"] and normal["state"] == "running", normal)
    moving = tick(screen=question, moving=True)
    check(not moving["read"] and not moving["items"], moving)
    stable = tick(screen=question)
    check(stable["read"] and len(stable["items"]) == 1, stable)
    task = stable["items"][0]
    check(task["action"] == "forward" and task["peer"] == peer and task["work"] == route["work"], task)
    print("1. 私聊和群聊已建立基线，画面稳定后仅转交一条新消息。")

    ack = step("dispatch-peek", "notice")
    check(ack["kind"] == "ack" and ack["request"] == task["id"], ack)
    deliver(ack)
    job = step("act", "completed", id=task["id"], task="自检")
    check(job["slot"] == route["slot"] and "run" in job["requests"] and job["job"], job)
    final = step("dispatch-peek", "outbox")
    check(final["request"] == task["id"] and final["to"] == peer, final)
    state = step("bridge-status")
    old_proc = proc
    proc = start()
    check(old_proc.returncode == 0 and old_proc is not proc, "未完成进程重启")
    check(step("bridge-status") == state, "重启后桥状态变化")
    check(step("dispatch-peek", "outbox") == final, "重启后丢失自检回复")
    step("act", "error", id=task["id"], task="自检")
    deliver(final)
    check(not tick(screen=question)["items"], "同一画面重复入队")
    check(step("status")["pending"] == 0, "仍有待处理请求")
    step("dispatch-peek", "error")
    print("2. 三区完成一次固定自检，重启后只核对未确认回复，没有重复执行。")

    hold = tick(screen=question, moved=True)
    check(hold["result"] == "hold" and not hold["items"], hold)
    check(tick(2999, screen=question)["result"] == "hold", "鼠标让出提前结束")
    resumed = tick(1, screen=question)
    check(resumed["result"] == "running", resumed)
    missing = tick(30000, window="no-window")
    check(missing["state"] == "no-window" and not missing["read"], missing)
    check(tick(9000)["state"] == "no-window", "窗口过早重试")
    restored = tick(1000, screen=question)
    check(restored["state"] == "running" and not restored["items"], restored)
    print("3. 人工操作让出 3 秒，窗口失效后等待 10 秒再恢复。")

    held = step("yield", **{"yield": dict(op="hold", owner="cycle", running=False)})
    check(held["state"]["blocked"], held)
    diag = tick()
    check(diag["result"] == "yield" and diag["exit_code"] == 5, diag)
    step("yield", **{"yield": dict(op="release", owner="cycle")})
    step("unlink", "unlinked")
    blocked = tick()
    check(blocked["state"] == "not-ready", blocked)
    step("link", "linked")
    reload = tick(30000)
    check(reload["result"] == "reload" and reload["exit_code"] == 4, reload)
    check(step("status")["pending"] == 0, "让出或断联期间意外提交任务")
    print("4. 诊断期间暂停，断联后按期重查，恢复时请求重新加载。")

    for wait in (1000, 2000):
        failed = tick(2000, fault="loop")
        check(failed["result"] == "error" and failed["wait_ms"] == wait, failed)
    print("5. 连续两轮故障分别触发 1 秒和 2 秒退避。")
    return count


def main():
    with tempfile.TemporaryDirectory(prefix="cycle-") as tmp:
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
