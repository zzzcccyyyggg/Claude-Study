"""Round-trip two synthetic private attachments through temporary offline guests."""

import base64
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading

sys.dont_write_bytecode = True
from bootstrap import check
from chunks import PEER, station
from demo import build
from host_files import message


FIRST = (PEER, "甲样本.txt", "第一份合成材料\n".encode())
SECOND = ("乙值班", "乙样本.txt", b"Another local attachment.\n")


@contextmanager
def vm_session(binary, folder):
    env = dict(os.environ, TEMP=str(folder), TMP=str(folder), TMPDIR=str(folder))
    with subprocess.Popen([binary, "-offline-zones-vm"], cwd=folder, env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        timer = threading.Timer(90, proc.kill)
        timer.start()

        def step(op, action=None, **fields):
            step.count += 1
            data = json.dumps(dict(op=op, **fields), separators=(",", ":")).encode("ascii")
            proc.stdin.write(data + b"\n")
            proc.stdin.flush()
            line = proc.stdout.readline()
            check(line, (step.count, op, "未收到回复"))
            reply = json.loads(line)
            check(reply.get("action") == (action or op), (step.count, op, reply))
            return reply

        step.count = 0
        try:
            yield step
        finally:
            try:
                proc.stdin.close()
                proc.wait()
            finally:
                timer.cancel()
        check(proc.returncode == 0, "会话异常退出")


def enqueue(step, fixture):
    peer, name, raw = fixture
    packet = dict(name=name, data=base64.b64encode(raw).decode("ascii"))
    saved = message(step, "file-" + name, peer, "buffer", attachment=packet)
    check(saved["inbound"]["name"] == name and saved["inbound"]["attempts"] == 1, saved)
    message(step, "caption-" + name, peer, "buffer", text="@codex 请核对附件")
    task, = step("advance", "flushed", seconds=4)["items"]
    check(task["action"] == "forward" and task["agent"] == "codex" and task["peer"] == peer
          and task["comm"] == "ws02" and task["work"] == "ws01"
          and task["uploaded"] == task["attachments"] == 1 and task["body"].endswith("/" + name), task)
    note = step("dispatch-peek", "notice")
    check(note["to"] == peer and note["kind"] == "ack" and note["request"] == task["id"], note)
    step("ack", id=note["id"])
    return task["id"]


def reject(step, mode, rid, slot):
    denied = step("vm-files", "error", id=rid, mode=mode, slot=slot)
    check(not any(key in denied for key in ("attachment", "data", "sha256", "result")), denied)


def policy(step, tiers):
    changed = step("admin", admin=dict(argv=["compute", "set", "ws01"], payload=dict(tiers=tiers)))
    check(changed["ok"], changed)


def transfer(step, mode, rid, slot, fixture, *, cold=True):
    action = "vm-stored" if mode == "put" else "completed"
    reply = step("vm-files", action, mode=mode, id=rid, slot=slot)
    digest = hashlib.sha256(fixture[2]).hexdigest()
    check(reply["id"] == rid and reply["work"] == "ws01" and reply["slot"] == slot
          and reply["bytes"] == len(fixture[2]) and reply["sha256"] == digest, reply)
    trace = reply["requests"]
    method = "vm.files." + mode
    expected = ["status"] + (["vm.ensure"] if cold else []) + [method]
    check([part for part in trace if part == "status" or part.startswith("vm.")] == expected, trace)
    check(trace.count(mode) == 1 and trace[-1] == "rm" and "run" not in trace, trace)
    check((trace.index("put") < trace.index(method)) if mode == "put" else
          (trace.index(method) < trace.index("get")), trace)
    return trace


def receive(step, rid, fixture):
    peer, name, expected = fixture
    step("advance", "flushed", seconds=3)
    out = step("dispatch-peek", "outbox")
    check(out["to"] == peer and out["request"] == rid and out["downloaded"]
          and out["file"]["status"] == "queued" and out["attachment"]["name"] == name, out)
    data = base64.b64decode(out["attachment"]["data"], validate=True)
    check(data == expected, "原私聊收到的文件内容不一致")
    step("ack", id=out["id"])
    step("ack", "error", id=out["id"])
    step("dispatch-peek", "error")
    return len(data)


def exercise(binary, root):
    binary = Path(binary).resolve()
    counts = []
    with tempfile.TemporaryDirectory(prefix="vm-route-", dir=root) as tmp:
        folder = Path(tmp).resolve()
        # Use a valid single-attachment request even for the disabled case.
        with station(binary, folder) as step:
            rid = enqueue(step, FIRST)
            for mode in ("put", "stop", "get"):
                reject(step, mode, rid, 1)
            check(step("status")["pending"] == 1, "未启用的操作消耗了请求")
            counts.append(step.count)
        check(not list(folder.iterdir()), "普通会话留下临时文件")
        print("1. 普通模式拒绝虚拟机文件操作，原请求保持待处理。")

        with vm_session(binary, folder) as step:
            step("station-mode", mode="multi")
            step("roster", roster=dict(contacts=[dict(name=item[0], agent="codex") for item in (FIRST, SECOND)]))
            first = enqueue(step, FIRST)
            sent = step("assistant", id=first, assistant={})
            check(sent["next"] == "wait" and sent["can_compute"] and sent["steps"].count("send") == 1, sent)
            second = enqueue(step, SECOND)
            check(first != second and step("status")["pending"] == 2, "请求未隔离")

            reject(step, "get", first, 1)
            policy(step, ["task"])
            reject(step, "put", first, 1)
            policy(step, ["task", "native"])
            put = transfer(step, "put", first, 1, FIRST)
            stop = step("vm-files", "vm-stopped", mode="stop", id=first, slot=1)
            check(stop["state"] == "off" and stop["slot"] == 1 and stop["id"] == first
                  and stop["requests"] == ["vm.stop"], stop)
            reject(step, "get", second, 1)
            reject(step, "get", first, 2)
            reject(step, "put", first, 1)
            step("file-unlink")
            reject(step, "get", first, 1)
            step("file-link")
            got = transfer(step, "get", first, 1, FIRST)
            live = step("runtime-status")
            check(live["files"]["disk"] and live["files"]["results"] == 1 and live["files"]["in"] == 2
                  and live["transfer"]["connected"] and live["assistant"]["stats"]["submissions"] == 1, live)
            reject(step, "get", first, 1)
            done = step("assistant", id=first, assistant=dict(use_result=True))
            check(done["id"] == first and done["next"] == "completed" and done["steps"] == ["wait", "after"], done)
            size_a = receive(step, first, FIRST)
            print(f"2. 一号站停机后重新就绪，原助手收回结果，{FIRST[0]}收到 {size_a} 字节。")
            print("   " + " → ".join(put + stop["requests"] + got))

            transfer(step, "put", second, 2, SECOND)
            reject(step, "get", first, 2)
            reject(step, "get", second, 1)
            transfer(step, "get", second, 2, SECOND, cold=False)
            size_b = receive(step, second, SECOND)
            reject(step, "get", second, 2)
            final = step("status")
            check(not final["pending"] and not final["notices"] and not step("assistant-status")["items"], final)
            live = step("runtime-status")
            check([worker["slot"] for worker in live["stations"]] == [1, 2]
                  and all(worker["process"] and worker["connected"] for worker in live["stations"])
                  and not live["files"]["results"] and live["assistant"]["stats"]["submissions"] == 1, live)
            counts.append(step.count)
            print(f"3. 二号站直接处理就绪请求，{SECOND[0]}收到 {size_b} 字节。跨会话、跨站和撤权期间取件均被拒绝。")
        check(not list(folder.iterdir()), "会话退出后临时文件未清理")
    check(not Path(tmp).exists(), "演示目录未清理")
    return sum(counts), len(counts)


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-vm-files-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次离线交互，启动了 {sessions} 个会话进程，临时目录已清理。")
