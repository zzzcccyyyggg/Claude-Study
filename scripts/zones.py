"""Exercise the communication zone, isolated worker and station over JSON lines."""
from contextlib import contextmanager, ExitStack
import base64
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading
import zipfile

sys.dont_write_bytecode = True
from demo import build


def check(ok, detail):
    if not ok:
        raise RuntimeError(detail)


def exercise(start):
    proc = start()
    calls = []

    def step(op, expected, **fields):
        proc.stdin.write(json.dumps(dict(op=op, **fields)).encode("ascii") + b"\n")
        proc.stdin.flush()
        line = proc.stdout.readline()
        check(line, f"Missing response for {op}")
        reply = json.loads(line)
        check(reply["action"] == expected, (op, expected, reply))
        calls.append((op, expected))
        return reply

    def message(mid, expected, title="主控", **fields):
        event = dict(id=mid, title=title, side="L", **fields)
        return step("message", expected, message=event)

    initial = step("status", "status")
    check(initial["linked"] and initial["work"] != initial["comm"], initial)
    print(f"1. 通信区 {initial['comm']} 已绑定工作区 {initial['work']}。")
    message("unknown", "drop", title="陌生人", text="打包工作目录")
    message("outsider", "drop", title="项目组(3)", sender="访客", text="@助手 请发文件")
    step("mode", "mode", mode="manual", seq=10)
    step("mode", "error", mode="auto", seq=9)
    message("manual", "drop", text="此时只能人工处理")
    step("mode", "mode", mode="auto", seq=11)
    print("2. 未授权私聊、非成员群消息和人工模式下的请求都没有进入工作区。")

    files = {"明细.csv": "品名,数量\n纸箱,5\n".encode(), "说明.txt": b"offline round trip\n"}
    for idx, (name, raw) in enumerate(files.items()):
        message(f"upload-{idx}", "buffer",
                attachment=dict(name=name, data=base64.b64encode(raw).decode()))
    message("caption", "buffer", text="@codex 请将两个文件打包")
    flushed = step("advance", "flushed", seconds=4)["items"]
    check(len(flushed) == 1, flushed)
    task = flushed[0]
    check(task["work"] == initial["work"] and task["attachments"] == 2
          and task["agent"] == "codex" and task["peer"] == "主控", task)
    group = message("group", "forward", title="项目组(3)", sender="张三", text="@助手 进度如何")
    check(group["session"] != task["session"], "Private and group sessions crossed")
    print(f"3. 两个附件合并为一项请求，私聊与群聊分别进入 {task['thread']} 和 {group['thread']}。")

    step("unlink", "unlinked")
    step("act", "error", id=task["id"], task="ZIP打包")
    step("link", "linked")
    step("recover", "recovered")
    step("select", "selected", slot=2)
    job = step("act", "completed", id=task["id"], task="ZIP打包")
    check(job["slot"] == 2 and job["requests"][:3] == ["put", "put", "run"]
          and job["requests"][-1] == "get", job)
    step("act", "error", id=task["id"], task="ZIP打包")
    print("4. 撤权期间任务被拒绝。恢复后第二台站端实际执行了 " + " → ".join(job["requests"]) + "。")
    step("peek", "waiting")
    step("advance", "flushed", seconds=3)
    delivery = step("peek", "outbox")
    check(delivery == step("peek", "outbox"), "Outbox changed before receipt")
    check(delivery["to"] == "主控" and delivery["request"] == task["id"], delivery["to"])
    check("attachment" not in delivery and delivery["file"]["status"] == "offered", delivery)
    name = delivery["file"]["name"]
    step("recover", "recovered")
    check(delivery == step("peek", "outbox"), "Recovery lost the pending receipt")
    snapshot = step("checkpoint", "checkpoint")["snapshot"]
    proc = start()
    check(step("resume", "resumed", snapshot=snapshot)["pending"] == 2, "Lost a request on restart")
    check(delivery == step("peek", "outbox"), "Process restart lost the pending receipt")
    step("act", "error", id=task["id"], task="ZIP打包")
    refused = message("cross", "reply", title="项目组(3)", sender="张三", text="@助手 /取 " + name)
    check("attachment" not in refused, "Group received a private file")
    offers = message("list", "reply", text="/文件")
    check(name in offers["file"]["choices"], offers)
    claim = message("download", "reply", text="/取 " + name)
    check(claim["to"] == "主控" and claim["file"]["status"] == "queued", claim)
    package = base64.b64decode(claim["attachment"]["data"], validate=True)
    with zipfile.ZipFile(io.BytesIO(package)) as z:
        check(sorted(z.namelist()) == sorted(files), z.namelist())
        check(all(z.read(name) == data for name, data in files.items()), "ZIP data mismatch")
    step("ack", "error", id="not-the-current-receipt")
    step("ack", "ack", id=delivery["id"])
    print("5. 队列恢复保留原回执。群内不能领取，原私聊通过 /取 领到 ZIP，两个文件已逐字节比对。")
    step("act", "completed", id=group["id"], answer="收到，已按计划完成。")
    reply = step("peek", "outbox")
    check(reply["to"] == "项目组" and "张三" in reply["parts"][0] and "attachment" not in reply, reply)
    step("ack", "ack", id=reply["id"])
    check(step("status", "status")["pending"] == 0, "Incomplete session")
    print("6. 新进程恢复了未确认的回执，已完成任务不能重跑。群回复独立确认。")
    step("station-mode", "station-mode", mode="multi")
    stopped = step("zone-stop", "zone-stopped", zone="work")
    check(not stopped["linked"], stopped)
    step("zone-start", "zone-started", zone="work")
    if not step("zone-status", "zone-status", zone="work")["linked"]:
        step("link", "linked")
    removed = message("old-owner", "forward", text="请看这一条")
    changed = step("roster", "roster", roster={"contacts": [{"name": "新联系人", "agent": "claude"}]})
    check(changed["discarded"] == 1, changed)
    message("old-command", "drop", text="/停")
    step("act", "error", id=removed["id"], answer="禁止交付")
    check(step("status", "status")["pending"] == 0, "Withdrawn request still active")
    print(f"7. 工作区启停和名单变更通过。已撤销的请求无法交付。共验证 {len(calls)} 次交互。")


def main():
    with tempfile.TemporaryDirectory(prefix="zones-") as tmp:
        binary = Path(tmp).resolve() / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        @contextmanager
        def session():
            with subprocess.Popen([binary, "-offline-zones-log"], cwd=tmp,
                              stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
                timer = threading.Timer(45, proc.kill)
                timer.start()
                try:
                    yield proc
                finally:
                    proc.stdin.close()
                    proc.wait()
                    timer.cancel()
                check(proc.returncode == 0, f"Process exited with {proc.returncode}")

        with ExitStack() as stack:
            def start():
                stack.close()
                return stack.enter_context(session())
            exercise(start)


if __name__ == "__main__":
    main()
