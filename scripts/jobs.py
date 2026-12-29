"""Submit, list and collect an offline fixed job after changing stations."""

import base64
import io
import os
from pathlib import Path
import sys
import tempfile
import time
import zipfile

sys.dont_write_bytecode = True
from bootstrap import check
from chunks import PEER, station
from demo import build


def exercise(step):
    route = step("status")
    check(route["linked"] and route["files"] and route["slot"] == 1, route)
    check(not step("jobs")["jobs"], "新站端不应已有任务")

    def message(mid, action="buffer", **fields):
        return step("message", action, message=dict(id=mid, title=PEER, side="L", **fields))

    def grant(tiers):
        changed = step("admin", admin=dict(argv=["compute", "set", route["work"]],
                                          payload=dict(tiers=tiers)))
        check(changed["ok"], changed)

    files = {"摘要.txt": "本地生成的测试附件。".encode(), "明细.csv": b"name,value\nitem,42\n"}
    for i, (name, data) in enumerate(files.items()):
        message(f"file{i}", attachment=dict(name=name, data=base64.b64encode(data).decode("ascii")))
    message("caption", text="@codex 请打包这两个文件")
    task, = step("advance", "flushed", seconds=4)["items"]
    check(task["action"] == "forward" and task["attachments"] == 2 and task["peer"] == PEER, task)
    rid = task["id"]
    sent = step("assistant", id=rid, assistant={})
    check(sent["next"] == "wait" and sent["can_compute"], sent)
    note = step("dispatch-peek", "notice")
    check(note["request"] == rid and note["kind"] == "ack", note)
    step("ack", id=note["id"])

    request = dict(mode="background", task="ZIP打包", id=rid)
    grant([])
    step("compute", "error", **request)
    grant(["task"])
    submitted = step("compute", "submitted", **request)
    jid = submitted["job"]
    check(jid and jid != rid and submitted["slot"] == 1 and submitted["task"] == "ZIP打包"
          and submitted["state"] in {"queued", "running", "done"}
          and submitted["requests"] == ["put", "put", "run"] and "result" not in submitted, submitted)
    step("compute", "error", **request)
    step("wait", "error", id=rid)
    step("assistant", "error", id=rid, assistant=dict(use_result=True))
    print("1. 禁用固定任务时提交被拒绝。恢复权限后只提交一次，取得独立的站端任务编号。")

    deadline = time.monotonic() + 5
    while True:
        item, = step("jobs", slot=1)["jobs"]
        check(item["id"] == jid and item["task"] == "ZIP打包", item)
        if item["state"] == "done":
            break
        check(item["state"] in {"queued", "running"} and time.monotonic() < deadline, item)
        time.sleep(0.1)
    # Cancelling a finished task must leave its result available to wait.
    kept = step("cancel", id=jid)
    check(kept["state"] == "done" and kept["requests"] == ["cancel"] and "result" not in kept, kept)
    step("file-unlink")
    check(not step("jobs")["jobs"], "文件授权已收回，仍能列出关联任务")
    step("wait", "error", id=jid)
    step("file-link")
    step("select", "selected", slot=2)
    check(not step("jobs")["jobs"], "另一台站端不应显示一号站的任务")
    grant([])
    step("jobs", "error")
    step("wait", "error", id=jid)
    step("cancel", "error", id=jid)
    grant(["task"])
    result = step("wait", "completed", id=jid)
    check(result["id"] == rid and result["job"] == jid and result["slot"] == 1
          and result["state"] == "done" and result["requests"] == ["wait", "get"]
          and "ZIP打包已完成" in result["result"], result)
    step("wait", "error", id=jid)
    step("cancel", "error", id=jid)
    check(step("status")["slot"] == 2, "领取结果改变了当前站点")
    print("2. 终态任务不会被迟到的取消请求删除。切换到二号站后，原编号仍从一号站取回成果。")

    answer = step("assistant", id=rid, assistant=dict(use_result=True))
    check(answer["next"] == "completed", answer)
    step("advance", "flushed", seconds=3)
    offer = step("dispatch-peek", "outbox")
    check(offer["request"] == rid and offer["to"] == PEER and offer["file"]["status"] == "offered"
          and "attachment" not in offer and result["result"] in "".join(offer["parts"]), offer)
    step("ack", id=offer["id"])
    claim = message("claim", "reply", text="/取 " + offer["file"]["name"])
    check(claim["to"] == PEER and claim["file"]["status"] == "queued", claim)
    package = base64.b64decode(claim["attachment"]["data"], validate=True)
    with zipfile.ZipFile(io.BytesIO(package)) as archive:
        check(sorted(archive.namelist()) == sorted(files), archive.namelist())
        check(all(archive.read(k) == v for k, v in files.items()), "ZIP 内容不符")
    evidence = [dict(title=PEER, checks=[dict(changed=True, cleared=True)])]
    step("verify-delivery", "ack", id=claim["receipt"], delivery=evidence)
    step("verify-delivery", "error", id=claim["receipt"], delivery=evidence)
    step("select", "selected", slot=1)
    check(step("jobs")["jobs"] == [item], "领取后丢失站端完成记录")
    check(step("status")["pending"] == 0, "仍有未结束的请求")
    print("3. 模拟助手回到原私聊，经 /取 领取 ZIP。两个附件均已逐字节核对，重复回执被拒绝。")


def main():
    with tempfile.TemporaryDirectory(prefix="offline-jobs-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        with station(binary, root) as step:
            exercise(step)
    print(f"通过 {step.count} 次离线交互，临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
