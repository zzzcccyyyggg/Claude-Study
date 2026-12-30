"""Resume both directions of a single offline ZIP request after a verified block."""

import base64
import hashlib
import io
import os
from pathlib import Path
import random
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from bootstrap import check, reply_notice
from chunks import BLOCK, MIB, NAME, PEER, station, upload
from demo import build
from host_files import message
from integrated_route import GROUP, tick
from results import delivery, sample
from resume import download_trace


def handoff(step, content):
    route = step("status")
    check(route["linked"] and route["files"] and route["slot"] == 1 and not route["pending"], route)
    inbound = upload(step, content)["inbound"]
    check(inbound["name"] == NAME and inbound["attempts"] == 1, inbound)
    message(step, "caption", PEER, "buffer", text="@codex 请把合成文本打包")
    task, = step("advance", "flushed", seconds=4)["items"]
    check(task["action"] == "forward" and task["peer"] == PEER and task["agent"] == "codex"
          and task["comm"] == route["comm"] and task["work"] == route["work"]
          and task["uploaded"] == task["attachments"] == 1 and task["body"].endswith("/" + NAME), task)
    sent, = tick(step)["assistants"]
    check(sent["id"] == task["id"] and sent["next"] == "wait" and sent["can_compute"]
          and sent["steps"].count("send") == 1, sent)
    note = step("dispatch-peek", "notice")
    check(note["kind"] == "ack" and note["to"] == PEER and note["request"] == task["id"], note)
    step("ack", id=note["id"])
    return {key: sent[key] for key in ("id", "thread", "handle")}


def upload_twice(step, key, size):
    request = dict(id=key["id"], task="ZIP打包")
    blocks = (size + BLOCK - 1) // BLOCK
    stop = step("compute", "interrupted", mode="interrupt-upload", **request)
    saved = stop["upload"]
    check(saved["file"] == 1 and saved["reused_blocks"] == 0 and saved["saved_blocks"] == 1
          and saved["saved_bytes"] == min(size, BLOCK) and not stop.get("job") and "result" not in stop, stop)
    first = stop["trace"]
    check(first == stop["requests"] == ["put"] + ["xfer.pc"] * blocks + ["chunk"], first)
    check(not step("jobs")["jobs"], "上传中断后不应已有站端任务")
    live = step("runtime-status")
    worker, = live["stations"]
    check(worker["process"] and worker["connected"] and not worker["outstanding"]
          and live["assistant"]["stats"]["submissions"] == 1 and not live["files"]["results"], live)
    pending, = step("assistant-status", mode="collect")["items"]
    check(pending["id"] == key["id"] and pending["thread"] == key["thread"]
          and pending["next"] == "resume-upload" and pending["station_retained"]
          and pending["task"] == request["task"] and pending["slot"] == 1 and pending["upload"] == saved
          and not pending["can_compute"] and not pending["has_result"], pending)
    step("compute", "error", id=key["id"], mode="background", task="自检")
    check(not tick(step, collect=[dict(key, use_result=True)])["assistants"], "上传未完成就取到了结果")
    step("dispatch-peek", "error")

    submitted = step("compute", "submitted", mode="background", **request)
    jid = submitted["job"]
    check(jid and jid != key["id"] and submitted["id"] == key["id"]
          and submitted["slot"] == 1 and submitted["upload"]["reused_blocks"] == 1, submitted)
    resumed = submitted["trace"]
    lanes = resumed.count("xfer.pc")
    # A station may keep the original lane count or reduce it to the
    # remaining blocks. A fully staged file still needs one lane to commit.
    check(lanes in (blocks, max(1, blocks - 1)), resumed)
    expected = ["put"] + ["xfer.pc"] * lanes + ["chunk"] * (blocks - 1) + ["commit", "run"]
    check(resumed == submitted["requests"] == expected, resumed)
    step("compute", "error", mode="background", **request)
    return jid, first, resumed, saved, submitted["upload"]["reused_blocks"]


def download_twice(step, key, jid, lanes):
    partial = step("wait", "interrupted", id=jid, mode="interrupt-download")
    first = download_trace(partial, lanes, True)
    check(partial["id"] == key["id"] and partial["job"] == jid and partial["receiver_process"]
          and partial["saved_blocks"] == 1 and 0 < partial["saved_bytes"] <= BLOCK, partial)
    item, = step("jobs")["jobs"]
    check(item["id"] == jid and item["state"] == "done" and item["task"] == "ZIP打包", item)
    early = message(step, "early", PEER, "reply", text=f"/取 packed-{jid}.zip")
    reply_notice(step, PEER, early["text"])
    check("attachment" not in early and "receipt" not in early, "部分数据被当作完整结果交付")
    result = step("wait", "completed", id=jid)
    resumed = download_trace(result, lanes, False)
    check(result["id"] == key["id"] and result["job"] == jid and result["state"] == "done"
          and result["receiver_process"] and result["resumed_blocks"] == 1, result)
    step("wait", "error", id=jid)
    check(step("jobs")["jobs"] == [item], "续传改变了唯一的站端任务")
    live = step("runtime-status")
    check(live["files"]["results"] == 1 and not live["stations"][0]["outstanding"]
          and live["assistant"]["stats"]["submissions"] == 1, live)
    done, = tick(step, ms=3000, collect=[dict(key, use_result=True)])["assistants"]
    check(all(done[k] == v for k, v in key.items()) and done["next"] == "completed"
          and done["steps"] == ["wait", "after"], done)
    return result, first, resumed, partial["saved_bytes"]


def receive(step, result, content):
    filename = f"packed-{result['job']}.zip"
    cmd = "/取 " + filename
    offer = step("dispatch-peek", "outbox")
    check(offer["to"] == PEER and offer["request"] == result["id"] and offer["downloaded"]
          and offer["file"]["status"] == "offered" and offer["file"]["name"] == filename
          and result["result"] in "".join(offer["parts"]) and "attachment" not in offer, offer)
    step("ack", id=offer["id"])
    group = message(step, "group", GROUP, "reply", sender="张三", text="@助手 " + cmd)
    reply_notice(step, "项目组", group["text"])
    check("attachment" not in group and "receipt" not in group, "群聊领取了私聊成果")
    claim = message(step, "claim", PEER, "reply", text=cmd)
    check(claim["to"] == PEER and claim["file"]["status"] == "queued"
          and claim["attachment"]["name"] == filename, "原收件人未获得正确成果")
    data = base64.b64decode(claim["attachment"]["data"], validate=True)
    check(len(data) == offer["file"]["size"] and str(len(data)) in result["result"], "成果大小不一致")
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        check(archive.namelist() == [NAME] and archive.getinfo(NAME).file_size == len(content)
              and archive.read(NAME) == content, "解压内容与合成入件不一致")
    receipt = claim["receipt"]
    check(delivery(step, receipt, PEER, "ack")["id"] == receipt, "文件确认失败")
    delivery(step, receipt, PEER, "error")
    duplicate = message(step, "again", PEER, "reply", text=cmd)
    reply_notice(step, PEER, duplicate["text"])
    check("attachment" not in duplicate and "receipt" not in duplicate, "同一份结果被重复领取")
    final = step("status")
    check(not final["pending"] and not final["notices"], final)
    return data


def run_case(step, content, lanes):
    key = handoff(step, content)
    jid, put, retry, saved, reused = upload_twice(step, key, len(content))
    result, get, finish, partial_bytes = download_twice(step, key, jid, lanes)
    data = receive(step, result, content)
    check(len(data) > 256 * 1024 and (len(data) + BLOCK - 1) // BLOCK == lanes, "ZIP 分块数不符")
    check(partial_bytes in {min(BLOCK, len(data)), len(data) - (lanes - 1) * BLOCK}, "下载保存长度不符")
    print(f"{len(content)} 字节入件，上传保留 {saved['saved_bytes']} 字节，ZIP 解压后逐字节一致。")
    for label, trace in (("上传中断", put), ("补传提交", retry), ("下载中断", get), ("续收校验", finish)):
        print("  " + label + "  " + " → ".join(trace))
    return dict(events=step.count, input_bytes=len(content), input_sha256=hashlib.sha256(content).hexdigest(),
                zip_bytes=len(data), zip_sha256=hashlib.sha256(data).hexdigest(), zip_verified=True,
                upload_first=put, upload_resume=retry, download_first=get, download_resume=finish,
                saved_blocks=saved["saved_blocks"], saved_bytes=saved["saved_bytes"], reused_blocks=reused,
                download_saved_bytes=partial_bytes, resumed_blocks=result["resumed_blocks"],
                receiver_process=result["receiver_process"], runs=(put + retry).count("run"), pending=0)


def exercise(exe, root):
    # Distinct, reproducible blocks keep the large ZIP above the 8 MiB boundary.
    letters = bytes(97 + n % 26 for n in range(256))
    large = random.Random(7215).randbytes(17 * MIB).translate(letters)
    cases = []
    for content, lanes in ((large, 2), (sample(), 1)):
        with station(exe, root) as step:
            cases.append(run_case(step, content, lanes))
    return dict(events=sum(item["events"] for item in cases), processes=len(cases), cases=cases)


def main():
    with tempfile.TemporaryDirectory(prefix="offline-upload-resume-") as tmp:
        root = Path(tmp).resolve()
        exe = root / ("station.exe" if os.name == "nt" else "station")
        build(exe)
        result = exercise(exe, root)
    print(f"通过 {result['processes']} 个会话的 {result['events']} 次交互。每个请求只执行一次打包，临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
