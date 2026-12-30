"""Check startup, receipt timing and split replies using only simulated observations."""

import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from bootstrap import check
from chunks import PEER, station
from demo import build


def exercise(step):
    def begin(key, text):
        return step("message", "forward", message=dict(
            id=key, title=PEER, side="L", text="@codex " + text))["id"]

    def observe(request, expected="assistant", **fields):
        return step("assistant", expected, id=request, assistant=fields)

    def advance(seconds):
        step("advance", "flushed", seconds=seconds)

    def collect(request):
        reply = step("peek", "outbox")
        check(reply["request"] == request and reply["to"] == PEER, reply)
        step("ack", id=reply["id"])
        return reply["parts"]

    first = begin("startup", "汇总测试数字")
    observe(first, "error", wait="timeout")
    initial = observe(first, startup="loading")
    check(initial["steps"] == ["open", "list", "create", "before"]
          and initial["delay"] == 2 and not initial["can_compute"], initial)
    advance(1)
    observe(first, "error")
    status, = step("assistant-status")["items"]
    check(status["next"] == "before" and status["delay"] == 1, status)
    advance(89)
    retry = observe(first, startup="loading")
    check(retry["next"] == "open" and retry["delay"] == 10
          and retry["reason"] == "starting", retry)
    advance(10)
    old = observe(first, startup="prompt")
    check(old["steps"] == ["open", "list", "before"]
          and old["handle"] == initial["handle"], old)
    for _ in range(3):
        advance(2)
        waiting = observe(first, startup="prompt")
        check(waiting["steps"] == ["before"] and waiting["delay"] == 2, waiting)
    advance(2)
    held = observe(first, startup="prompt")
    check(held["reason"] == "blocked" and held["delay"] == 30, held)
    advance(30)
    ready = observe(first)
    check(ready["steps"] == ["open", "list", "before", "idle", "send"]
          and ready["next"] == "wait" and ready["signals"] == ["started"], ready)
    print("1. 启动超时和提示阻塞都会退避。直到收到独立的就绪观察，才出现一次提交回执。")

    observe(first, "error", startup="loading")
    for outcome, steps in [("timeout", ["wait"]), ("probe", ["wait", "probe"])]:
        result = observe(first, wait=outcome)
        check(result["steps"] == steps and result["next"] == "wait" and "delay" not in result, result)
    lost = observe(first, wait="unreachable")
    check(lost["delay"] == 10 and lost["reason"] == "unreachable", lost)
    advance(10)
    result = observe(first, wait="empty")
    check(result["steps"] == ["wait", "after"] and result["delay"] == 3, result)
    advance(3)
    answer = "甲" * 1200 + "。\n" + "乙" * 600
    done = observe(first, answer=answer)
    check(done["next"] == "completed" and done["steps"] == ["wait", "after"], done)
    parts = collect(first)
    check(parts == ["[codex 1/2] " + "甲" * 1200 + "。", "[codex 2/2] " + "乙" * 600],
          "分段和原文不符")
    print("2. 普通等待超时、探测恢复、连接中断和短暂空屏都没有重复提交。两段文字均已核对。")

    second = begin("empty", "等待下一次读数")
    resumed = observe(second)
    check(resumed["handle"] == initial["handle"] and "create" not in resumed["steps"], resumed)
    advance(30)
    blank = observe(second, wait="empty")
    check(blank["next"] == "completed" and "没有可读的答复" in collect(second)[0], blank)
    third = begin("exit", "检查退出回执")
    observe(third)
    failed = observe(third, wait="exited")
    check(failed["next"] == "failed" and failed["reason"] == "no-terminal", failed)
    check(collect(third) == ["[codex] 取不到答复：找不到智能体的终端（没在运行，或者终端标题变了）"], failed)
    check(step("status")["pending"] == 0, "仍有待处理的请求")
    print("3. 同会话复用原句柄，空答复和退出分别结束，均无悬挂请求。")


def main():
    with tempfile.TemporaryDirectory(prefix="offline-startup-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        with station(binary, root) as step:
            exercise(step)
    print(f"通过 {step.count} 次离线交互，临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
