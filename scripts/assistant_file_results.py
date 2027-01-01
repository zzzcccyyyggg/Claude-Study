"""Trace file task completion messages from the station to each offline assistant."""

import base64
import hashlib
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_folder import SECOND, get_member, listing
from assistant_pc import answer, pc, submit_message, unpacked_path
from bootstrap import check, reply_notice
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL, message
from reattach import supervised
from results import delivery


DOCS = {"汇总.txt": "共两件。\n".encode(), "明细.csv": b"value\nA\nB\n"}
CHECK = {"单独核对.txt": "只校验本行。\n".encode()}


def terminal(step, key, result, task, legacy):
    job = result["job"]
    text = f"{job}  {task}  已完成" + ("" if legacy else "  " + task + "完成")
    check(result["slot"] == 2 and result["task"] == task and result["action"] == "completed"
          and result["exit_code"] == 0 and result["stdout"].splitlines().count(text) == 1,
          (task, result.get("stdout")))
    items = pc(step, key, [*SECOND, "jobs"], "jobs")
    check(items["stdout"] == text and items["jobs"] == [dict(id=job, task=task, state="done")],
          "任务清单显示了其他回合、丢失说明或改变结构字段")
    check(pc(step, key, ["pc", "jobs"], "jobs")["stdout"] == "还没有任务", "一号站出现二号站任务")


def prepare(step, legacy=False):
    bundle, paths = submit_message(step, "codex", DOCS, "请打包本回合两份附件")
    verify, checks = submit_message(step, "claude", CHECK, "校验另一份文件")
    step("station-mode", mode="multi")
    digest = hashlib.sha256(next(iter(CHECK.values()))).hexdigest()
    tasks = [(bundle, "ZIP打包", paths), (verify, "文件校验", [*checks, digest])]
    active = []
    for key, task, args in tasks:
        start = pc(step, key, [*SECOND, "run", task, *args, "--bg"], "submitted")
        check(start["slot"] == 2 and start["task"] == task and start["requests"].count("run") == 1,
              "固定任务提交不符")
        active.append((key, task, [*SECOND, "wait", start["job"]]))
    check(active[0][-1][-1] != active[1][-1][-1], "任务编号冲突")
    for i in (0, 1):
        pc(step, active[i][0], active[1-i][2])
    reboot = step("restart-workspace", "restarted")
    check(reboot["stations"] == 1 and reboot["jobs"] == 2, reboot)
    done = []
    for key, task, wait in active:
        result = pc(step, key, wait, "completed")
        check(result["job"] == wait[-1] and result["state"] == "done" and "run" not in result["requests"], "重启后重新提交了任务")
        terminal(step, key, result, task, legacy)
        done.append((key, result, wait))
    check(done[1][1]["sha256"] == digest and done[1][1]["size"] == len(next(iter(CHECK.values()))),
          "文件校验结果不符")
    visible = step("jobs", slot=2)["jobs"]
    check(len(visible) == 2 and {row["id"] for row in visible} == {x[1]["job"] for x in done}
          and all(set(row) == {"id", "task", "state"} for row in visible), "公共列表带出说明")
    return done


def receive(step, requests):
    check(not step("runtime-status")["stations"], "恢复文件任务时启动了站端")
    offer = answer(step, requests[0])
    name = "packed-" + requests[0][1]["job"] + ".zip"
    check(offer["file"]["name"] == name and offer["file"]["status"] == "offered", "打包回执不符")
    claim = message(step, "claim-packed", PEER, "reply", text="/取 " + name)
    check(claim["to"] == PEER and claim["attachment"]["name"] == name, "压缩包归属不符")
    raw = base64.b64decode(claim["attachment"]["data"], validate=True)
    with zipfile.ZipFile(io.BytesIO(raw)) as archive:
        check(sorted(archive.namelist()) == sorted(DOCS)
              and all(archive.read(k) == v for k, v in DOCS.items()), "压缩包内容不符")
    receipt = claim["receipt"]
    check(delivery(step, receipt, "其他会话", "unconfirmed")["state"]["reason"] == "wrong-chat",
          "其他会话确认了压缩包")
    delivery(step, receipt, PEER, "ack")
    check("file" not in answer(step, requests[1]), "校验结果附带了不相关文件")
    check(not step("runtime-status")["stations"], "领取结果时启动了站端")
    return raw, name, receipt


def no_repeat(step, name, receipt):
    delivery(step, receipt, PEER, "error")
    result = message(step, "again-packed", PEER, "reply", text="/取 " + name)
    check("attachment" not in result and "receipt" not in result, "已确认成果被重复领取")
    reply_notice(step, PEER, result["text"])
    check(not step("runtime-status")["stations"], "重复确认启动了站端")


def extract(step, raw, legacy=False):
    step("station-mode", mode="multi")
    connection = dict(environments=["ws01"], config=dict(outAuto=False))
    check(step("bridge-tick", tick=dict(connection=connection))["state"] == "running", "通信区未就绪")
    key, paths = submit_message(step, "claude", {"打包结果.zip": raw}, "解压并取回汇总")
    args = [*SECOND, "run", "ZIP解包", *paths]
    result = pc(step, key, args, "completed")
    terminal(step, key, result, "ZIP解包", legacy)
    folder = unpacked_path(result, len(DOCS), sum(map(len, DOCS.values())))
    check(listing(step, key, folder) == {k: len(v) for k, v in DOCS.items()}, "解包目录不完整")
    path = folder + "汇总.txt"
    return get_member(step, (key, result["job"], path, DOCS["汇总.txt"]), "data/transfer/out/新汇总.txt")


def collect(step, request):
    key, path, name, expected = request
    check(not step("runtime-status")["stations"], "读取已下载文件时重新启动了站端")
    pc(step, key, [*SECOND, "get", path])
    done = step("assistant", id=key["id"], assistant=dict(use_result=True))
    check(done["next"] == "completed" and done["handle"] == key["handle"], "解包结果丢失")
    step("advance", "flushed", seconds=3)
    offer = step("dispatch-peek", "outbox")
    check(offer["to"] == PEER and offer["request"] == key["id"] and offer["file"]["name"] == name
          and offer["file"]["status"] == "offered", "解包后取回文件的私聊不符")
    step("ack", id=offer["id"])
    item = message(step, "claim-result", PEER, "reply", text="/取 " + name)
    check(item["to"] == PEER and item["attachment"]["name"] == name
          and base64.b64decode(item["attachment"]["data"], validate=True) == expected, "下载的汇总不符")
    delivery(step, item["receipt"], PEER, "ack")
    step("dispatch-peek", "error")


def mismatch(step, legacy=False):
    key, paths = submit_message(step, "codex", CHECK, "对照这份文件的指定摘要")
    args = ["pc", "run", "文件校验", *paths, "0" * 64]
    result = pc(step, key, args, "failed")
    digest = hashlib.sha256(next(iter(CHECK.values()))).hexdigest()
    detail = "SHA-256 与指定值不一致" if legacy else "SHA-256 不一致，实际 SHA-256：" + digest
    expected = result["job"] + "  文件校验  失败  " + detail
    check(result["exit_code"] == 1 and result["slot"] == 1 and result["state"] == "failed"
          and result["stdout"].splitlines()[-1] == expected and result["requests"].count("run") == 1
          and not {"path", "size", "sha256", "file", "attachment"}.intersection(result),
          "校验失败时的文字或返回字段不符")
    private = pc(step, key, ["pc", "jobs"], "jobs")
    public = step("jobs", slot=1)
    check(private["stdout"] == expected and private["jobs"] == public["jobs"]
          and public["jobs"] == [dict(id=result["job"], state="failed", task="文件校验")]
          and "stdout" not in public, "实测值出现在公开清单或私有回执缺失")
    return key, result, args


def failure_reply(step, failed):
    body = answer(step, failed)
    check("file" not in body and body["parts"] == ["[codex] 算力任务未完成，请检查输入和算力站状态。"]
          and not step("runtime-status")["stations"], "重开后重复校验或将终端诊断带到私聊")


def exercise(binary, root):
    lab = Lab(binary, root)
    state, unzip = root / "第一批", root / "解包"
    with supervised(binary, root, state) as step:
        jobs = prepare(step)
        check(step.runs == 2, "预期两项独立提交")
        count = step.count
    with lab.session(NORMAL, state) as step:
        raw, name, receipt = receive(step, jobs)
    with lab.session(NORMAL, state) as step:
        no_repeat(step, name, receipt)
    with lab.session(NORMAL, unzip) as step:
        request = extract(step, raw)
    with lab.session(NORMAL, unzip) as step:
        collect(step, request)
    failure = root / "摘要不符"
    with lab.session(NORMAL, failure) as step:
        failed = mismatch(step)
    with lab.session(NORMAL, failure) as step:
        failure_reply(step, failed)
    print("二号站打包、校验与解包均显示完成说明。用原 ZIP 解包取回汇总。校验失败时实测值只在原请求的终端内可见。")
    return lab.count + count, lab.sessions + 1


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-file-results-") as tmp:
        root = Path(tmp).resolve()
        program = root / ("station.exe" if os.name == "nt" else "station")
        build(program)
        count, sessions = exercise(program, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
