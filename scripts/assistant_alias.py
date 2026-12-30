"""Check two named assistants sharing a private contact and one workspace."""

import base64
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_pc import answer, pc
from assistant_vm import TASKS
from bootstrap import check, reply_notice
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL, message
from native_targets import CONTENT, DIGEST, FILES, claim_zip
from orca_targets import GROUP, target


CONFIG = dict(worktree="name:全局", defaultTarget="Writer", outAuto=False, targets={
    "Writer": dict(environment="ws01", agent="claude", worktree="branch:写作"),
    "Analyst": dict(environment="ws01", agent="codex"),
})


def directories(step):
    target(step, "ext-Writer", "branch:写作", "target")
    target(step, "ext-Analyst", "name:全局", "worktree")
    target(step, GROUP, "name:全局", "worktree")
    step("assistant-status", "error", mode="target", id="ext-codex")


def command(step, mid, text, alias):
    reply = message(step, mid, PEER, "reply", text=text)
    check(reply["to"] == PEER and reply["agent"] == alias and reply["thread"] == "ext-" + alias, reply)
    if text == "/列表":
        check("* " + alias + "：" in reply["text"] and len(reply["text"].splitlines()) == 2
              and all(name + "：" in reply["text"] for name in CONFIG["targets"]), reply)
    reply_notice(step, PEER, reply["text"], wrong="项目组(3)" if mid == "restored" else None)
    return reply["text"]


def submit(step, alias, choice, files, caption):
    thread = "ext-" + alias
    paths = []
    for i, (name, content) in enumerate(files.items()):
        attachment = dict(name=name, data=base64.b64encode(content).decode("ascii"))
        receipt = message(step, f"{alias}-{i}", PEER, "buffer", attachment=attachment)
        check(receipt["agent"] == alias and receipt["thread"] == thread and receipt["inbound"]["name"] == name, receipt)
        paths.append("data/transfer/in/" + name)
    message(step, alias + "-caption", PEER, "buffer", text=caption)
    turn, = step("advance", "flushed", seconds=4)["items"]
    prefix = "@" if choice["agent"] == "claude" else ""
    check(turn["action"] == "forward" and turn["peer"] == PEER and turn["position"] == 1
          and turn["work"] == "ws01" and turn["comm"] == "ws02" and turn["agent"] == alias
          and turn["thread"] == thread and turn["uploaded"] == turn["attachments"] == len(files)
          and turn["body"] == " ".join([caption] + [prefix + path for path in paths]), turn)
    sent = step("assistant", id=turn["id"], assistant={})
    check(sent["next"] == "wait" and sent["steps"].count("send") == 1 and sent["can_compute"]
          and sent["choice"] == choice and sent["id"] == turn["id"] and sent["thread"] == thread
          and sent["handle"] and turn["session"], sent)
    note = step("dispatch-peek", "notice")
    check(note["request"] == sent["id"] and note["kind"] == "ack" and note["to"] == PEER
          and note["parts"][0].startswith(f"[{alias}]"), note)
    step("ack", id=note["id"])
    return {k: sent[k] for k in ("id", "handle", "thread")}, paths, turn["session"]


def pending(step, requests, computed):
    items = step("assistant-status", mode="collect")["items"]
    check(len(items) == len(requests) and {row["agent"] for row in items} == set(requests), items)
    for row in items:
        key = requests[row["agent"]]
        check(all(row[k] == v for k, v in key.items()) and row["position"] == 1 and row["next"] == "wait"
              and row["has_result"] is computed and row["can_compute"] is not computed, row)


def prepare(step):
    connection = dict(restart=True, environments=[], config=CONFIG)
    ready = step("bridge-tick", tick=dict(connection=connection))
    check(ready["state"] == "running" and not ready["why"], ready)
    directories(step)
    command(step, "default", "/列表", "Writer")
    check("没有这个命令：/切换。" in command(step, "unknown", "/切换 Analyst", "Writer"), "识别了未知指令")
    check("没有" in command(step, "strength", "/模型 Luna ultra", "Writer"), "Claude 接受了错误的强度")
    writer, inputs, first = submit(step, "Writer", dict(agent="claude"), {"核对.txt": CONTENT}, "核对附件")
    check("正在处理" in command(step, "busy", "/模型 Luna high", "Writer"), "忙碌时更换了模型")
    command(step, "switch", "/新 analyst", "Analyst")
    change = command(step, "model", "/模型 Luna ultra", "Analyst")
    check("codex -m luna -c model_reasoning_effort=ultra" in change, change)
    choice = dict(agent="codex", model="luna", effort="ultra")
    analyst, paths, second = submit(step, "Analyst", choice, FILES, "打包附件")
    check(first != second and all(writer[k] != analyst[k] for k in writer), (writer, analyst))
    pending(step, {"Writer": writer, "Analyst": analyst}, False)
    tasks = step("assistant-pc", "pc-tasks", id=analyst["id"],
                 pc=dict(handle=analyst["handle"], thread=analyst["thread"], argv=["pc", "tasks"]))
    check(tasks["work"] == "ws01" and tasks["slot"] == 1 and tasks["exit_code"] == 0
          and len(tasks["tasks"]) == 34 and set(tasks["tasks"]) == TASKS
          and all(task in tasks["stdout"] for task in TASKS), tasks)
    verify = ["pc", "run", "文件校验", *inputs, DIGEST]
    pack = ["pc", "run", "ZIP打包", *paths]
    pc(step, dict(writer, handle=analyst["handle"]), verify)
    pc(step, dict(analyst, thread=writer["thread"]), pack)
    pc(step, writer, ["pc", "run", "文件校验", paths[0], DIGEST])
    step("file-unlink")
    pc(step, writer, verify)
    pc(step, analyst, pack)
    step("file-link")
    check(not step("runtime-status")["stations"], "未授权的请求启动了算力站")
    hashed = pc(step, writer, verify, "completed")
    packed = pc(step, analyst, pack, "completed")
    check(hashed["slot"] == 1 and hashed["task"] == "文件校验"
          and hashed["requests"][:2] == ["put", "run"] and DIGEST in hashed["result"], hashed)
    check(packed["slot"] == 1 and packed["task"] == "ZIP打包" and packed["job"] != hashed["job"]
          and packed["requests"][:3] == ["put", "put", "run"] and packed["requests"][-1] == "get", packed)
    live = step("runtime-status")
    check(live["assistant"]["stats"]["submissions"] == 2 and live["files"]["results"] == 1, live)
    return (writer, hashed, verify), (analyst, packed, pack)


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="alias-", dir=root) as tmp:
        lab = Lab(binary, Path(tmp))
        store = Path(tmp) / "state"
        with lab.session(NORMAL, store) as step:
            writer, analyst = prepare(step)
        print("1. 首个私聊默认由 Writer 校验文件，切到 Analyst 后打包。已核对模型、工作目录和回合权限。")
        with lab.session(NORMAL, store) as step:
            directories(step)
            command(step, "restored", "/列表", "Analyst")
            pending(step, {"Writer": writer[0], "Analyst": analyst[0]}, True)
            checksum = answer(step, writer)
            check("file" not in checksum and checksum["parts"][0].startswith("[Writer]"), checksum)
            offer = answer(step, analyst)
            check(offer["parts"][0].startswith("[Analyst]") and offer["downloaded"], offer)
            claim_zip(step, offer, analyst[1])
            step("dispatch-peek", "error")
            live, status = step("runtime-status"), step("status")
            stats = live["assistant"]["stats"]
            check(stats["submissions"] == 0 and stats["recovered"] == 2 and not live["stations"]
                  and not status["pending"] and not status["notices"], (live, status))
        print("2. 重启后保留了选中的 Analyst。原私聊收到两条独立答复，领取的 ZIP 逐文件核对通过。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-alias-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
