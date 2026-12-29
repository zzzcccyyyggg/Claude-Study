"""Exercise offline host maintenance across two real station process restarts."""

from contextlib import contextmanager, ExitStack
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

    def admin(*argv, payload=None, code=0):
        cmd = {"argv": argv}
        if payload is not None:
            cmd["payload"] = payload
        result = step("admin", admin=cmd)
        check(result["ok"] == (code == 0) and result.get("code", 0) == code, (count, argv, result))
        return result if code else result["data"]

    def panel(path, body=None, *, status=200, completed=None):
        api = dict(path="/api/" + path, method="GET" if body is None else "POST")
        if body is not None:
            api["body"] = body
        result = step("panel-api", api=api)
        if completed is None:
            completed = 1 if status == 200 else 0
        check(result["status"] == status and result["ok"] == (status == 200)
              and result["completed"] == completed, (count, path, result))
        if status != 200:
            check(result["code"] == {409: "PRECONDITION", 400: "BAD_REQUEST"}[status], result)
        return result.get("data")

    def message(mid, text, action="forward"):
        return step("message", action, message=dict(id=mid, title="主控", side="L", text=text))

    def restart(pending):
        nonlocal proc
        state = step("status")
        check(state["pending"] == pending, state)
        runtime = panel("orca-runtime")
        inventory = panel("workspaces", completed=0)
        old = proc
        proc = start()
        check(old is not proc and old.returncode == 0, "上一个站端进程未正常退出")
        check(step("status") == state, "重启后工作区选择或待办发生变化")
        check(panel("orca-runtime") == runtime, "重启后维护记录不一致")
        check(panel("workspaces", completed=0) == inventory, "重启后分区清单不一致")

    def access():
        link = panel(work + "/link", completed=2)
        pairing = panel(work + "/pairing", {}, completed=2)
        check(link == dict(browser=True, pairing=True, port=entry, source="recent"), link)
        check(pairing == dict(browser=False, pairing=True, port=entry, source="fresh"), pairing)

    def supply(version, **extra):
        fixture = ("offline-maintenance-" + version).encode("ascii")
        source = dict(latest=version, sha256=hashlib.sha256(fixture).hexdigest(), **extra)
        admin("orca-runtime", "status", payload=source)
        status = panel("orca-runtime")
        check(status["latest"] == version and status["ready"] and status["newer"]
              and status["running"] == ids, status)
        started = panel("orca-runtime/update", {})
        check(started == dict(started=True, to=version, restart=ids), started)
        job = panel("orca-runtime")["job"]
        check(job["state"] == "running" and job["to"] == version and job["restart"] == ids, job)

    def confirm(item, title, action):
        evidence = []
        for part in item["parts"]:
            before = [dict(side="L", text="合成会话")]
            after = before + [dict(side="R", text=part)]
            evidence.append(dict(title=title, before=before, checks=[dict(after=after)]))
        return step("verify-delivery", action, id=item["id"], delivery=evidence)

    initial = step("status")
    ids = ["ws01", "ws02"]
    check([initial["work"], initial["comm"]] == ids and initial["linked"]
          and initial["files"] and initial["pending"] == 0, initial)
    work, comm = ["workspaces/" + key for key in ids]
    entry = panel(work)["port"]
    access()
    identity = dict(timezone="Asia/Shanghai", locale="zh_CN.UTF-8", screen="1440x900")
    panel(work + "/identity", identity, status=409)
    panel(work + "/stop", {})
    panel(work + "/link", status=409)
    panel(work + "/pairing", {}, status=409)
    changed = panel(work + "/identity", identity)
    check(changed["identity"] == dict(identity, configured=True), changed)
    ports = dict(ports=[8123, 18765], names={"8123": "示例 API"})
    saved = panel(work + "/open-ports", ports)
    check(saved["openPorts"] == [dict(port=p, state="stopped") for p in ports["ports"]], saved)
    panel(comm + "/open-ports", {"ports": [8123]}, status=409)
    panel(work + "/open-ports", {"ports": [8123, 8123]}, status=400)
    panel(work + "/start", {})
    ready = panel(work)
    check(ready["openPortNames"] == ports["names"] and ready["identity"] == changed["identity"]
          and ready["openPorts"] == [dict(port=p, state="listening") for p in ports["ports"]], ready)
    listing = admin("open-ports-list")
    check(listing["workspaces"] == [dict(id="ws01", port=entry, openPorts=ready["openPorts"])], listing)
    print("1. 停机调整地区与显示设置，登记两个模拟端口。拒绝冲突与重复编号，启动后核对清单。")

    first = message("receipt", "请登记维护前回执")
    complete = step("act", "completed", id=first["id"], answer="已登记，等待维护结束。")
    check(complete["id"] == first["id"], complete)
    receipt = step("peek", "outbox")
    check(receipt["request"] == first["id"] and receipt["to"] == "主控", receipt)
    task = message("work", "恢复后执行自检")
    check(task["id"] != first["id"] and step("status")["pending"] == 2, task)
    print("2. 保留一份待确认回执及一个尚未执行的自检请求。")

    supply("1.4.297", installed="1.4.249-1")
    panel("orca-runtime/update", {}, status=409)
    failure = admin("orca-runtime", "run", payload=dict(units={"ws01": dict(resumeFailed=True)}), code=6)
    check(failure.get("changed") and "ws01" in failure["message"], failure)
    runtime = panel("orca-runtime")
    check(runtime["installed"] == "1.4.297" and not runtime["newer"]
          and runtime["job"]["state"] == "failed" and runtime["running"] == ["ws02"], runtime)
    check(not admin("wxbridge-status", "ws02")["ready"], "恢复失败后仍接受工作")
    panel(work + "/link", status=409)
    panel(work + "/pairing", {}, status=409)
    check(message("blocked", "维护中不应受理", "drop")["reason"] == "unavailable", "中断期间接收了新请求")
    step("peek", "error")
    step("act", "error", id=task["id"], task="自检")
    print("3. 模拟更新已安装，但 ws01 未恢复。新消息、任务执行和回执交付均被拦截。")

    restart(2)
    step("peek", "error")
    step("act", "error", id=task["id"], task="自检")
    panel(work + "/stop", {})
    panel(work + "/start", {})
    restored = panel("orca-runtime")
    check(restored["running"] == ids and not restored["stale"] and restored["job"]["state"] == "failed", restored)
    check(admin("wxbridge-status", "ws02")["ready"], "工作区启动后通信未恢复")
    access()
    check(step("peek", "outbox") == receipt, "维护后回执内容或编号发生变化")
    wrong = confirm(receipt, "其他会话", "unconfirmed")
    check(wrong["state"]["reason"] == "wrong-chat", wrong)
    print("4. 第一次进程重启保留故障。停止再启动 ws01 后可重新访问，错误接收方仍无法确认。")

    restart(2)
    check(step("peek", "outbox") == receipt, "重启后丢失未确认回执")
    check(confirm(receipt, "主控", "ack")["id"] == receipt["id"], "回执编号不一致")
    step("ack", "error", id=receipt["id"])
    result = step("act", "completed", id=task["id"], task="自检")
    check(result.get("region") == {k: identity[k] for k in ("timezone", "locale")},
          "网关发给站端的区域配置与原工作区不一致")
    check(result["slot"] == initial["slot"] and result["job"] and "run" in result["requests"], result)
    step("act", "error", id=task["id"], task="自检")
    step("advance", "flushed", seconds=3)
    out = step("peek", "outbox")
    check(out["request"] == task["id"] and out["id"] != receipt["id"] and out["to"] == "主控", out)
    confirm(out, "主控", "ack")
    check(step("status")["pending"] == 0, "仍有待处理记录")
    step("peek", "error")
    print("5. 第二次重启后按原编号确认回执，自检执行一次并送达，重复执行和重复确认被拒绝。")

    # Advance the simulated release cache without delaying the test.
    step("advance", "flushed", seconds=1801)
    supply("1.4.300")
    run = admin("orca-runtime", "run")
    check(run["ok"] and run["installed"] == "1.4.300" and run["restarted"] == ids, run)
    final = panel("orca-runtime")
    check(final["job"]["state"] == "done" and not final["newer"] and final["running"] == ids, final)
    check(admin("wxbridge-status", "ws02")["ready"], "成功更新后通信未恢复")
    check(panel(work)["openPorts"] == ready["openPorts"], "维护改变了端口清单")
    print("6. 推进模拟时钟后提交下一次更新。两个分区均恢复，维护状态为 done。")
    return count


def main():
    with tempfile.TemporaryDirectory(prefix="maintenance-") as tmp:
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
