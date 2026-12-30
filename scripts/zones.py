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
import struct
import zlib

sys.dont_write_bytecode = True
from bootstrap import reply_notice
from bootstrap import reply_notice
from demo import build


def check(ok, detail):
    if not ok:
        raise RuntimeError(detail)


def panel(fields):
    """Synthetic grayscale pixel grid and independent OCR coordinates."""
    def chunk(name, data):
        return struct.pack(">I", len(data)) + name + data + struct.pack(">I", zlib.crc32(name + data))
    width, height = 460, 200
    pixels = bytearray([232]) * (width * height)
    lines = []
    for i, text in enumerate(fields):
        top = 12 + i * 65
        for y in range(top, top + 40):
            pos = width * y + 38
            pixels[pos:pos + 190] = b"\xff" * 190
        lines.append(dict(x0=50, y0=top + 10, x1=200, y1=top + 28, text=text, score=.99))
    raw = b"".join(b"\x00" + pixels[i:i+width] for i in range(0, len(pixels), width))
    data = (b"\x89PNG\r\n\x1a\n" + chunk(b"IHDR", struct.pack(">IIBBBBB", width, height, 8, 0, 0, 0, 0))
            + chunk(b"IDAT", zlib.compress(raw)) + chunk(b"IEND", b""))
    return dict(png=base64.b64encode(data).decode(), title="主控", lines=lines)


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

    def post(path, body, status=200, count=1):
        req = {"method": "POST", "path": "/api/workspaces/" + path, "body": body}
        r = step("panel-api", "panel-api", api=req)
        check(r["status"] == status and r["completed"] == count and r["ok"] == (status == 200), r)
        return r.get("data")

    post("ws02/filelink", {"on": False})
    message("withdrawn-file", "drop", attachment={"name": "test.txt", "data": "YQ=="})
    listing = message("text-ok", "reply", text="/列表")
    reply_notice(step, "主控", listing["text"])
    post("ws02/filelink", {"on": True}, count=2)
    first = panel(["刚才的消息"])
    check(step("observe", "observed", id="first", panel=first)["alignment"] == "first", "Missing baseline")
    files = {"明细.csv": "品名,数量\n纸箱,5\n".encode(), "说明.txt": b"offline round trip\n"}
    for idx, (name, raw) in enumerate(files.items()):
        message(f"upload-{idx}", "buffer",
                attachment=dict(name=name, data=base64.b64encode(raw).decode()))
    caption = "@codex 请将两个文件打包"
    second = panel(["刚才的消息", caption])
    second["evidence"] = [dict(index=1, copied=caption)]
    delta = step("observe", "observed", id="new", panel=second)
    check(delta["alignment"] == "overlap" and len(delta["items"]) == 1
          and delta["items"][0]["action"] == "buffer", delta)
    check(not step("observe", "observed", id="same", panel=second)["items"], "Duplicate message")
    flushed = step("advance", "flushed", seconds=4)["items"]
    check(len(flushed) == 1, flushed)
    task = flushed[0]
    check(task["work"] == initial["work"] and task["attachments"] == task["uploaded"] == 2
          and task["agent"] == "codex" and task["peer"] == "主控", task)
    group = message("group", "forward", title="项目组(3)", sender="张三", text="@助手 进度如何")
    check(group["session"] != task["session"], "Private and group sessions crossed")
    print(f"3. 画面中的新增说明与两个附件合并，私聊与群聊分别进入 {task['thread']} 和 {group['thread']}。")

    step("unlink", "unlinked")
    step("act", "error", id=task["id"], task="ZIP打包")
    step("link", "linked")
    step("recover", "recovered")
    step("select", "selected", slot=2)
    handle = "term_demo"
    before = ["› Ask Codex to do anything", "90% context left"]
    idle = {"wait": {"satisfied": True, "status": "running"}}

    def frame(kind, next_kind, result=None, error=None, **fields):
        data = dict(kind=kind, **fields)
        if kind not in ("open", "list", "create"):
            data["handle"] = handle
        if result is not None:
            data["envelope"] = dict(ok=True, result=result)
        elif error is not None:
            data["envelope"] = dict(ok=False, error=error)
        state = step("backend", "backend", id=task["id"], backend=data)["state"]
        check(state["next"] == next_kind, state)
        return state

    frame("open", "list")
    frame("list", "create", {"terminals": []})
    frame("create", "before", {"pane": {"handle": handle}})
    frame("before", "idle", {"terminal": {"source": "screen", "tail": before}})
    frame("idle", "send", idle)
    retry = "demo-01"
    lost = frame("send", "open", error={"code": "connection_closed",
                                        "data": {"orchestrationRequestId": retry}})
    check(lost["retry"] == retry, lost)
    step("advance", "flushed", seconds=lost["delay"])
    frame("open", "list", retry=retry)
    frame("list", "before", {"terminals": [{"handle": handle, "paneTitle": task["thread"]}]})
    frame("before", "send", {"terminal": {"source": "screen", "tail": before}})
    prompt = {"requestId": retry, "stages": ["turn_started"]}
    signal = frame("send", "wait", {"send": {"accepted": True, "prompt": prompt}}, retry=retry)
    check(signal["signal"] == "started", signal)
    job = step("compute", "completed", id=task["id"], task="ZIP打包")
    step("compute", "error", id=task["id"], task="ZIP打包")
    frame("wait", "wait", error={"code": "timeout"})
    frame("wait", "after", idle)
    after = ["› 请将两个文件打包", "• Explored", "  └ List demo",
             "• 两个文件已打包。", "─ Worked for 3s", *before]
    frame("after", "completed", {"terminal": {"handle": handle, "source": "screen", "tail": after}})
    check(job["slot"] == 2 and job["requests"][:3] == ["put", "put", "run"]
          and job["requests"][-1] == "get", job)
    step("act", "error", id=task["id"], task="ZIP打包")
    print("4. 凭原回执编号确认开始，第二台站端执行了 " + " → ".join(job["requests"]) + "。")
    step("peek", "waiting")
    step("advance", "flushed", seconds=3)
    step("file-unlink", "file-unlink")
    step("peek", "error")
    step("file-link", "file-link")
    delivery = step("peek", "outbox")
    check(delivery["downloaded"] and "两个文件已打包。" in delivery["parts"][0]
          and "Explored" not in delivery["parts"][0], delivery)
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
    def observed_delivery(item):
        rows = []
        title = "项目组(3)" if item["to"] == "项目组" else item["to"]
        for part in item["parts"]:
            before = [{"side": "L", "text": "前文"}]
            after = before + [{"side": "R", "text": part}]
            rows.append({"title": title, "before": before, "checks": [{"after": after}]})
        if "attachment" in item:
            rows.append({"title": title, "checks": [{"changed": True, "cleared": True}]})
        return rows

    evidence = observed_delivery(delivery)
    wrong = [dict(evidence[0], title="项目组"), *evidence[1:]]
    rejected = step("verify-delivery", "unconfirmed", id=delivery["id"], delivery=wrong)
    check(rejected["state"]["reason"] == "wrong-chat", rejected)
    check(step("peek", "outbox") == delivery, "Wrong title retired reply")
    step("verify-delivery", "ack", id=delivery["id"], delivery=evidence)
    print("5. 从助手画面提取答复，过滤工具日志。原私聊通过 /取 领到 ZIP，两个文件已逐字节比对。")
    step("act", "completed", id=group["id"], answer="收到，已按计划完成。")
    reply = step("peek", "outbox")
    check(reply["to"] == "项目组" and "张三" in reply["parts"][0] and "attachment" not in reply, reply)
    step("verify-delivery", "ack", id=reply["id"], delivery=observed_delivery(reply))
    for kind, text in (("retry", "不用重发"), ("reconnected", "又连上工作区了")):
        update = step("dispatch-peek", "notice")
        check(update["kind"] == kind and update["to"] == "主控" and update["request"] == task["id"]
              and text in update["parts"][0], update)
        step("ack", "ack", id=update["id"])
    reply_notice(step, "项目组", refused["text"])
    reply_notice(step, "主控", offers["text"])
    check(step("status", "status")["pending"] == 0, "Incomplete session")
    print("6. 新进程恢复了未确认的回执，已完成任务不能重跑。群回复独立确认。")
    def admin(*args, payload=None):
        fields = {"argv": args}
        if payload is not None:
            fields["payload"] = payload
        reply = step("admin", "admin", admin=fields)
        check(reply["ok"], reply)
        return reply["data"]

    inventory = admin("host-status")
    check(inventory["capacity"]["running"] == inventory["capacity"]["sharedRunning"] == 1, inventory)
    host = admin("host-packages", payload={"version": "22.04"})
    check(not host["ready"] and host["packagesMissing"], host)
    comm = admin("comm-packages", payload={})
    check(not comm["ready"], comm)
    report = step("diagnose", "diagnostic", diagnostic={
        "steps": "459", "width": 800, "lines": ["搜索"], "self": "助手", "mention": "@助手\u2005任务",
        "memory": {"current": {"path": "0::/demo.slice/bridge", "stat": "anon 1073741824"}},
    })
    check(report["window"] == "主界面" and report["plan"] == ["calibrate", "probe", "read"]
          and report["copyForm"]["separator"] == [8197] and report["memory"]["suggestMaxMB"] == 1536, report)
    stations = admin("compute", "stations", "ws01", payload={"mode": "multi", "labels": {"2": "离线二号"}})
    check(stations["labels"]["2"] == "离线二号" and stations["mode"] == "multi", stations)
    admin("set-component", "ws02", "wxbridge", "off")
    message("disabled", "drop", text="/暂停")
    admin("set-component", "ws02", "wxbridge", "on")
    admin("set-port", "ws01", "6770")
    check(not step("status", "status")["linked"], "Stale port binding")
    post("ws02/orcalink", {"on": True}, count=2)
    check(step("status", "status")["linked"], "Pair failed")
    stopped = step("zone-stop", "zone-stopped", zone="work")
    check(not stopped["linked"], stopped)
    post("ws02/filelink", {"on": True}, status=409, count=0)
    step("zone-start", "zone-started", zone="work")
    post("ws02/compute/mode", {"mode": "single"}, status=409, count=0)
    post("ws01/compute/mode", {"mode": "single"}, count=2)
    if not step("zone-status", "zone-status", zone="work")["linked"]:
        step("link", "linked")
    removed = message("old-owner", "forward", text="请看这一条")
    changed = admin("set-contacts", "ws02", payload={"contacts": [{"name": "新联系人", "agent": "claude"}]})
    check(changed["discarded"] == 1, changed)
    message("old-command", "drop", text="/停")
    step("act", "error", id=removed["id"], answer="禁止交付")
    check(step("status", "status")["pending"] == 0, "Withdrawn request still active")
    print("7. 选站、组件开关、端口重配、工作区启停和名单变更通过。已撤销的请求无法交付。")

    proc = start(stored=True)
    persistent = message("saved", "forward", text="检查算力站")
    proc = start(stored=True)
    message("saved", "drop", text="检查算力站")
    step("act", "completed", task="自检", id=persistent["id"])
    proc = start(stored=True)
    pending = step("peek", "outbox")
    check(pending["request"] == persistent["id"], pending)
    step("ack", "ack", id=pending["id"])
    proc = start(stored=True)
    check(step("status", "status")["pending"] == 0, "Receipt appeared again after restart")
    print(f"8. 专用目录自动保存队列、去重记录和回执。共验证 {len(calls)} 次交互。")


def main():
    with tempfile.TemporaryDirectory(prefix="zones-") as tmp:
        binary = Path(tmp).resolve() / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        @contextmanager
        def session(stored):
            args = ["-offline-zones-store", str(Path(tmp).resolve() / "session")] if stored else ["-offline-zones-log"]
            with subprocess.Popen([binary, *args], cwd=tmp,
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
            def start(stored=False):
                stack.close()
                return stack.enter_context(session(stored))
            exercise(start)


if __name__ == "__main__":
    main()
