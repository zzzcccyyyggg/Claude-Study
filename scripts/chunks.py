"""Verify a synthetic attachment through the offline bridge, workspace and station."""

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
from demo import build

MIB = 1 << 20
BLOCK = 8 * MIB
NAME = "分块样本.txt"
PEER = "主控"


def sample(size):
    """Give consecutive MiB distinct contents so block order matters."""
    parts = []
    for start in range(0, size, MIB):
        count = min(size - start, MIB)
        line = f"Offline sample {start // MIB:02d}. Check the full byte sequence.\n".encode("ascii")
        parts.append((line * (count // len(line) + 1))[:count])
    return b"".join(parts)


@contextmanager
def station(binary, folder, store=None):
    mode = ["-offline-zones"] if store is None else ["-offline-zones-store", store]
    env = dict(os.environ, TEMP=str(folder), TMP=str(folder), TMPDIR=str(folder))
    with subprocess.Popen([binary, *mode], cwd=folder, env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        timer = threading.Timer(90, proc.kill)
        timer.start()

        def step(op, action=None, **fields):
            step.count += 1
            event = json.dumps(dict(op=op, **fields), separators=(",", ":"))
            proc.stdin.write(event.encode("ascii") + b"\n")
            proc.stdin.flush()
            raw = proc.stdout.readline()
            check(raw, f"第 {step.count} 步没有收到 {op} 的回复")
            reply = json.loads(raw)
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
        check(proc.returncode == 0, f"站端退出码 {proc.returncode}")


def upload(step, content, key="attachment", action="buffer"):
    attachment = dict(name=NAME, data=base64.b64encode(content).decode("ascii"))
    return step("message", action, message=dict(id=key, title=PEER, side="L", attachment=attachment))


def enqueue(step, content):
    route = step("status")
    check(route["linked"] and route["files"] and not route["pending"], route)
    receipt = upload(step, content)["inbound"]
    check(receipt["name"] == NAME and receipt["kind"] == "file" and receipt["attempts"] == 1, receipt)
    step("message", "buffer", message=dict(id="caption", title=PEER, side="L", text="@codex 校验这份附件"))
    task, = step("advance", "flushed", seconds=4)["items"]
    check(task["action"] == "forward" and task["agent"] == "codex" and task["peer"] == PEER
          and task["uploaded"] == task["attachments"] == 1 and task["work"] == route["work"]
          and task["comm"] == route["comm"] and task["body"].endswith("data/transfer/in/" + NAME), task)
    return task["id"]


def compute(step, request, content):
    digest = hashlib.sha256(content).hexdigest()
    sent = step("assistant", id=request, assistant={})
    check(sent["next"] == "wait" and sent["can_compute"] and sent["choice"]["agent"] == "codex", sent)
    note = step("dispatch-peek", "notice")
    check(note["request"] == request and note["kind"] == "ack" and note["to"] == PEER, note)
    step("ack", id=note["id"])
    job = step("compute", "completed", id=request, task="文件校验", params=[digest])
    trace = job["requests"]
    chunks = (len(content) + BLOCK - 1) // BLOCK
    prefix = ["put"] + ["xfer.pc"] * min(chunks, 4) + ["chunk"] * chunks + ["commit", "run"]
    check(trace[:len(prefix)] == prefix and all(t == "wait" for t in trace[len(prefix):]), trace)
    check(job["job"] and job["task"] == "文件校验" and
          job["result"] == f"{NAME} 共 {len(content)} 字节，SHA-256 为 {digest}", job)
    step("compute", "error", id=request, task="文件校验", params=[digest])
    return job


def finish(step, request, job):
    result = step("assistant", id=request, assistant=dict(use_result=True))
    check(result["next"] == "completed" and not result["can_compute"], result)
    answer = step("dispatch-peek", "outbox")
    check(answer["request"] == request and answer["to"] == PEER and
          job["result"] in "".join(answer["parts"]) and "attachment" not in answer, answer)
    step("ack", id=answer["id"])
    step("dispatch-peek", "error")
    final = step("status")
    check(not final["pending"] and not final["notices"], final)


def main():
    content = sample(BLOCK + 137)
    with tempfile.TemporaryDirectory(prefix="offline-chunks-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        with station(binary, root) as step:
            request = enqueue(step, content)
            job = compute(step, request, content)
            finish(step, request, job)
    print(job["result"])
    print(f"已核对 {job['requests'].count('chunk')} 个数据块和 {step.count} 次离线交互，临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
