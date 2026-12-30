"""Exercise an expiring second station and a pinned private ZIP job offline."""

import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND
from assistant_multi_get import OTHER, denied, idle
from assistant_pc import answer, pc, submit_message
from assistant_stations import inventory, output
from bootstrap import check
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL, panel
from native_targets import FILES, claim_zip


def compute(step, command, **payload):
    reply = step("admin", admin=dict(argv=["compute", command, "ws01"], payload=payload))
    check(reply["ok"] and reply["data"]["id"] == "ws01", reply)
    return reply["data"]


def stations(step, key, expires, expired=False):
    # An empty patch reads the saved labels. The response to a clear alone
    # would only tell us what the caller asked to change.
    labels = {"1": "一号"}
    if expires:
        labels["2"] = ""
    saved = compute(step, "stations", labels={})
    check(saved["mode"] == "multi" and saved["labels"] == labels, saved)
    table = output(step, key, "pc-stations", 1, "站", "--json")
    first, second, last = table["stations"]
    check(table["mode"] == "multi" and table["current"] == 1 and table["max"] == 3
          and first["slot"] == 1 and first["label"] == "一号" and first["current"] and first["online"]
          and last["slot"] == 3 and not last["paired"], table)
    check(second == dict(slot=2, paired=True, label="", expires=expires, expired=expired,
                        online=not expired, paused=False, current=False), second)
    text = output(step, key, "pc-stations", 1, "站")
    state = "已到期，请联系管理员续期" if expired else "在线"
    if expires and not expired:
        state += "  到期 " + expires[:10]
    check("  2 号  " + state in text.splitlines(), text)


def prepare(step):
    step("roster", roster=dict(contacts=[dict(name=PEER, agent="codex"), dict(name=OTHER, agent="claude")]))
    check(step("bridge-tick", tick={})["state"] == "running", "微信桥未就绪")
    key, paths = submit_message(step, "codex", FILES, "请用二号站打包两份附件")
    argv = [*SECOND, "run", "ZIP打包", *paths, "--bg"]
    inventory(step, key, 1, "single")
    pc(step, key, argv)
    changed = compute(step, "stations", mode="multi", labels={"2": ""})
    check(changed["mode"] == "multi" and changed["labels"] == {"1": "一号", "2": ""}, changed)
    stations(step, key, None)
    renewed = compute(step, "renew", slot=2, days=1)
    expires = renewed["expires"]
    check(renewed["slot"] == 2 and expires.endswith("Z"), renewed)
    stations(step, key, expires)
    return key, argv, expires


def expire(step, key, argv, expires):
    # Use the session clock. No sleep or change to the system clock.
    for _ in range(23):
        check(not step("advance", "flushed", seconds=3600)["items"], "等待期间产生了额外消息")
    stations(step, key, expires)
    step("advance", "flushed", seconds=3600)
    stations(step, key, expires, expired=True)
    pc(step, key, argv)
    check(not step("runtime-status")["stations"], "到期后仍启动了计算进程")


def permission(step, allowed):
    tiers = ["task"] if allowed else []
    data = panel(step, "/ws01/compute/tiers", dict(tiers=tiers))
    check(data["set"] == tiers and data["effective"] == tiers, data)


def submit(step, key, argv, expires):
    stations(step, key, expires, expired=True)
    pc(step, key, argv)
    renewed = compute(step, "renew", slot=2, days=0)
    check(renewed["slot"] == 2 and renewed["expires"] is None, renewed)
    stations(step, key, None)
    permission(step, False)
    status = output(step, key, "pc-status", 2, *SECOND[1:], "status", "--json")
    check(status["online"] and not status.get("effective"), status)
    pc(step, key, argv)
    check(not step("runtime-status")["stations"], "撤权后仍启动了计算进程")
    permission(step, True)
    start = pc(step, key, argv, "submitted")
    job = start["job"]
    check(job and start["slot"] == 2 and start["requests"] == ["put", "put", "run"], start)
    check(not pc(step, key, ["pc", "jobs"], "jobs")["jobs"], "一号站收到其他站的任务")
    record, = pc(step, key, [*SECOND, "jobs"], "jobs")["jobs"]
    check(record["id"] == job and record["task"] == "ZIP打包", record)

    # New requests use station 1. The original job still belongs to station 2.
    changed = compute(step, "stations", mode="single")
    check(changed["mode"] == "single" and step("status")["slot"] == 1, changed)
    wait = ["pc", "wait", job]
    permission(step, False)
    pc(step, key, wait)
    permission(step, True)
    pc(step, key, [*SECOND, "wait", job])
    done = pc(step, key, wait, "completed")
    check(done["slot"] == 2 and done["job"] == job and done["state"] == "done"
          and done["requests"][-1] == "get" and set(done["requests"][:-1]) == {"wait"}, done)
    permission(step, False)
    return done


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="policy-", dir=work) as tmp:
        root = Path(tmp)
        lab, store = Lab(binary, root), root / "state"
        with lab.session(NORMAL, store) as step:
            key, argv, expires = prepare(step)
            expire(step, key, argv, expires)
        print("1. 清空二号站备注，续期一天。管理端与助手显示同一到期时间，过期后未启动计算。")
        with lab.session(NORMAL, store) as step:
            done = submit(step, key, argv, expires)
        print("2. 重启后恢复长期有效。撤权期间不能提交或收取任务，恢复后按原编号从二号站取回 ZIP。")
        with lab.session(NORMAL, store) as step:
            pending, = step("assistant-status", mode="collect")["items"]
            check(pending["has_result"] and all(pending[k] == v for k, v in key.items()), pending)
            check(not step("runtime-status")["stations"], "重放时重新启动了算力站")
            offer = answer(step, (key, done, argv))
            name = offer["file"]["name"]
            denied(step, "other", OTHER, name)
            claim_zip(step, offer, done)
        with lab.session(NORMAL, store) as step:
            idle(step)
            denied(step, "repeat", PEER, name)
            check(step("status")["slot"] == 1, "临时指定二号站改变了默认选择")
        print("3. 算力权限关闭时，用已取回的成果回复原私聊。逐项核对 ZIP，重启后不能重复领取。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-policy-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
