"""Verify two assistant requests, two local stations and one authorized chat."""

import base64
import hashlib
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from bootstrap import check, reply_notice
from chunks import PEER, station
from demo import build
from host_files import message
from integrated_route import GROUP
from results import delivery


def submit_message(step, agent, files, caption):
    paths = []
    for index, (name, data) in enumerate(files.items()):
        attachment = dict(name=name, data=base64.b64encode(data).decode("ascii"))
        receipt = message(step, f"{agent}-{index}", PEER, "buffer", attachment=attachment)["inbound"]
        check(receipt["name"] == name and receipt["attempts"] == 1, receipt)
        paths.append("data/transfer/in/" + receipt["name"])
    message(step, agent + "-caption", PEER, "buffer", text=f"@{agent} {caption}")
    task, = step("advance", "flushed", seconds=4)["items"]
    prefix = "@" if agent == "claude" else ""
    check(task["action"] == "forward" and task["position"] == 1 and task["peer"] == PEER
          and task["work"] == "ws01" and task["comm"] == "ws02" and task["agent"] == agent
          and task["uploaded"] == task["attachments"] == len(paths)
          and task["body"] == " ".join([caption] + [prefix + name for name in paths]), task)
    sent = step("assistant", id=task["id"], assistant={})
    check(sent["next"] == "wait" and sent["steps"].count("send") == 1 and sent["can_compute"]
          and sent["id"] == task["id"] and sent["thread"] == task["thread"] and sent["handle"], sent)
    notice = step("dispatch-peek", "notice")
    check(notice["request"] == task["id"] and notice["kind"] == "ack" and notice["to"] == PEER, notice)
    step("ack", id=notice["id"])
    return {key: sent[key] for key in ("id", "handle", "thread")}, paths


def pc(step, key, argv, action="error"):
    out = step("assistant-pc", action, id=key["id"],
               pc=dict(handle=key["handle"], thread=key["thread"], argv=argv))
    if action == "error":
        check(not {"attachment", "job", "result", "requests", "receipt"}.intersection(out), out)
    elif action == "jobs":
        check(out["work"] == "ws01" and isinstance(out["jobs"], list), out)
    else:
        check(out["id"] == key["id"] and out["work"] == "ws01", out)
    return out


def unpacked_path(receipt, files, size):
    folder = receipt["path"]
    check(receipt["exit_code"] == 0 and folder == "成果/unpacked-" + receipt["job"]
          and receipt["files"] == files and receipt["size"] == size
          and f"目录：{folder}\n文件：{files} 个，" in receipt["stdout"], receipt)
    return folder + "/"


def compute(step, files, name, content):
    route = step("status")
    check(route["linked"] and route["files"] and route["slot"] == 1 and not route["pending"], route)
    pack, paths = submit_message(step, "codex", files, "请把这两份附件打包")
    verify, inputs = submit_message(step, "claude", {name: content}, "请核对这一份附件的校验值")
    check(all(pack[k] != verify[k] for k in pack), (pack, verify))
    archive = ["pc", "--站", "2", "run", "ZIP打包", *paths, "--bg"]
    digest = hashlib.sha256(content).hexdigest()
    checksum = ["pc", "run", "文件校验", *inputs, digest]
    jobs = ["pc", "--站", "2", "jobs"]
    pc(step, pack, jobs)
    pc(step, pack, archive)  # Single-station mode still selects station 1.
    check(step("station-mode", mode="multi")["slot"] == 1, route)
    pc(step, pack, ["pc", "--站", "3", *archive[3:]])
    pc(step, dict(pack, handle=verify["handle"]), archive)
    pc(step, dict(pack, thread=verify["thread"]), archive)
    pc(step, pack, [*archive[:5], *reversed(paths), "--bg"])
    pc(step, verify, ["pc", "run", "文件校验", paths[0], digest])
    check(not step("runtime-status")["stations"], "被拒绝的请求启动了算力站")

    start = pc(step, pack, archive, "submitted")
    job = start["job"]
    check(job and job != pack["id"] and start["slot"] == 2 and start["task"] == "ZIP打包"
          and start["requests"] == ["put", "put", "run"] and "result" not in start, start)
    default = pc(step, pack, ["pc", "jobs"], "jobs")
    check(default["slot"] == 1, default)
    for empty in (default, pc(step, verify, jobs, "jobs")):
        check(not empty["jobs"] and empty["stdout"] == "还没有任务" and empty["exit_code"] == 0, empty)
    current = pc(step, pack, jobs, "jobs")
    check(current["slot"] == 2 and [item["id"] for item in current["jobs"]] == [job]
          and current["exit_code"] == 0 and current["stdout"].startswith(job + "  ZIP打包  "), current)
    wait = ["pc", "--站", "1", "wait", job]
    pc(step, pack, archive)
    pc(step, pack, ["pc", "--站", "3", "wait", job])
    pc(step, verify, wait)
    pc(step, verify, ["pc", "cancel", job])
    pc(step, pack, ["pc", "wait", pack["id"]])
    step("file-unlink")
    pc(step, pack, jobs)
    pc(step, pack, wait)
    pc(step, verify, checksum)
    check(not step("jobs", slot=2)["jobs"], "撤权后仍能查看附件任务")
    step("file-link")
    packed = pc(step, pack, wait, "completed")
    trace = packed["requests"]
    check(packed["job"] == job and packed["state"] == "done" and packed["slot"] == 2
          and len(trace) > 1 and trace[-1] == "get" and set(trace[:-1]) == {"wait"}, packed)
    pc(step, pack, wait)
    pc(step, pack, ["pc", "cancel", job])

    check(packed["exit_code"] == 0 and packed["path"] == f"成果/packed-{job}.zip"
          and packed["size"] > 0 and f'ZIP：{packed["path"]}\n大小：' in packed["stdout"], packed)
    history = pc(step, pack, jobs, "jobs")
    check(history["stdout"] == job + "  ZIP打包  已完成  ZIP打包完成", history)
    finished, = history["jobs"]
    check(finished["state"] == "done" and finished["id"] == job, finished)
    hashed = pc(step, verify, checksum, "completed")
    trace = hashed["requests"]
    check(hashed["slot"] == 1 and hashed["task"] == "文件校验" and hashed["job"]
          and trace[:2] == ["put", "run"] and all(x == "wait" for x in trace[2:])
          and hashed["exit_code"] == 0 and hashed["sha256"] == digest and hashed["size"] == len(content)
          and hashed["stdout"].endswith(f"SHA-256：{digest}\n大小：{len(content)} 字节")
          and hashed["result"] == f"{name} 共 {len(content)} 字节，SHA-256 为 {digest}", hashed)
    pc(step, verify, checksum)
    for result in (packed, hashed):
        record, = step("jobs", slot=result["slot"])["jobs"]
        check(record["id"] == result["job"] and record["state"] == "done", record)
    live = step("runtime-status")
    check(sorted(s["slot"] for s in live["stations"]) == [1, 2]
          and all(s["process"] and not s["outstanding"] for s in live["stations"])
          and live["assistant"]["stats"]["submissions"] == 2 and live["files"]["results"] == 1, live)
    return (pack, packed, archive), (verify, hashed, checksum)


def answer(step, request):
    key, result, argv = request
    pc(step, key, argv)
    done = step("assistant", id=key["id"], assistant=dict(use_result=True))
    check(done["next"] == "completed" and done["steps"] == ["wait", "after"]
          and all(done[k] == v for k, v in key.items()), done)
    step("advance", "flushed", seconds=3)
    item = step("dispatch-peek", "outbox")
    check(item["request"] == key["id"] and item["to"] == PEER and "attachment" not in item
          and result["result"] in "".join(item["parts"]), item)
    step("ack", id=item["id"])
    return item


def exercise(binary, root):
    files = {"摘要.txt": "本地合成的说明。\n".encode(), "明细.csv": b"name,count\nitem,42\n"}
    store = root / "state"
    expected = set(root.iterdir()) | {store}
    with station(binary, root, store) as step:
        archive, checksum = compute(step, files, "核对.txt", b"One separate request.\n")
        count = step.count
    check(set(root.iterdir()) == expected, "首轮结束后仍有临时文件")
    print("1. 同一私聊发给两个助手。二号站后台打包两份附件，一号站校验另一份附件。错配请求和撤权期间的请求均被拒绝。")

    with station(binary, root, store) as step:
        waiting = step("assistant-status", mode="collect")["items"]
        check(len(waiting) == 2 and all(x["has_result"] and not x["can_compute"] for x in waiting), waiting)
        offer = answer(step, archive)
        name = f"packed-{archive[1]['job']}.zip"
        check(offer["downloaded"] and offer["file"]["status"] == "offered" and offer["file"]["name"] == name, offer)
        cmd = "/取 " + name
        other = message(step, "group", GROUP, "reply", sender="张三", text="@助手 " + cmd)
        check("attachment" not in other and "receipt" not in other, "群聊取走了私聊附件")
        reply_notice(step, "项目组", other["text"])
        claim = message(step, "claim", PEER, "reply", text=cmd)
        check(claim["to"] == PEER and claim["attachment"]["name"] == name, "领取对象或文件名错误")
        package = base64.b64decode(claim["attachment"]["data"], validate=True)
        check(len(package) == offer["file"]["size"], "文件长度不符")
        with zipfile.ZipFile(io.BytesIO(package)) as z:
            check(sorted(z.namelist()) == sorted(files) and all(z.read(k) == v for k, v in files.items()),
                  "压缩包内的文件与两个原始附件不一致")
        receipt = claim["receipt"]
        wrong = delivery(step, receipt, "其他会话", "unconfirmed")
        check(wrong["state"]["reason"] == "wrong-chat", wrong)
        delivery(step, receipt, PEER, "ack")
        check("file" not in answer(step, checksum), "文件校验答复不应带出件")
        live = step("runtime-status")
        stats = live["assistant"]["stats"]
        check(not live["stations"] and stats["submissions"] == 0 and stats["recovered"] == 2, live)
        count += step.count
    check(set(root.iterdir()) == expected, "收取结果后仍有临时文件")
    print("2. 重启后沿用两个回执。原私聊领取的 ZIP 已逐文件核对，群聊和其他会话都不能代领。")

    with station(binary, root, store) as step:
        delivery(step, receipt, PEER, "error")
        repeated = message(step, "repeated", PEER, "reply", text=cmd)
        check("attachment" not in repeated and "receipt" not in repeated, "重复领取了压缩包")
        reply_notice(step, PEER, repeated["text"])
        pc(step, archive[0], ["pc", "wait", archive[1]["job"]])
        pc(step, checksum[0], checksum[2])
        step("dispatch-peek", "error")
        live, status = step("runtime-status"), step("status")
        check(not live["stations"] and "assistant" not in live and not status["pending"]
              and not status["notices"] and status["slot"] == 1, (live, status))
        count += step.count
    check(set(root.iterdir()) == expected, "末轮退出后仍有临时文件")
    print("3. 再次启动未触发补算、重复领取或重发，当前站点仍为一号。")
    return count, 3


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-pc-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
