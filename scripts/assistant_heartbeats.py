"""Keep a private station turn while a disk heartbeat disappears and recovers."""

from contextlib import contextmanager
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading

sys.dont_write_bytecode = True
from assistant_components import COMM, WORK, admin
from assistant_filelink import collect, state
from assistant_folder import SECOND
from assistant_multi_get import OTHER
from assistant_pc import pc, submit_message
from assistant_tables import setup
from bootstrap import check
from chunks import PEER
from demo import build
from host_files import NORMAL, panel
from native_targets import FILES


LEAF = Path(COMM) / ".wxbridge" / "status.json"
CAPTION = "请打包两份附件给我核对"
MARKER = "private-extra-field"
ABSENT = dict(state="absent", why=None, age=None)
UNKNOWN = dict(state="unknown", why=None, age=None)


@contextmanager
def session(binary, folder, homes, *, publish):
    check(homes.exists() != publish, "心跳目录的初始状态错误")
    flags = [NORMAL, folder / "state", "-publish-homes" if publish else "-bridge-homes", homes]
    env = dict(os.environ, TEMP=str(folder), TMP=str(folder), TMPDIR=str(folder))
    with subprocess.Popen([binary, *flags], cwd=folder, env=env,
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


def running(age):
    return dict(state="running", why=None, age=age, contacts=2, groups=0, manual=False)


def observe(step, expected, *, stopped=False):
    report = admin(step, "wxbridge-status", COMM)
    cards = {c["id"]: c for c in panel(step, "")}
    detail = panel(step, "/" + COMM)
    check(MARKER not in json.dumps([report, cards, detail]), "管理回复泄露了文件中的额外字段")
    check(report["id"] == COMM and report["mode"] == "auto" and report["ready"] is not stopped
          and report["status"] == dict(id=COMM, **expected), "管理命令返回了错误的心跳或运行状态")
    check(set(cards) == {WORK, COMM} and "wxbridge" not in cards[WORK], "工作区卡片出现微信状态")
    for view in (cards[COMM], detail):
        check(view["id"] == COMM and view["state"] == ("stopped" if stopped else "running"), view["id"])
        if stopped:
            check("wxbridge" not in view, "管理卡片仍显示已停止的通信区心跳")
        else:
            check(view["wxbridge"] == expected, "管理列表或详情未按文件更新")


def published(step, homes):
    check([p.relative_to(homes) for p in homes.rglob("*") if p.is_file()] == [LEAF],
          "心跳目录包含无关文件")
    raw = (homes / LEAF).read_bytes()
    doc = json.loads(raw)
    text = json.dumps(doc, ensure_ascii=False)
    check(not any(s in text for s in (PEER, OTHER, COMM, WORK, CAPTION, MARKER, *FILES)),
          "心跳文件包含联系人、请求、工作区或附件名")
    check(doc == step("bridge-describe")["status"] and len(raw) <= 4096 and doc["version"] == "D5"
          and doc["state"] == "running" and doc["contacts"] == 2 and doc["groups"] == 0,
          "磁盘记录与微信桥上次心跳不一致")
    return doc


def prepare(step, homes):
    observe(step, ABSENT)
    check(not (homes / LEAF).exists(), "尚未轮询就创建了状态文件")
    setup(step)
    initial = published(step, homes)
    observe(step, running(0))
    key, paths = submit_message(step, "codex", FILES, CAPTION)
    snapshot = step("bridge-status-file")
    check(snapshot["updatedAt"] == initial["updatedAt"] + 4 and snapshot["queued"]["1-codex"] == 1
          and published(step, homes) == initial, "即时快照改动了已发布的心跳")
    observe(step, running(4))
    return key, [*SECOND, "run", "ZIP打包", *paths], initial


def read_only(step, homes, key, command, initial):
    observe(step, running(4))
    path = homes / LEAF
    saved = path.read_bytes()
    path.write_bytes(b'{"state":')
    observe(step, UNKNOWN)
    path.unlink()
    observe(step, ABSENT)
    state(step, True, True)
    check(not step("runtime-status")["stations"], "管理查询提前启动了算力站")

    # A status document reports observations. It cannot change permissions,
    # switch modes or submit work, even if its contents contradict the loop.
    fake = dict(state="paused", why="bad-config", updatedAt=initial["updatedAt"] - 50,
                contacts=17, groups=3, manual=True, contactsBad=True, extra=MARKER)
    path.write_bytes(json.dumps(fake).encode())
    projection = dict(state="paused", why="bad-config", age=54, groups=3, manual=True, contactsBad=True)
    observe(step, projection)
    state(step, True, True)
    job = pc(step, key, command, "completed")
    trace = job["requests"]
    check(job["slot"] == 2 and job["task"] == "ZIP打包" and job["exit_code"] == 0
          and trace[:3] == ["put", "put", "run"] and trace[-1] == "get" and set(trace[3:-1]) <= {"wait"},
          "二号站未按原顺序处理私聊附件")
    step("bridge-tick", tick=dict(elapsed_ms=6000))
    latest = step("bridge-describe")["status"]
    check(latest["updatedAt"] == initial["updatedAt"] + 10 and latest["queued"]["1-codex"] == 1
          and latest["state"] == "running" and json.loads(path.read_bytes()) == fake,
          "只读目录被轮询改写或实际心跳被替换")
    observe(step, dict(projection, age=60))

    path.write_bytes(saved)
    admin(step, "stop", COMM)
    observe(step, running(10), stopped=True)
    admin(step, "start", COMM)
    observe(step, running(10))
    check(path.read_bytes() == saved, "重新启动通信区时改写了只读目录")
    return (key, job, command), latest


def restore(step, homes, request, latest):
    observe(step, running(0))
    check(published(step, homes) == latest, "新目录没有重建存档中的最后一次实际心跳")
    state(step, True, True)
    item, = step("assistant-status", mode="collect")["items"]
    check(all(item[k] == v for k, v in request[0].items()) and item["has_result"]
          and not item["can_compute"], "恢复后任务归属或执行状态错误")
    collect(step, request)
    observe(step, running(3))
    step("bridge-tick", tick=dict(elapsed_ms=7000))
    final = published(step, homes)
    check(final["updatedAt"] == latest["updatedAt"] + 10 and not any(final["queued"].values())
          and final["sendq"] == 0, "确认后的心跳仍有未完成任务")
    observe(step, running(0))


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="heartbeats-", dir=root) as tmp:
        folder = Path(tmp)
        homes, restored = folder / "homes", folder / "restored"
        with session(binary, folder, homes, publish=True) as step:
            pending = prepare(step, homes)
            count, runs = step.count, step.runs
        print("1. 首次轮询写出匿名心跳。私聊提交两份附件，读取即时快照未刷新管理端看到的时间。")
        with session(binary, folder, homes, publish=False) as step:
            request, latest = read_only(step, homes, *pending)
            count += step.count
            runs += step.runs
        print("2. 文件损坏、缺失或内容失实时，面板按文件显示，派单和授权保持原状。二号站完成打包。")
        with session(binary, folder, restored, publish=True) as step:
            restore(step, restored, request, latest)
            count += step.count
            runs += step.runs
        check(runs == 1 and json.loads((homes / LEAF).read_bytes()) == pending[2],
              "重复执行站端任务或改动了原目录")
        print("3. 新目录恢复上次真实轮询。原私聊校验 ZIP 并确认，下一次心跳显示队列已清空。")
    return count, 3


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-heartbeats-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
