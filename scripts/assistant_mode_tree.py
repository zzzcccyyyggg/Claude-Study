"""Round-trip native control requests and a pending private ZIP across two cold restarts."""

from contextlib import contextmanager
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading

sys.dont_write_bytecode = True
from assistant_components import admin
from assistant_filelink import collect, state
from assistant_folder import SECOND
from assistant_mode import COMM, HOME, REQUEST, blocked, desktop, mode
from assistant_pc import pc, submit_message
from assistant_tables import setup
from bootstrap import check, reply_notice
from chunks import PEER
from demo import build
from host_files import NORMAL, message, panel
from native_targets import FILES


@contextmanager
def session(binary, folder, root):
    check(not root.exists() and root.parent == folder, "运行目录应当是独立的新目录")
    env = dict(os.environ, TEMP=str(folder), TMP=str(folder), TMPDIR=str(folder))
    with subprocess.Popen([binary, NORMAL, folder / "state", "-bridge-runtime", root], cwd=folder, env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        timer = threading.Timer(120, proc.kill)
        timer.start()

        def step(op, action=None, **fields):
            step.count += 1
            proc.stdin.write(json.dumps(dict(op=op, **fields)).encode("ascii") + b"\n")
            proc.stdin.flush()
            raw = proc.stdout.readline()
            check(raw, f"第 {step.count} 步没有收到 {op} 的回复")
            reply = json.loads(raw)
            check(reply.get("action") == (action or op) and "heartbeat_error" not in reply,
                  (step.count, op, reply.get("action"), reply.get("error")))
            step.runs += reply.get("requests", []).count("run")
            return reply

        step.count = step.runs = 0
        try:
            yield step
        finally:
            try:
                proc.stdin.close()
                proc.wait()
            finally:
                timer.cancel()
        check(proc.returncode == 0, f"站端退出码 {proc.returncode}")


def control(root, request, applied, paused):
    check((root / REQUEST).read_bytes() == (json.dumps(dict(mode="manual", seq=request)) + "\n").encode(),
          "控制目录的模式或序号不符")
    flag, ack = root / HOME / "pause", root / HOME / "modeseq.json"
    expected = {root / REQUEST, root / HOME / "status.json"}
    if paused:
        expected.add(flag)
        check(flag.read_bytes() == b"", "暂停标记不符")
    if applied is not None:
        expected.add(ack)
        check(ack.read_bytes() == json.dumps(dict(seq=applied), indent=1).encode(), "已读序号或格式不符")
    check({p for p in root.rglob("*") if p.is_file()} == expected, "运行目录有文件残留或缺失")


def heartbeat(step, root, state_name):
    doc = json.loads((root / HOME / "status.json").read_bytes())
    check(doc == step("bridge-describe")["status"] and doc["state"] == state_name
          and doc["manual"] is (state_name == "paused"), "磁盘心跳与最近一次轮询不符")
    return doc


def manual(step):
    check(admin(step, "wxbridge-mode", COMM, "manual") == dict(id=COMM, mode="manual"), "管理请求失败")
    return step("mode-status")


def poll(step, expected, current, requested, applied):
    result = step("mode-poll")
    check(result["result"] == expected, result)
    mode(result, current, "manual" if requested else "", requested, applied)


def conflict(step, root, leaf, first, current, error):
    # A real filesystem collision, with no fault argument in the request.
    path = root / HOME / leaf
    check(path.resolve().is_relative_to(root.resolve()) and not path.exists(), "目录冲突必须只在新测试目录中制造")
    path.mkdir()
    try:
        poll(step, error, current, first, None)
    finally:
        path.rmdir()
    control(root, first, None, current == "manual")


def interrupt(step, root):
    setup(step)
    original = heartbeat(step, root, "running")
    key, paths = submit_message(step, "codex", FILES, "请打包附件，等我确认后再交付")
    cmd = [*SECOND, "run", "ZIP打包", *paths]
    job = pc(step, key, cmd, "completed")
    trace = job["requests"]
    check(job["slot"] == 2 and job["task"] == "ZIP打包" and job["exit_code"] == 0
          and trace[:3] == ["put", "put", "run"] and trace[-1] == "get" and set(trace[3:-1]) <= {"wait"},
          "二号站任务或文件传输顺序不符")
    row = manual(step)
    first = row["sequence"]
    mode(row, "auto", "manual", first, None)
    control(root, first, None, False)

    request = root / REQUEST
    raw = request.read_bytes()
    try:
        for broken in (b'{"mode":', b'{"mode":"manual","seq":true}'):
            request.write_bytes(broken)
            poll(step, "absent", "auto", 0, None)
            check(request.read_bytes() == broken, "轮询覆盖了损坏的管理请求")
    finally:
        request.write_bytes(raw)
    conflict(step, root, "pause", first, "auto", "pause-error")
    conflict(step, root, "modeseq.json", first, "manual", "sequence-error")
    check(heartbeat(step, root, "running") == original, "模式写入中断时刷新了旧心跳")
    return (key, job, cmd), first, original


def recover(step, root, first, original, name):
    mode(step("mode-status"), "manual", "manual", first, None)
    control(root, first, None, True)
    check(heartbeat(step, root, "running") == original, "冷启动丢失旧心跳")
    check(step("bridge-tick", tick={})["state"] == "paused", "未确认的请求没有重试")
    mode(step("mode-status"), "manual", "manual", first, first)
    control(root, first, first, True)
    heartbeat(step, root, "paused")
    blocked(step, "paused-before-delivery", name)

    desktop(step, "", False)
    control(root, first, first, True)
    desktop(step, "是", True)
    control(root, first, first, False)
    # The operator writes again in the very same millisecond. The new file
    # must not override a desktop action until its sequence advances.
    mode(manual(step), "auto", "manual", first, first)
    poll(step, "stale", "auto", first, first)
    control(root, first, first, False)
    step("advance", "flushed", seconds=1)
    response = panel(step, "/" + COMM + "/wxbridge-mode", dict(mode="manual"))
    check(response == dict(id=COMM, mode="manual"), response)
    second = first + 1000
    mode(step("mode-status"), "auto", "manual", second, first)
    control(root, second, first, False)
    check(step("bridge-tick", tick=dict(elapsed_ms=10000))["state"] == "paused", "未应用第二次管理请求")
    mode(step("mode-status"), "manual", "manual", second, second)
    control(root, second, second, True)
    return second, heartbeat(step, root, "paused")


def deliver(step, root, second, previous, name, request):
    mode(step("mode-status"), "manual", "manual", second, second)
    control(root, second, second, True)
    check(heartbeat(step, root, "paused") == previous, "第二次启动时心跳发生变化")
    blocked(step, "paused-after-restart", name)
    reply = message(step, "resume", PEER, "reply", text="/继续")
    check(reply["to"] == PEER and reply["command"] == "resume" and "已恢复" in reply["text"], reply)
    reply_notice(step, PEER, reply["text"])
    poll(step, "stale", "auto", second, second)
    control(root, second, second, False)
    state(step, True, True)
    saved, = step("assistant-status", mode="collect")["items"]
    check(saved["has_result"] and not saved["can_compute"] and all(saved[k] == v for k, v in request[0].items()),
          "待交付成果被重算或转给了其他会话")
    collect(step, request)
    step("bridge-tick", tick=dict(elapsed_ms=10000))
    final = heartbeat(step, root, "running")
    check(not any(final["queued"].values()) and not final["sendq"], "交付后仍有任务或待发消息")
    control(root, second, second, False)


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="mode-tree-", dir=work) as tmp:
        folder = Path(tmp)
        first, second, third = (folder / f"tree-{i}" for i in range(1, 4))
        with session(binary, folder, first) as step:
            request, seq, original = interrupt(step, first)
            count, runs = step.count, step.runs
        name = "packed-" + request[1]["job"] + ".zip"
        print("1. 二号站完成打包。损坏的控制文件未生效。实际制造两处写入冲突，暂停成功但序号仍待确认。")
        with session(binary, folder, second) as step:
            next_seq, paused = recover(step, second, seq, original, name)
            count += step.count
            runs += step.runs
        print("2. 重启后补记序号。桌面恢复不受旧请求影响。管理员再次暂停后，下一轮读取新序号并生效。")
        with session(binary, folder, third) as step:
            deliver(step, third, next_seq, paused, name, request)
            count += step.count
            runs += step.runs
        check(runs == 1, "二号站重复打包")
        control(first, seq, None, True)
        control(second, next_seq, next_seq, True)
        print("3. 新进程保留人工模式，主控私聊恢复后领取并确认一次。核对 ZIP 内容，拒绝错领和重复领取。")
    return count, 3


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-mode-tree-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
