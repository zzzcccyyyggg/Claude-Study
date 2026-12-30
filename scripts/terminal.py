"""Compare terminal status, interruption and replies across local restarts."""

import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

sys.dont_write_bytecode = True
from bootstrap import check
from demo import build


def exercise(binary, folder):
    env = dict(os.environ, TEMP=str(folder), TMP=str(folder), TMPDIR=str(folder))
    count = 0

    def run(*events):
        nonlocal count
        result = subprocess.run(
            [binary, "-offline-zones-store", folder / "state"], cwd=folder, env=env,
            input=b"".join(json.dumps(event).encode("ascii") + b"\n" for event in events),
            stdout=subprocess.PIPE, check=True, timeout=45)
        rows = [json.loads(line) for line in result.stdout.splitlines()]
        check(len(rows) == len(events) and all(r["action"] != "error" for r in rows), rows)
        count += len(rows)
        return rows

    def private(mid, text, mode=""):
        return dict(op="message", mode=mode, message=dict(title="主控", side="L", id=mid, text=text))

    peek = dict(op="dispatch-peek")
    initial, missing, head, tail, dispatch, busy, first = run(
        private("list", "/列表"), private("none", "/停"), private("job", "合成问题"),
        private("later", "稍后处理"), dict(op="assistant", assistant={}), private("busy", "/列表"), peek)
    check(first["kind"] == "reply" and first["to"] == "主控" and first["parts"] == [initial["text"]], first)
    check("* claude：未运行，队列 0 条" in initial["text"] and "中断没发出去" in missing["text"], initial)
    check(head["session"] == "session-000000000001" and tail["position"] == 2, head)
    active, = dispatch["items"]
    check(active["id"] == head["id"] and active["next"] == "wait", dispatch)
    check("* claude：忙，队列 2 条" in busy["text"], busy)
    print("1. 查询列表和尝试中断都没有分配会话。助手接收首条后显示忙，第二条在排队。")

    unknown, failed, stopped, status, saved = run(
        private("unknown", "/列表", "probe-failed"), private("fail", "/停", "interrupt-failed"),
        private("stop", "/停"), dict(op="assistant-status"), peek)
    check(saved == first, "中断或重启改变了已排队的列表")
    check("不知道（后端不可用）" in unknown["text"], unknown)
    check("中断没发出去" in failed["text"] and failed["discarded"] == failed["retained"] == 1, failed)
    check(stopped["text"] == "[claude] 已发中断，清掉了排队的 0 条" and stopped["retained"] == 1, stopped)
    current, = status["items"]
    check(current["id"] == head["id"] and current["next"] == "wait", status)
    print("2. 第一次重启后，模拟探测失败和中断失败。排队项已清除，重试中断后仍保留已送达的请求。")

    ack, next_item, done, idle, changed, gone, stale = run(
        dict(op="ack", id=first["id"]), peek,
        dict(op="assistant", id=head["id"], assistant=dict(answer="合成结果")),
        private("idle", "/列表"), private("model", "/模型 demo high", "close-failed"),
        private("gone", "/列表"), private("stale", "/停"))
    check(ack["id"] == first["id"] and next_item["kind"] == "reply" and next_item["to"] == "主控"
          and next_item["parts"] == [missing["text"]], "重启改变了 /停 提示或顺序")
    check(done["next"] == "completed" and done["handle"] == active["handle"], done)
    check("* claude：空闲，队列 0 条" in idle["text"], idle)
    check("没关掉" in changed["text"] and "* claude：未运行" in gone["text"], (changed, gone))
    check("中断没发出去" in stale["text"], stale)
    print("3. 第二次重启后原终端仍能返回答复。换模型时模拟关闭失败，旧句柄不再接受中断。")
    return count


def main():
    with tempfile.TemporaryDirectory(prefix="terminal-") as tmp:
        folder = Path(tmp).resolve()
        binary = folder / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count = exercise(binary, folder)
    print(f"通过 {count} 次离线交互和两次进程重启，临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
