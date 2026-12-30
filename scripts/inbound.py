"""Exercise simulated incoming files, local packaging, retrieval and receipts."""

import base64
import io
import zipfile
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

    restarts = 0

    def restart():
        nonlocal proc, restarts
        previous = proc
        proc = start()
        check(previous is not proc and previous.returncode == 0, "站端未正常重启")
        restarts += 1

    def message(mid, action="reply", **content):
        return step("message", action, message=dict(id=mid, title=peer, side="L", **content))

    def payload(name, data):
        return dict(name=name, data=base64.b64encode(data).decode("ascii"))

    def verify_text(row):
        check(row["to"] == peer and row["parts"], row)
        evidence = []
        for text in row["parts"]:
            before = [dict(side="L", text="模拟前文")]
            after = before + [dict(side="R", text=text)]
            evidence.append(dict(title=peer, before=before, checks=[dict(after=after)]))
        reply = step("verify-delivery", "ack", id=row["id"], delivery=evidence)
        check(reply["id"] == row["id"], reply)
        step("ack", "error", id=row["id"])

    route = step("status")
    check(route["linked"] and route["files"] and route["pending"] == 0, route)
    anchor = dict(side="L", text="合成旧记录")
    baseline = step("bridge-tick", tick=dict(screen=dict(title=peer, rows=[anchor])))
    check(baseline["alignment"] == "first" and not baseline["items"], baseline)
    rejected = dict(side="L", ocr="附件", fetch=dict(kind="file", fault="denied", name="拒绝示例.txt"))
    tick = dict(screen=dict(title=peer, rows=[anchor, rejected]), failed=["项目组"])
    denied, = step("bridge-tick", tick=tick)["items"]
    check(denied["action"] == "reply" and denied["reason"] == "not-fetched"
          and denied["inbound"]["attempts"] == 0 and "拒绝示例" not in denied["text"], denied)
    check(not step("bridge-tick", tick=tick)["items"], "重复处理同一屏的附件")

    reply_notice(step, peer, denied["text"])
    step("file-unlink")
    disabled = message("disabled", fetch=dict(kind="file", ready_ms=5000, **payload("关闭.txt", b"test")))
    check(disabled["reason"] == "not-configured" and disabled["inbound"]["polls"] == 0
          and disabled["inbound"]["elapsed_ms"] == 0, disabled)
    step("file-link")
    reply_notice(step, peer, disabled["text"])
    late = dict(kind="file", ready_ms=20001, **payload("超时文件.txt", b"late"))
    timeout = message("late", fetch=late)
    check(timeout["reason"] == "not-downloaded" and timeout["inbound"]["polls"] == 21
          and timeout["inbound"]["elapsed_ms"] == 20000 and "超时文件.txt" not in timeout["text"], timeout)

    reply_notice(step, peer, timeout["text"])
    name, alternative = "日报.txt", "日报-2.txt"
    expected = {name: "第一份合成记录\n".encode(), alternative: "同名的第二份记录\n".encode()}
    first = dict(kind="file", ready_ms=20000, **payload(name, expected[name]))
    a = message("first", "buffer", fetch=first)["inbound"]
    check(a["name"] == name and a["polls"] == 21 and a["elapsed_ms"] == 20000 and a["attempts"] == 1, a)
    restart()
    check(not step("assistant-status")["items"], "批次提前转发")
    b = message("second", "buffer", attachment=payload(name, expected[alternative]))["inbound"]
    check(b["name"] == alternative and b["attempts"] == 2, b)
    print("1. 第 21 次轮询可取得恰好在第 20 秒可读的文件。晚一毫秒即超时，错误提示不带文件名。")
    print("2. 重启后保留批次。另一个同名文件在第二次上传时改为日报-2.txt。")

    message("caption", "buffer", text="@codex 请把两份合成日报一起打包")
    flushed = step("advance", "flushed", seconds=4)["items"]
    check(len(flushed) == 1, flushed)
    task = flushed[0]
    check(task["action"] == "forward" and task["agent"] == "codex" and task["peer"] == peer
          and task["work"] == route["work"] and task["comm"] == route["comm"]
          and task["uploaded"] == task["attachments"] == 2
          and task["body"] == "请把两份合成日报一起打包 " + " ".join("data/transfer/in/" + n for n in expected), task)
    rid = task["id"]
    journal = message("before", text="/文件")["text"]
    check(all(n in journal for n in expected) and "已交给智能体" in journal, journal)
    sent = step("assistant", id=rid, assistant={})
    check(sent["next"] == "wait" and sent["can_compute"] and sent["choice"]["agent"] == "codex", sent)
    early = step("dispatch-peek", "notice")
    check(early["request"] == rid and early["kind"] == "ack", early)
    verify_text(early)
    reply_notice(step, peer, journal)

    job = step("compute", "completed", id=rid, task="ZIP打包")
    trace = job["requests"]
    check(job["job"] and job["work"] == route["work"] and trace[:3] == ["put", "put", "run"]
          and trace[-1] == "get" and trace.count("run") == 1, job)
    step("compute", "error", id=rid, task="ZIP打包")
    restart()
    state, = step("assistant-status")["items"]
    check(state["id"] == rid and state["has_result"] and not state["can_compute"], state)
    done = step("assistant", id=rid, assistant=dict(use_result=True))
    check(done["next"] == "completed" and done["handle"] == sent["handle"], done)
    step("assistant", "error", id=rid, assistant=dict(use_result=True))
    step("advance", "flushed", seconds=3)
    result = step("dispatch-peek", "outbox")
    check(result["request"] == rid and result["downloaded"] and "attachment" not in result
          and result["file"]["status"] == "offered" and result["file"]["reason"] == "confirmation", result)
    archive_name = result["file"]["name"]
    verify_text(result)
    print("3. 合并说明后 4 秒只产生一个请求。站端执行一次 ZIP 打包，重启后助手继续使用原结果。")

    refused = step("message", "reply", message=dict(id="group", title="项目组(3)", side="L",
                   sender="张三", text="@助手 /取 " + archive_name))
    check("attachment" not in refused and "receipt" not in refused, "群聊取得了私聊文件")
    reply_notice(step, "项目组", refused["text"])
    claim = message("claim", text="/取 " + archive_name)
    check(claim["file"]["status"] == "queued" and claim["attachment"]["name"] == archive_name, claim["file"])
    raw = base64.b64decode(claim["attachment"]["data"], validate=True)
    with zipfile.ZipFile(io.BytesIO(raw)) as z:
        check(sorted(z.namelist()) == sorted(expected), z.namelist())
        for label, data in expected.items():
            check(z.read(label) == data, f"打包内容不一致 {label}")
    receipt = claim["receipt"]
    proof = [dict(title="其他会话", checks=[dict(changed=True, cleared=True)])]
    step("verify-delivery", "unconfirmed", id=receipt, delivery=proof)
    restart()
    proof[0]["title"] = peer
    check(step("verify-delivery", "ack", id=receipt, delivery=proof)["id"] == receipt, "领取回执不一致")
    step("verify-delivery", "error", id=receipt, delivery=proof)
    again = message("again", text="/取 " + archive_name)
    check("attachment" not in again, "已领取的 ZIP 再次出现")
    reply_notice(step, peer, again["text"])
    journal = message("after", text="/文件")["text"]
    reply_notice(step, peer, journal)
    check(archive_name in journal and "已发出" in journal, journal)
    step("dispatch-peek", "error")
    final = step("status")
    check(final["pending"] == 0 and final["notices"] == 0, final)
    print("4. 领取 ZIP 后逐字节核对两份文件。群聊、错误标题和重复回执均未被接受。")
    return count, restarts


def main():
    with tempfile.TemporaryDirectory(prefix="inbound-") as tmp:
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
