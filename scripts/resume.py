"""Interrupt an offline ZIP download after one verified block and resume the same job."""

import argparse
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
from results import delivery, sample


def download_trace(row, lanes, interrupted):
    trace = row["requests"]
    check(trace.count("get") == 1, trace)
    start = trace.index("get")
    requests = trace[start + 1:]
    check(all(op == "wait" for op in trace[:start]), trace)
    wants = requests.count("want")
    if interrupted:
        # Either worker can finish the first verified block. The second
        # request may have started when the synthetic disconnect arrives.
        check(1 <= wants <= lanes, trace)
    else:
        check(wants == lanes - 1, trace)
    expected = ["xfer.pc"] * lanes + ["want"] * wants
    if not interrupted:
        expected.append("sum")
    check(requests == expected, trace)
    return trace


def run_case(step, content, lanes):
    route = step("status")
    check(route["files"] and route["linked"] and route["slot"] == 1, route)
    received = upload(step, content)["inbound"]
    check(received["name"] == NAME and received["attempts"] == 1, received)
    message(step, "caption", PEER, "buffer", text="@codex 请把这个合成文件打包")
    turn, = step("advance", "flushed", seconds=4)["items"]
    check(turn["action"] == "forward" and turn["agent"] == "codex" and turn["peer"] == PEER
          and turn["comm"] == route["comm"] and turn["work"] == route["work"]
          and turn["attachments"] == turn["uploaded"] == 1 and turn["body"].endswith("/" + NAME), turn)
    rid = turn["id"]
    sent = step("assistant", id=rid, assistant={})
    check(sent["next"] == "wait" and sent["can_compute"], sent)
    note = step("dispatch-peek", "notice")
    check(note["kind"] == "ack" and note["request"] == rid and note["to"] == PEER, note)
    step("ack", id=note["id"])

    request = dict(id=rid, mode="background", task="ZIP打包")
    submitted = step("compute", "submitted", **request)
    jid = submitted["job"]
    count = (len(content) + BLOCK - 1) // BLOCK
    trace = ["put"] + ["xfer.pc"] * count + ["chunk"] * count + ["commit", "run"]
    check(jid and jid != rid and submitted["requests"] == trace and submitted["slot"] == 1, submitted)
    name = f"packed-{jid}.zip"
    cmd = "/取 " + name

    partial = step("wait", "interrupted", id=jid, mode="interrupt-download")
    check(partial["job"] == jid and partial["id"] == rid and partial["receiver_process"] is True
          and partial["saved_blocks"] == 1 and type(partial["saved_bytes"]) is int
          and 0 < partial["saved_bytes"] <= BLOCK and "attachment" not in partial, partial)
    first = download_trace(partial, lanes, True)
    live = step("runtime-status")
    check(live["stations"][0]["process"] and live["stations"][0]["outstanding"]
          and live["files"]["results"] == 0 and live["assistant"]["stats"]["submissions"] == 1, live)
    job, = step("jobs")["jobs"]
    check(job["id"] == jid and job["task"] == request["task"] and job["state"] == "done", job)
    step("compute", "error", **request)
    step("assistant", "error", id=rid, assistant=dict(use_result=True))
    early = message(step, "early", PEER, "reply", text=cmd)
    reply_notice(step, PEER, early["text"])
    check("attachment" not in early and "receipt" not in early, "未通过整文件校验时已提供下载")
    step("dispatch-peek", "error")

    final = step("wait", "completed", id=jid)
    check(final["job"] == jid and final["id"] == rid and final["receiver_process"] is True
          and final["resumed_blocks"] == 1 and final["state"] == "done" and final["slot"] == 1, final)
    last = download_trace(final, lanes, False)
    step("wait", "error", id=jid)
    live = step("runtime-status")
    check(live["files"]["results"] == 1 and not live["stations"][0]["outstanding"]
          and live["assistant"]["stats"]["submissions"] == 1, live)
    check(step("jobs")["jobs"] == [job], "续传创建或改变了原任务")
    done = step("assistant", id=rid, assistant=dict(use_result=True))
    check(done["next"] == "completed" and done["handle"] == sent["handle"], done)
    step("advance", "flushed", seconds=3)
    offer = step("dispatch-peek", "outbox")
    check(offer["request"] == rid and offer["downloaded"] and offer["to"] == PEER
          and offer["file"]["status"] == "offered" and offer["file"]["name"] == name
          and "attachment" not in offer and final["result"] in "".join(offer["parts"]), offer)
    step("ack", id=offer["id"])

    refused = message(step, "group", "项目组(3)", "reply", sender="张三", text="@助手 " + cmd)
    reply_notice(step, "项目组", refused["text"])
    check("attachment" not in refused and "receipt" not in refused, "群聊取得私聊成果")
    claim = message(step, "claim", PEER, "reply", text=cmd)
    check(claim["to"] == PEER and claim["file"]["status"] == "queued"
          and claim["attachment"]["name"] == name, "原收件人没有领取到 ZIP")
    archive = base64.b64decode(claim["attachment"]["data"], validate=True)
    size = len(archive)
    check((lanes - 1) * BLOCK < size <= lanes * BLOCK and size > 256 * 1024
          and offer["file"]["size"] == size and str(size) in final["result"], "ZIP 大小与任务记录不符")
    check(partial["saved_bytes"] in {min(BLOCK, size), size - (lanes - 1) * BLOCK},
          "中断点的字节数与任一完整块都不匹配")
    with zipfile.ZipFile(io.BytesIO(archive)) as z:
        check(z.namelist() == [NAME] and z.getinfo(NAME).file_size == len(content)
              and z.read(NAME) == content, "ZIP 内文本与原始字节不一致")
    receipt = claim["receipt"]
    rejected = delivery(step, receipt, "其他会话", "unconfirmed")
    check(rejected["state"]["reason"] == "wrong-chat", rejected)
    check(delivery(step, receipt, PEER, "ack")["id"] == receipt, "原收件人确认失败")
    delivery(step, receipt, PEER, "error")
    again = message(step, "again", PEER, "reply", text=cmd)
    reply_notice(step, PEER, again["text"])
    check("attachment" not in again and "receipt" not in again, "同一份 ZIP 被重复领取")
    check(not step("status")["pending"], "领取后仍有待发项")
    print(f"合成入件 {len(content)} 字节，打包得到 {size} 字节，已逐字节核对解压结果。")
    print("  上传  " + " → ".join(trace))
    print("  中断  " + " → ".join(first) + f"（保存 {partial['saved_bytes']} 字节）")
    print("  恢复  " + " → ".join(last) + "（沿用同一任务，未重新计算）")
    return dict(events=step.count, input_bytes=len(content), input_sha256=hashlib.sha256(content).hexdigest(),
                zip_bytes=size, zip_sha256=hashlib.sha256(archive).hexdigest(), zip_verified=True,
                upload=submitted["requests"], first=first, last=last, saved_blocks=partial["saved_blocks"],
                saved_bytes=partial["saved_bytes"], resumed_blocks=final["resumed_blocks"],
                receiver_process=final["receiver_process"], pending=0)


def exercise(binary, root, include_small=True):
    letters = bytes(97 + n % 26 for n in range(256))
    large = random.Random(7123).randbytes(20 * MIB).translate(letters)
    with station(binary, root) as step:
        cases = [run_case(step, large, 2)]
    if include_small:
        with station(binary, root) as step:
            cases.append(run_case(step, sample(), 1))
    return dict(events=sum(case["events"] for case in cases), processes=len(cases), cases=cases)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--large-only", action="store_true", help="仅验证两块 ZIP 的中断及恢复")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="offline-resume-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        result = exercise(binary, root, include_small=not args.large_only)
    print(f"通过 {result['events']} 次离线交互，拒绝提前领取、跨会话领取及重复确认，临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
