"""Verify native host migration and a separate history backup across two offline routes."""

import base64
from contextlib import contextmanager
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import threading

sys.dont_write_bytecode = True
from bootstrap import check, reply_notice
from bridge_files import confirm_notice, tree
from demo import build
from workers import verify


EMPTY = "-offline-zones-empty-store"
NORMAL = "-offline-zones-store"
A, B = "甲值班", "乙值班"
REVIEW = "我识别到的是：\n核对甲区状态\n回 /确认 才发给 claude，10 分钟内有效"
NAME = "乙记录.txt"
DATA = "第二个工作区的离线示例\n".encode()
SHA = hashlib.sha256(DATA).hexdigest()
USERS = dict(ws01="workalpha", ws02="chatalpha", ws03="workbeta", ws04="chatbeta")
NAMES = dict(ws01="研发甲", ws02="联络甲", ws03="研发乙", ws04="联络乙")
INDEX = "study/host.json"
HISTORY = "study/session.bin"
STATE = "var/lib/workspace-ctl/state.json"


class Lab:
    def __init__(self, binary, root):
        self.binary = binary
        self.cwd = root
        self.env = dict(os.environ, TEMP=str(root), TMP=str(root), TMPDIR=str(root))
        self.count = self.sessions = 0

    @contextmanager
    def session(self, flag, store):
        check(flag in (EMPTY, NORMAL), "未知主机类型")
        self.sessions += 1
        with subprocess.Popen([self.binary, flag, store], cwd=self.cwd, env=self.env,
                              stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
            timer = threading.Timer(90, proc.kill)
            timer.start()

            def step(op, action=None, **fields):
                self.count += 1
                proc.stdin.write(json.dumps(dict(op=op, **fields)).encode("ascii") + b"\n")
                proc.stdin.flush()
                data = proc.stdout.readline()
                check(data, f"第 {self.count} 步没有收到 {op} 的回复")
                result = json.loads(data)
                check(result.get("action") == (action or op), (self.count, op, result))
                return result

            try:
                yield step
            finally:
                try:
                    proc.stdin.close()
                    proc.wait()
                finally:
                    timer.cancel()
                    if proc.poll() is None:
                        proc.kill()
            check(proc.returncode == 0, "会话异常退出")

    def transfer(self, op, source, target, history, *, reject=False, active="ws04"):
        self.count += 1
        result = subprocess.run([self.binary, "-offline-" + op, source, target], cwd=self.cwd, env=self.env,
                                stdin=subprocess.DEVNULL, capture_output=True, timeout=45)
        if reject:
            check(result.returncode and not result.stdout, f"{op} 没有拒绝无效请求")
            return
        check(result.returncode == 0 and len(result.stdout.splitlines()) == 1,
              (op, result.returncode, result.stderr.decode("utf-8", "replace")))
        report = json.loads(result.stdout)
        check(report["action"] == op and report["history"] == history and report["zones"] == 4
              and report["routes"] == 2 and report["comm"] == active
              and report["work"] == ("ws03" if active == "ws04" else "ws01"), report)
        check(report["cli"] == (EMPTY if history else NORMAL) and report["panel"] ==
              ("-offline-panel-empty-store" if history else "-offline-panel-store"), report)
        return report

    def reject_type(self, flag, store):
        before = tree(store)
        self.count += 1
        result = subprocess.run([self.binary, flag, store], cwd=self.cwd, env=self.env,
                                input=b'{"op":"status"}\n', capture_output=True, timeout=30)
        check(result.returncode and not result.stdout and tree(store) == before, "混用初始类型改动了会话")


def panel(step, suffix, body=None, status=200):
    req = dict(method="GET" if body is None else "POST", path="/api/workspaces" + suffix)
    if body is not None:
        req["body"] = body
    result = step("panel-api", api=req)
    check(result["status"] == status and result["ok"] == (status < 300), (suffix, result))
    return result.get("data")


def message(step, mid, who, action, **fields):
    return step("message", action, message=dict(id=mid, title=who, side="L", **fields))


def attach(step, who, action):
    packet = dict(name=NAME, data=base64.b64encode(DATA).decode("ascii"))
    return message(step, "upload", who, action, attachment=packet)


def status(step, who, pending):
    w, c, slot = ("ws01", "ws02", 2) if who == A else ("ws03", "ws04", 1)
    s = step("status")
    check(s["comm"] == c and s["work"] == w and s["slot"] == slot and s["linked"]
          and s["mode"] == "auto" and s["files"] == (who == B) and s["pending"] == pending, s)


def start_pair(step, w, c, owner):
    work = panel(step, "", dict(name=NAMES[w], user=USERS[w]), 202)
    comm = panel(step, "", dict(name=NAMES[c], user=USERS[c], role="comm", contact=owner, target=w), 202)
    check(work["id"] == w and comm["id"] == c and comm["target"] == w and comm["link"]["paired"], comm)
    slots = [dict(slot=1, label=owner + "一号", online=True)]
    if owner == A:
        slots.append(dict(slot=2, label=owner + "二号", online=True))
    step("stations", id=w, mode="multi" if owner == A else "single", stations=slots)
    step("select", "selected", slot=len(slots))
    if owner == B:
        panel(step, "/" + c + "/filelink", dict(on=True))
    status(step, owner, 0)


def prepare(step):
    start_pair(step, "ws01", "ws02", A)
    panel(step, "/ws02/wxbridge-mode", dict(mode="manual"))
    resume = message(step, "resume", A, "reply", text="/继续")
    check(resume["to"] == A and resume["command"] == "resume", resume)
    reply_notice(step, A, resume["text"], wrong=B)
    status(step, A, 0)
    check(attach(step, A, "drop")["reason"] == "file-link", "甲误获文件授权")
    pending = message(step, "review", A, "reply", ocr="核对甲区状态")
    check(pending["reason"] == "pending" and pending["to"] == A and pending["text"] == REVIEW, pending)
    panel(step, "/ws02/stop", {})

    start_pair(step, "ws03", "ws04", B)
    message(step, "cross", A, "drop", text="不属于此区")
    attach(step, B, "buffer")
    message(step, "caption", B, "buffer", text="@codex 校验乙区记录")
    task, = step("advance", "flushed", seconds=4)["items"]
    check(task["work"] == "ws03" and task["uploaded"] == 1 and task["agent"] == "codex", task)
    sent = step("assistant", id=task["id"], assistant={})
    check(sent["next"] == "wait" and sent["can_compute"], sent)
    status(step, B, 1)
    return sent


def inventory(step):
    rows = {zone["id"]: zone for zone in panel(step, "")}
    check({k: v["name"] for k,v in rows.items()} == NAMES and {k: v["user"] for k,v in rows.items()} == USERS,
          "分区名称或自定义用户名丢失")
    for w, c, who in (("ws01", "ws02", A), ("ws03", "ws04", B)):
        work, comm = rows[w], rows[c]
        check(work["linkedFrom"] == [c] and work["xferFrom"] == ([c] if who == B else []), work)
        check(comm["target"] == w and comm["contact"] == who and comm["link"]["paired"]
              and comm["state"] == ("stopped" if who == A else "running"), comm)
        labels = [s["label"] for s in work["compute"]["stations"]]
        check(labels == ([A + "一号", A + "二号"] if who == A else [B + "一号"]), labels)


def complete_beta(step, sent):
    status(step, B, 1)
    inventory(step)
    live = step("runtime-status")
    check(not live["stations"] and "assistant" not in live and live["files"]["disk"]
          and live["files"]["in"] == 1 and live["files"]["bytes"] == len(DATA), live)
    pending, = step("assistant-status")["items"]
    check(pending["next"] == "wait" and pending["can_compute"] and pending["thread"] == sent["thread"], pending)
    check(not step("assistant", assistant={})["items"], "乙区已发送的记录被重复提交")
    rid = pending["id"]
    notice = step("dispatch-peek", "notice")
    check(notice["kind"] == "ack" and notice["to"] == B and notice["request"] == rid, notice)
    step("ack", id=notice["id"])
    job = step("compute", "completed", id=rid, task="文件校验", params=[SHA])
    check(job["slot"] == 1 and job["work"] == "ws03" and SHA in job["result"], job)
    station, = step("runtime-status")["stations"]
    check(station["slot"] == 1 and station["process"] and station["connected"], station)
    answer = step("assistant", id=rid, assistant=dict(use_result=True))
    check(answer["steps"] == ["wait", "after"] and answer["handle"] == sent["handle"], answer)
    item = step("dispatch-peek", "outbox")
    check(item["request"] == rid and item["to"] == B and SHA in item["parts"][0], item)
    return item


def restored_beta(step, beta):
    status(step, B, 1)
    inventory(step)
    view = step("runtime-status")
    check(not view["stations"] and "assistant" not in view, "重放启动了工作进程")
    check(step("dispatch-peek", "outbox") == beta, "乙区未确认的回执发生变化")
    step("compute", "error", id=beta["request"], task="文件校验", params=[SHA])


def switch_to_alpha(step, beta):
    restored_beta(step, beta)
    verify(step, beta, A, False)
    step("use-comm", "using", id="ws02")
    inactive = step("status")
    check(inactive["comm"] == "ws02" and not inactive["linked"] and not inactive["files"], inactive)
    step("ack", "error", id=beta["id"])
    panel(step, "/ws02/start", {}, status=409)
    panel(step, "/ws04/stop", {})
    panel(step, "/ws02/start", {})
    status(step, A, 0)
    step("ack", "error", id=beta["id"])
    message(step, "wrong-room", B, "drop", text="此处不应受理")
    check(attach(step, A, "drop")["reason"] == "file-link", "甲区文件授权在导入后发生变化")
    confirm_notice(step, "confirm-prompt", A, REVIEW, wrong=B)
    task = message(step, "review-ok", A, "forward", text="/确认")
    check(task["work"] == "ws01" and task["body"] == "核对甲区状态" and task["agent"] == "claude", task)
    rid = task["id"]
    check(rid != beta["request"] and step("assistant", id=rid, assistant={})["can_compute"], task)
    notice = step("dispatch-peek", "notice")
    check(notice["request"] == rid and notice["to"] == A and notice["kind"] == "ack", notice)
    step("ack", id=notice["id"])
    job = step("compute", "completed", id=rid, task="自检")
    check(job["work"] == "ws01" and job["slot"] == 2, job)
    worker, = step("runtime-status")["stations"]
    check(worker["process"] and worker["slot"] == 2 and worker["connected"], worker)
    step("assistant", id=rid, assistant=dict(use_result=True))
    step("advance", "flushed", seconds=3)
    alpha = step("dispatch-peek", "outbox")
    check(alpha["request"] == rid and alpha["to"] == A and alpha["id"] != beta["id"], alpha)
    return alpha


def finish(step, alpha, beta):
    status(step, A, 1)
    check(step("dispatch-peek", "outbox") == alpha, "甲区回执没有恢复")
    step("ack", "error", id=beta["id"])
    verify(step, alpha, A, True)
    status(step, A, 0)
    panel(step, "/ws02/stop", {})
    panel(step, "/ws04/start", {})
    restored_beta(step, beta)
    step("ack", "error", id=alpha["id"])
    verify(step, beta, B, True)
    status(step, B, 0)
    step("dispatch-peek", "error")


def inspect(files, sent, history):
    def read(name):
        return json.loads(files[name])

    index = read(INDEX)
    hashes = {k: hashlib.sha256(v).hexdigest() for k, v in files.items() if k != INDEX}
    check(index["sha256"] == hashes and index["active"] == "ws04" and index["names"] == NAMES,
          "主机索引与实际目录不一致")
    check(index.get("with_history", False) == (history is not None), "历史类型不符")
    state = read(STATE)["workspaces"]
    check(set(state) == set(USERS), "原目录中的分区数量不符")
    for zone, user in USERS.items():
        record = state[zone]
        check(record["user"] == user and record["home"] == "/home/" + user, zone)
    for w, c, who, slot in (("ws01", "ws02", A, 2), ("ws03", "ws04", B, 1)):
        control = f"etc/workspace-mgr/wxbridge/{c}/"
        check(files[control + "target-home"] == ("/home/" + USERS[w] + "\n").encode("ascii"), control)
        check(read(control + "contacts.json")["contacts"] == [dict(name=who, agent="claude")], who)
        check(state[c]["target"] == w and state[c]["link"]["paired"]
              and state[c]["xfer"]["keyed"] == (who == B), c)
        check(files[f"home/{USERS[w]}/.local/state/pc/station"] == f"{slot}\n".encode("ascii"), w)
        published = read(f"run/workspace-compute/{w}/stations.json")
        registry = read(f"var/lib/workspace-compute/{w}/stations.json")
        check(published["mode"] == registry["mode"] == ("multi" if who == A else "single"), w)
        check([v["slot"] for v in published["stations"]] == list(range(1, slot + 1)), w)
    request = read("etc/workspace-mgr/wxbridge/ws02/mode.json")
    check(request["mode"] == "manual" and read("home/chatalpha/.wxbridge/modeseq.json")["seq"] == request["seq"]
          and "home/chatalpha/.wxbridge/pause" not in files, "旧的人工模式请求不应覆盖后来的继续")
    check(read("home/chatalpha/.wxbridge/pending.json")["text"] == "核对甲区状态", "未找到甲区待确认文字")
    prompt, = read("home/chatalpha/.wxbridge/sendq.json")
    check(prompt == dict(id=prompt["id"], to=A, text=REVIEW), prompt)
    if history is not None:
        check(files[HISTORY] == history, "备份没有保留完整的原始历史")
        return
    check(HISTORY not in files, "普通导出夹带事件历史")
    queued, = read("home/chatbeta/.wxbridge/queue/codex.json")
    check(queued["id"] == sent["id"] and queued["state"] == "sent"
          and queued["before"]["handle"] == sent["handle"], queued)
    check(files[f"home/workbeta/data/transfer/in/{NAME}"] == DATA, "缺少乙区登记的入件")
    check(f"home/workalpha/data/transfer/in/{NAME}" not in files, "乙区入件泄露到甲区")


def bare_control(lab, root, native):
    # A separate fixture contains only the original inventory and controls.
    bare = root / "原始配置"
    shutil.copytree(native, bare, ignore=shutil.ignore_patterns("study", "home", "run", "workspace-compute"))
    target = root / "独立验证"
    result = lab.transfer("host-import", bare, target, False, active="ws02")
    with lab.session(result["cli"], target) as step:
        state = step("mode-status")
        check(state["comm"] == "ws02" and state["pending"] and not state["have_applied"]
              and state["mode"] == "auto" and state["requested"] == "manual", state)
        step("use-comm", "using", id="ws04")
        state = step("status")
        check(state["work"] == "ws03" and state["linked"] and state["files"] and state["slot"] == 0, state)
    controls = bare / "etc/workspace-mgr/wxbridge"
    shutil.copyfile(controls / "ws04/target-home", controls / "ws02/target-home")
    invalid = root / "错误目录"
    lab.transfer("host-import", bare, invalid, False, reject=True)
    check(not invalid.exists(), "错误目标分配创建了新仓")


def roundtrip(lab, original, folder, new_store, sent, history=None):
    backup = history is not None
    before = tree(original)
    report = lab.transfer("host-backup" if backup else "host-export", original, folder, backup)
    check(tree(original) == before, "导出改动了原始会话")
    files = tree(folder)
    check(report["files"] == len(files), "导出文件数不符")
    inspect(files, sent, history)
    restored = lab.transfer("host-import", folder, new_store, backup)
    check(restored["files"] == len(files) and tree(folder) == files, "中转目录发生变化")
    after = tree(new_store)
    lab.transfer("host-import", folder, new_store, backup, reject=True)
    check(tree(new_store) == after, "重复导入覆盖新仓")
    lab.reject_type(NORMAL if backup else EMPTY, new_store)
    return restored["cli"]


def exercise(binary, root):
    lab = Lab(binary, root)
    native, replay = root / "原格式恢复", root / "备份恢复"
    with tempfile.TemporaryDirectory(prefix="sources-", dir=root) as tmp:
        source = Path(tmp)
        old, outgoing, backup = source / "旧仓", source / "主机目录", source / "完整历史"
        with lab.session(EMPTY, old) as step:
            sent = prepare(step)
        plain = roundtrip(lab, old, outgoing, native, sent)
        print("1. 四个分区使用不同用户名。甲区保留待核对文字，乙区的助手已接收一份附件。")
        bare_control(lab, source, outgoing)
        print("2. 仅凭原始主机配置和控制文件也能导入。目标家目录错配时拒绝导入。")
        with lab.session(EMPTY, old) as step:
            saved = complete_beta(step, sent)
        history = base64.b64decode(json.loads((old / "session.json").read_bytes())["snapshot"], validate=True)
        full = roundtrip(lab, old, backup, replay, sent, history)
    check(not source.exists(), "旧仓与导出目录未清理")
    print("3. 乙区校验文件后另存完整历史。拒绝覆盖已有目标、混用启动方式。移除全部临时源目录。")
    with lab.session(plain, native) as step:
        fresh = complete_beta(step, sent)
    cases = [("原格式", plain, native, fresh), ("历史备份", full, replay, saved)]
    for index, (name, flag, folder, beta) in enumerate(cases, start=4):
        with lab.session(flag, folder) as step:
            alpha = switch_to_alpha(step, beta)
        with lab.session(flag, folder) as step:
            finish(step, alpha, beta)
        with lab.session(flag, folder) as step:
            status(step, B, 0)
            step("dispatch-peek", "error")
            step("use-comm", "using", id="ws02")
            check(not step("status")["pending"], "已确认回执重现")
        print(f"{index}. {name}恢复通过。乙区使用一号站，甲区使用二号站。错误会话不能确认回执。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-host-files-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次离线交互，启动了 {sessions} 个会话进程，临时目录已清理。")
