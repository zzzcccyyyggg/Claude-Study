"""Verify station choice and one-shot routing from a pending private assistant turn."""

import base64
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_pc import answer, pc, submit_message
from bootstrap import check
from demo import build
from host_files import Lab, NORMAL
from native_targets import FILES, claim_zip


def output(step, key, action, slot, *args):
    call = dict(thread=key["thread"], handle=key["handle"], argv=["pc", *args])
    reply = step("assistant-pc", action, id=key["id"], pc=call)
    text = reply["stdout"]
    check(reply["work"] == "ws01" and type(reply["slot"]) is int and reply["slot"] == slot
          and type(reply["exit_code"]) is int and reply["exit_code"] == 0
          and isinstance(text, str) and text and not text.endswith(("\r", "\n")), reply)
    return json.loads(text) if args[-1] == "--json" else text


def inventory(step, key, current, mode):
    # The prefix selects a destination for status, but never filters the inventory.
    body = output(step, key, "pc-stations", current, "--站", "3", "站", "--json")
    rows = body["stations"]
    check(body["mode"] == mode and body["current"] == current and body["max"] == 3
          and [r["slot"] for r in rows] == [1, 2, 3] and not rows[2]["online"] and not rows[2]["label"]
          and [r["slot"] for r in rows if r["paired"]] == [1, 2]
          and [r["slot"] for r in rows if r["current"]] == [current], body)
    check([r["label"] for r in rows if r["paired"]] == ["一号", "二号"]
          and all(r["online"] and not r["paused"] and not r["expired"] for r in rows if r["paired"]), rows)


def status(step, key, slot, mode, *prefix):
    body = output(step, key, "pc-status", slot, *prefix, "status", "--json")
    check(body["online"] and body["slot"] == slot and body["mode"] == mode and "task" in body["effective"], body)


def select_second(step, key, checkpoint):
    before = checkpoint.read_bytes()
    inventory(step, key, 1, "single")
    status(step, key, 1, "single")
    for args in (["站", "extra"], ["status", "--bad"], ["用", "02"], ["用", "3"],
                 ["--站", "2", "status", "--json"]):
        pc(step, key, ["pc", *args])
    pc(step, dict(key, thread="ext-claude"), ["pc", "用", "2"])
    check(before == checkpoint.read_bytes(), "查询或错误参数改写了会话")
    step("file-unlink")
    for args in (["站"], ["status"], ["用", "2"]):
        pc(step, key, ["pc", *args])
    step("file-link")
    check(step("status")["slot"] == 1, "拒绝的选站操作改变了当前站点")

    before = history(checkpoint)
    text = output(step, key, "selected", 2, "--站", "1", "用", "2")
    check("已切换到2 号算力站" in text and "pc 用 1" in text, text)
    check(step("status")["slot"] == 2 and not step("runtime-status")["stations"], "切换站点启动了计算进程")
    check(history(checkpoint) == before + [dict(op="select", slot=2)], "选站没有单独记为 select 事件")


def history(checkpoint):
    data = base64.b64decode(json.loads(checkpoint.read_bytes())["snapshot"], validate=True)
    return [row["Request"] for row in json.loads(data[32:])["Events"]]


def inspect_routes(step, key, checkpoint):
    check(step("status")["slot"] == 2, "重启后未保留二号站")
    inventory(step, key, 2, "single")
    stations = output(step, key, "pc-stations", 2, "站")
    check("单算力站模式" in stations and "pc 用" in stations and "← 当前" in stations, stations)
    text = output(step, key, "pc-status", 2, "status")
    check("当前" in text and "2 号算力站" in text, text)
    pc(step, key, ["pc", "--站", "1", "status"])
    check(step("station-mode", mode="multi")["slot"] == 2, "切到多站模式改变了当前站")
    before = checkpoint.read_bytes()
    inventory(step, key, 2, "multi")
    status(step, key, 1, "multi", "--站", "1")
    text = output(step, key, "pc-status", 1, "--站", "1", "status")
    check("1 号算力站" in text and "当前用的还是 2 号" in text, text)
    status(step, key, 2, "multi")
    pc(step, key, ["pc", "--站", "3", "status"])
    check(step("status")["slot"] == 2 and before == checkpoint.read_bytes(), "临时查站改变了持久选择")
    check(not step("runtime-status")["stations"], "站点查询启动了计算进程")


def package(step, key, paths):
    argv = ["pc", "run", "ZIP打包", *paths, "--bg"]
    start = pc(step, key, argv, "submitted")
    job = start["job"]
    check(start["slot"] == 2 and start["task"] == "ZIP打包" and start["requests"] == ["put", "put", "run"], start)
    first = pc(step, key, ["pc", "--站", "1", "jobs"], "jobs")
    check(first["slot"] == 1 and not first["jobs"], first)
    current = pc(step, key, ["pc", "jobs"], "jobs")
    check(current["slot"] == 2 and [row["id"] for row in current["jobs"]] == [job], current)
    live = output(step, key, "pc-status", 2, "status", "--json")
    check(live["online"] and live["slot"] == 2 and job not in json.dumps(live), "站点摘要泄漏了任务编号")
    worker, = step("runtime-status")["stations"]
    check(worker["process"] and worker["slot"] == 2, worker)
    done = pc(step, key, ["pc", "--站", "1", "wait", job], "completed")
    check(done["job"] == job and done["state"] == "done" and done["slot"] == 2
          and done["requests"][-1] == "get" and set(done["requests"][:-1]) == {"wait"}, done)
    record, = pc(step, key, ["pc", "jobs"], "jobs")["jobs"]
    check(record["id"] == job and record["state"] == "done" and step("status")["slot"] == 2, record)
    return done, argv


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="stations-", dir=root) as tmp:
        folder = Path(tmp)
        lab = Lab(binary, folder)
        store = folder / "state"
        checkpoint = store / "session.json"
        with lab.session(NORMAL, store) as step:
            key, paths = submit_message(step, "codex", FILES, "请切到二号站，再把两份附件打包")
            select_second(step, key, checkpoint)
        print("1. 私聊助手查询站点并切换到二号站。撤权、回执错配和未配对站点均被拒绝。")

        with lab.session(NORMAL, store) as step:
            inspect_routes(step, key, checkpoint)
            done, argv = package(step, key, paths)
        print("2. 重启后临时查询一号站，默认打包仍交给二号站，按任务编号从原站收取结果。")

        with lab.session(NORMAL, store) as step:
            waiting, = step("assistant-status", mode="collect")["items"]
            check(waiting["has_result"] and all(waiting[k] == v for k, v in key.items()), waiting)
            offer = answer(step, (key, done, argv))
            claim_zip(step, offer, done)
            pc(step, key, ["pc", "用", "1"])
            step("dispatch-peek", "error")
            live, route = step("runtime-status"), step("status")
            stats = live["assistant"]["stats"]
            check(not live["stations"] and stats["submissions"] == 0 and stats["recovered"] == 1
                  and route["slot"] == 2 and not route["pending"] and not route["notices"], (live, route))
        print("3. 原私聊领回 ZIP，逐字节核对两份附件。已完成的回执不能再切换站点。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-stations-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
