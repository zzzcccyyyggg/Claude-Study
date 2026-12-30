"""Verify a full station round trip across restarts of a fresh offline host."""

import base64
from contextlib import contextmanager, ExitStack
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


def reply_notice(step, to, text, *, wrong=None, title=None):
    """Confirm only the next queued text, independently of the command's inline result."""
    item = step("dispatch-peek", "notice")
    check(item["kind"] == "reply" and item["to"] == to and item["parts"] == [text] and text
          and item["id"] and not item.get("request") and "attachment" not in item and "file" not in item,
          (to, text, item))
    if wrong:
        from workers import verify
        verify(step, item, wrong, False)
        verify(step, item, title or to, True)
    else:
        step("ack", "ack", id=item["id"])
    return item


def exercise(start):
    proc = start()
    count = 0

    def step(op, action=None, **fields):
        nonlocal count
        count += 1
        proc.stdin.write(json.dumps(dict(op=op, **fields)).encode("ascii") + b"\n")
        proc.stdin.flush()
        line = proc.stdout.readline()
        check(line, f"Step {count}: no reply to {op}")
        reply = json.loads(line)
        check(reply.get("action") == (action or op), (count, op, action, reply))
        return reply

    def panel(path, body=None, *, status=200, completed=1):
        request = dict(method="GET" if body is None else "POST", path="/api/" + path)
        if body is not None:
            request["body"] = body
        r = step("panel-api", api=request)
        check(r["status"] == status and r["completed"] == completed and r["ok"] == (status < 300),
              (count, path, r))
        if status >= 400:
            check(r["code"] == {400: "BAD_REQUEST", 409: "PRECONDITION"}[status], r)
        return r.get("data")

    def admin(*args, payload=None, code=0):
        fields = {"argv": args}
        if payload is not None:
            fields["payload"] = payload
        r = step("admin", admin=fields)
        check(r["ok"] == (code == 0) and r.get("code", 0) == code, (count, args, r))
        return r.get("data")

    def message(mid, action, title="主控", **fields):
        return step("message", action, message=dict(id=mid, title=title, side="L", **fields))

    def restart(pending):
        nonlocal proc
        state = step("status")
        inventory = panel("workspaces", completed=0)
        check(state["pending"] == pending and state["linked"] and state["files"]
              and state["slot"] == 1 and len(inventory) == 2, state)
        previous = proc
        proc = start()
        check(previous.returncode == 0 and proc is not previous, "前一进程未正常退出")
        check(step("status") == state, "重启后会话状态不一致")
        check(panel("workspaces", completed=0) == inventory, "重启后工作区或站点发生变化")

    def confirm(item, title, *, reject_wrong=False):
        rows = []
        for part in item["parts"]:
            before = [{"side": "L", "text": "请确认"}]
            after = before + [{"side": "R", "text": part}]
            rows.append(dict(title=title, before=before, checks=[dict(after=after)]))
        if reject_wrong:
            wrong = [*rows[:-1], dict(rows[-1], title="另一会话")]
            failed = step("verify-delivery", "unconfirmed", id=item["id"], delivery=wrong)
            check(failed["state"]["reason"] == "wrong-chat" and failed["index"] == len(rows) - 1, failed)
            check(step("peek", "outbox") == item, "未确认的回执丢失")
            restart(2)
            check(step("peek", "outbox") == item, "重启后未确认的回执发生变化")
            step("act", "error", id=item["request"], task="ZIP打包")
        ack = step("verify-delivery", "ack", id=item["id"], delivery=rows)
        check(ack["id"] == item["id"], ack)
        step("ack", "error", id=item["id"])

    def agent_state(result):
        return next(a["state"] for a in result["agents"] if a["id"] == "codex")

    def idle_host():
        state = step("status")
        check(not state["work"] and not state["comm"] and not state["linked"]
              and not state["files"] and not state["pending"] and not state["slot"], state)
        check(panel("workspaces", completed=0) == [], "工作区列表非空")
        cap = panel("host")["capacity"]
        check(cap["running"] == cap["sharedRunning"] == 0, cap)

    idle_host()
    panel("workspaces", dict(name="缺目标", role="comm"), status=400, completed=0)
    work = panel("workspaces", dict(name="研发"), status=202, completed=4)
    wid = work["id"]
    w = "workspaces/" + wid
    check(wid == "ws01" and work["role"] == "work" and work["state"] == "running"
          and work["setupVersion"] == 1 and agent_state(work) == "ok", work)
    comm = panel("workspaces", dict(name="联络", role="comm", target=wid), status=202, completed=6)
    cid = comm["id"]
    c = "workspaces/" + cid
    check(cid == "ws02" and comm["role"] == "comm" and comm["target"] == wid
          and comm["state"] == "running" and comm["link"]["paired"] and not comm["xfer"]["enabled"]
          and "agents" not in comm and comm["wxbridge"]["state"] == "running", comm)
    panel("workspaces", dict(name="超额", role="comm", target=wid), status=409, completed=0)
    inventory = admin("host-status")["capacity"]
    check(inventory["running"] == inventory["sharedRunning"] == 1, inventory)
    check([r["id"] for r in admin("files-list")["workspaces"]] == [wid, cid], "文件通道清单不符")
    initial = step("status")
    check(initial["linked"] and not initial["files"] and not initial["slot"]
          and initial["work"] == wid and initial["comm"] == cid, initial)
    print(f"1. 空白主机创建 {wid} 和 {cid}，自动配对消息，文件尚未授权。")

    remove = dict(action="uninstall", agent="codex")
    panel(c + "/agents", remove, status=409, completed=0)
    panel(w + "/wxbridge-mode", dict(mode="manual"), status=409, completed=0)
    step("use-comm", "error", id=wid)
    check(agent_state(panel(w + "/agents", remove)) == "absent", "卸载未生效")
    repair = panel(w + "/repair-agents", {})
    check(agent_state(repair) == "absent" and repair["agentsBroken"] == [], repair)
    admin("agent", wid, "install", "codex", payload={"npmBusy": True}, code=5)
    check(agent_state(panel(w)) == "absent", "安装器忙时状态发生变化")
    installed = panel(w + "/agents", dict(action="install", agent="codex"))
    check(agent_state(installed) == "ok", installed)
    print("2. 两区职责分离。修复保留主动卸载状态，安装器忙时拒绝安装，重试成功。")

    roster = dict(contacts=[dict(name="主控", agent="claude")],
                  groups=[dict(name="项目组", self="助手", members=["小明"], agent="codex")])
    panel(c + "/contacts", roster)
    detail = panel(c)["wxbridge"]
    check(detail["contacts"] == detail["groups"] == 1, detail)
    message("unknown", "drop", title="陌生人", text="处理文件")
    message("outsider", "drop", title="项目组(3)", sender="访客", text="@助手 请核对")
    lock = dict(owner="bootstrap")
    hold = step("yield", **{"yield": dict(lock, op="hold", running=True)})["state"]
    check(hold["blocked"] and hold["phase"] == "waiting", hold)
    ready = step("yield", **{"yield": dict(lock, op="poll", running=False)})["state"]
    check(ready["phase"] == "diag" and ready["code"] == 5, ready)
    step("yield", "error", **{"yield": dict(op="release", owner="other")})
    bridge = admin("wxbridge-status", cid)
    check(not bridge["ready"] and bridge["status"]["state"] == "diag", bridge)
    message("blocked", "drop", text="诊断期间")
    report = step("diagnose", "diagnostic",
                  diagnostic=dict(steps="459", width=800, lines=["搜索"], self="助手", mention="@助手 任务"))
    check(report["window"] == "主界面" and report["plan"] == ["calibrate", "probe", "read"], report)
    released = step("yield", **{"yield": dict(lock, op="release")})["state"]
    check(not released["blocked"] and released["phase"] == "idle", released)
    check(admin("wxbridge-status", cid)["ready"] and step("status")["pending"] == 0, "让出后状态错误")
    print("3. 诊断期间暂停接收，只有持有者可以释放。未授权的私聊与群消息均被拦截。")

    files = {"清单.csv": "名称,数量\n纸箱,5\n".encode(), "说明.txt": b"bootstrap demo\n"}

    def attach(name, action):
        payload = dict(name=name, data=base64.b64encode(files[name]).decode("ascii"))
        return message("file-" + name, action, attachment=payload)

    rejected = attach("说明.txt", "drop")
    check(rejected["reason"] == "file-link", rejected)
    targets = message("list", "reply", text="/列表")
    reply_notice(step, "主控", targets["text"])
    panel(c + "/filelink", dict(on=True), completed=2)
    info = admin("files-info", wid)["files"]
    check(info["ok"] and len(info["keys"]) == 1 and step("status")["files"], info)
    for name in files:
        attach(name, "buffer")
    message("caption", "buffer", text="请把这两份材料打包")
    batch = step("advance", "flushed", seconds=4)["items"]
    check(len(batch) == 1, batch)
    task = batch[0]
    check(task["action"] == "forward" and task["work"] == wid and task["comm"] == cid
          and task["agent"] == "claude" and task["uploaded"] == task["attachments"] == len(files), task)
    group = message("team", "forward", title="项目组(3)", sender="小明", text="@助手 核对进度")
    check(group["agent"] == "codex" and group["session"] != task["session"], group)
    duplicate = message("team", "drop", title="项目组(3)", sender="小明", text="@助手 核对进度")
    check(duplicate.get("reason") == "duplicate", duplicate)
    check(step("status")["pending"] == 2, "重复请求或会话混用")
    print("4. 开通独立文件通道，私聊的两份附件与说明合并，群聊进入另一会话。")

    job = dict(id=task["id"], task="ZIP打包")
    step("act", "error", **job)
    station = dict(slot=1, label="本机", online=True)
    step("stations", "error", id=cid, stations=[station])
    step("stations", id=wid, stations=[station])
    compute = panel(w + "/compute")
    check(compute["paired"] and compute["online"] and compute["stations"][0]["label"] == "本机", compute)
    result = step("act", "completed", **job)
    trace = result["requests"]
    check(result["slot"] == 1 and result["job"] and trace[:3] == ["put", "put", "run"]
          and trace[-1] == "get" and all(t == "wait" for t in trace[3:-1]), result)
    step("act", "error", **job)
    step("peek", "waiting")
    step("advance", "flushed", seconds=3)
    panel(c + "/filelink", dict(on=False))
    step("peek", "error")
    panel(c + "/filelink", dict(on=True), completed=2)
    offer = step("peek", "outbox")
    check(offer["request"] == task["id"] and offer["to"] == "主控" and offer["downloaded"]
          and offer["file"]["status"] == "offered" and "attachment" not in offer, offer)
    name = offer["file"]["name"]
    refused = message("cross", "reply", title="项目组(3)", sender="小明", text="@助手 /取 " + name)
    check("attachment" not in refused, "群聊收到私聊成果")
    confirm(offer, "主控", reject_wrong=True)
    claim = message("claim", "reply", text="/取 " + name)
    check(claim["to"] == "主控" and claim["file"]["status"] == "queued"
          and claim["attachment"]["name"] == name, "领取结果不符")
    blob = base64.b64decode(claim["attachment"]["data"], validate=True)
    with zipfile.ZipFile(io.BytesIO(blob)) as archive:
        check(sorted(archive.namelist()) == sorted(files), archive.namelist())
        for key, raw in files.items():
            check(archive.read(key) == raw, f"归档内容不符 {key}")
    print("5. 重启后恢复待确认的私聊回执，重复作业被拒绝。领取 ZIP 后已逐一核对文件。")

    step("act", "completed", id=group["id"], answer="已核对。")
    reply = step("peek", "outbox")
    check(reply["request"] == group["id"] and reply["to"] == "项目组" and "小明" in reply["parts"][0]
          and "attachment" not in reply, reply)
    confirm(reply, "项目组(3)")
    reply_notice(step, "项目组", refused["text"], wrong="主控", title="项目组(3)")
    check(step("status")["pending"] == 0, "仍有未确认任务")
    restart(0)
    step("peek", "error")
    listing = message("claimed", "reply", text="/文件")
    reply_notice(step, "主控", listing["text"])
    check(listing["file"]["reason"] == "list" and not listing["file"].get("choices"), listing)
    print("6. 第二次重启后，已确认的回复和已领取的文件均未再次出现。")
    panel(c + "/destroy", dict(name="名称不符", deleteHome=True), status=400, completed=0)
    check(step("status")["linked"], "误删通信区")
    for path, item in ((c, comm), (w, work)):
        removed = panel(path + "/destroy", dict(name=item["name"], deleteHome=True))
        check(removed["state"] == "destroyed" and not removed["homeKept"], removed)
    idle_host()
    print("7. 核对名称后注销两个合成工作区，主机恢复空白。")
    return count


def main():
    with tempfile.TemporaryDirectory(prefix="bootstrap-") as tmp:
        folder = Path(tmp).resolve()
        binary = folder / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        env = dict(os.environ, TEMP=str(folder), TMP=str(folder), TMPDIR=str(folder))
        args = [binary, "-offline-zones-empty-store", folder / "state"]

        @contextmanager
        def session():
            with subprocess.Popen(args, cwd=folder, env=env,
                                  stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
                timer = threading.Timer(45, proc.kill)
                timer.start()
                try:
                    yield proc
                finally:
                    try:
                        proc.stdin.close()
                        proc.wait()
                    finally:
                        timer.cancel()
                check(proc.returncode == 0, f"station exited with {proc.returncode}")

        with ExitStack() as stack:
            def start():
                stack.close()  # Release the previous process's exclusive store lock.
                return stack.enter_context(session())

            total = exercise(start)
    print(f"通过 {total} 次离线交互，临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
