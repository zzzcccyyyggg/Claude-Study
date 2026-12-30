"""Migrate two queued inputs, expire inbox copies and deliver the same bytes."""

import base64
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND
from assistant_handoff import HOME
from assistant_multi_get import OTHER, denied
from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, Lab, NORMAL, message
from native_targets import FILES, claim_zip, collect
from turns import transfer


IN = "data/transfer/in/"


def prepare(step):
    step("roster", roster=dict(contacts=[dict(name=PEER, agent="codex"), dict(name=OTHER, agent="claude")]))
    check(step("bridge-tick", tick={})["state"] == "running", "微信桥未就绪")
    for i, (name, data) in enumerate(FILES.items()):
        attachment = dict(name=name, data=base64.b64encode(data).decode("ascii"))
        got = message(step, "item-" + str(i), PEER, "buffer", attachment=attachment)["inbound"]
        check(got["name"] == name and got["attempts"] == 1, got)
    step("xfer-sweep", "error", mode="in", days=1)
    message(step, "caption", PEER, "buffer", text="@codex 请打包两份原件")
    task, = step("advance", "flushed", seconds=4)["items"]
    check(task["action"] == "forward" and task["uploaded"] == len(FILES)
          and task["body"] == "请打包两份原件 " + " ".join(IN + n for n in FILES), task)


def migrate(lab, mode, source, target):
    tmp = source.parent / mode
    before = tree(source)
    count = transfer(lab, mode + "-export", source, tmp)
    files = tree(tmp)
    host = mode == "host"
    meta = json.loads(files["study/bridges/ws02.json" if host else "snapshot.json"])
    receipts = meta["input_receipts"]
    task, = meta["tasks"].values()
    check(len(files) == count and HISTORY not in files and meta["version"] == 2
          and sorted(receipts) == sorted(FILES) and task["names"] == list(FILES), "任务材料不完整")
    for name, expected in FILES.items():
        receipt = receipts[name]
        check(receipt["binding"] and receipt["slot"] == task["slot"]
              and receipt.get("detached", False) is (not host)
              and (receipt["modified"] < meta["at"] if host else receipt["modified"].startswith("0001-"))
              and files[(HOME if host else "") + IN + name] == expected, "材料、时间或归属变化")
    check(transfer(lab, mode + "-import", tmp, target) == count and tree(source) == before and tree(tmp) == files,
          "迁移改写了原文件")


def finish(step):
    step("advance", "advanced", mode="offline", days=2)
    check(step("xfer-sweep", mode="in", days=1)["removed"] == 0, "已清理的附件重新出现")
    step("station-mode", mode="multi")
    sent, = step("assistant", assistant={})["items"]
    check(sent["steps"].count("send") == 1 and sent["can_compute"], sent)
    notice = step("dispatch-peek", "notice")
    check(notice["request"] == sent["id"] and notice["kind"] == "ack" and notice["to"] == PEER, notice)
    step("ack", id=notice["id"])
    args = [*SECOND, "run", "ZIP打包", *(IN + n for n in FILES), "--bg"]
    key = {k: sent[k] for k in ("thread", "id", "handle")}
    current, = step("assistant-status", mode="collect")["items"]
    origin = current["origin"]
    call = dict(handle=key["handle"], thread=key["thread"], argv=args)
    step("assistant-pc", "error", id=key["id"], pc=call)
    call["origin"] = origin
    first = step("assistant-pc", "submitted", id=key["id"], pc=call)
    check(first["slot"] == 2 and first["requests"] == ["put", "put", "run"], first)
    call["argv"] = ["pc", "wait", first["job"]]
    done = step("assistant-pc", "completed", id=key["id"], pc=call)
    name = f"packed-{first['job']}.zip"
    check(done["slot"] == 2 and done["state"] == "done" and done["requests"][-1] == "get", done)
    offer = collect(step, key, done, "", origin)
    denied(step, "foreign", OTHER, name)
    claim_zip(step, offer, done)
    return name


def exercise(station, outside):
    with tempfile.TemporaryDirectory(prefix="intake-", dir=outside) as tmp:
        root = Path(tmp)
        lab, target = Lab(station, root), root / "final"
        with tempfile.TemporaryDirectory(prefix="move-", dir=root) as origin:
            base = Path(origin)
            source, relay = base / "source", base / "relay"
            with lab.session(NORMAL, source) as step:
                prepare(step)
            migrate(lab, "host", source, relay)
            print("1. 私聊发来两份材料和说明，原收件时间随整机目录迁移。")
            with lab.session(NORMAL, relay) as step:
                step("advance", "advanced", mode="offline", days=1)
                step("file-unlink")
                step("xfer-sweep", "error", mode="in", days=1)
                step("file-link")
                check(step("xfer-sweep", mode="in", days=1)["removed"] == 2, "导入延后了清理期限")
            migrate(lab, "bridge", relay, target)
        check(not base.exists(), "未清理迁移目录")
        print("2. 恢复授权后清理两份过期原件，通信区目录只带走待办任务的输入副本。")
        with lab.session(NORMAL, target) as step:
            name = finish(step)
        with lab.session(NORMAL, target) as step:
            denied(step, "repeat", PEER, name)
        print("3. 二号站打包，原私聊领取并逐字节核对。收件箱未恢复旧文件，重启后拒绝重复领取。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-intake-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        count, sessions = exercise(station, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
