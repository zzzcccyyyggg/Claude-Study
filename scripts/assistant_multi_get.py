"""Select two ZIP members in one station request and claim each once across migrations."""

import base64
import hashlib
import io
import json
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND, listing, usage
from assistant_pc import pc, submit_message, unpacked_path
from bootstrap import check, reply_notice
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, INDEX, Lab, NORMAL, message
from results import delivery
from turns import transfer


def zip_offer(name, size, legacy=False):
    if legacy:
        return "如需领取文件，请回复 /取 " + name
    check(0 < size < 1024, "预期为小于 1 KB 的测试压缩包")
    return f"工作区里生成了文件「{name}」（zip，{size} B）。里面的内容看不到，要的话发 /取 {name}"


OTHER = "值班乙"
SMALL, LARGE, EXTRA = "摘要.txt", "明细.txt", "留在站端.txt"
MEMBERS = {
    LARGE: b"".join(f"Row {i:05d} - sample text.\n".encode("ascii") for i in range(12_288)),
    EXTRA: "未选择这份文件。\n".encode(),
    SMALL: "这是合成摘要。\n".encode(),
}
SELECTED = (SMALL, LARGE)
OUT = "data/transfer/out/"


def archive():
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w") as package:
        for name, data in MEMBERS.items():
            package.writestr(zipfile.ZipInfo("内层/" + name), data)
    return buf.getvalue()


def select(step, checkpoint):
    check(step("station-mode", mode="multi")["slot"] == 1, "初始站点错误")
    contacts = [dict(name=PEER, agent="claude"), dict(name=OTHER, agent="codex")]
    step("roster", roster=dict(contacts=contacts))
    connection = dict(environments=["ws01"], config=dict(outAuto=False))
    ready = step("bridge-tick", tick=dict(connection=connection))
    check(ready["state"] == "running" and not ready["why"], ready)
    data = archive()
    key, paths = submit_message(step, "claude", {"资料.zip": data}, "请解包后取回摘要和明细")
    task = pc(step, key, [*SECOND, "run", "ZIP解包", *paths], "completed")
    check(task["slot"] == 2 and task["task"] == "ZIP解包" and "get" not in task["requests"], task)
    sizes = {k: len(v) for k, v in MEMBERS.items()}
    base = unpacked_path(task, len(sizes), sum(sizes.values())) + "内层/"
    check(listing(step, key, base) == sizes, "解包内容不符")
    usage(step, key, base, len(sizes), 0, sum(sizes.values()))
    first, second = (base + name for name in SELECTED)
    args = [*SECOND, "get", first, second, OUT]
    other_id = ("b" if task["job"].startswith("a") else "a") + task["job"][1:]
    before = checkpoint.read_bytes()
    pc(step, key, ["pc", "get", first, second, OUT])
    pc(step, key, [*SECOND, "get", first, second.replace(task["job"], other_id), OUT])
    pc(step, key, [*SECOND, "get", first, first, OUT])
    pc(step, key, [*SECOND, "get", first, second, OUT + "合并.txt"])
    check(checkpoint.read_bytes() == before, "取件失败改写了历史")
    step("file-unlink")
    pc(step, key, args)
    step("file-link")
    check(not step("runtime-status")["files"]["results"], "失败的批次留下了部分成果")
    got = pc(step, key, args, "pc-get")
    check(got["slot"] == 2 and got["job"] == task["job"] and got["exit_code"] == 0
          and got["stdout"] and len(got["files"]) == len(SELECTED), got)
    for name, item in zip(SELECTED, got["files"]):
        trace = ["get"] if name == SMALL else ["get", "xfer.pc", "want", "sum"]
        check(item["exit_code"] == 0 and item["path"] == base + name and item["name"] == name
              and item["size"] == sizes[name] and item["sha256"] == hashlib.sha256(MEMBERS[name]).hexdigest()
              and item["requests"] == trace, item)
    pc(step, key, args)
    live = step("runtime-status")
    station, = live["stations"]
    check(station["slot"] == 2 and station["connected"] and station["process"] and not station["outstanding"]
          and live["assistant"]["stats"]["submissions"] == 1 and live["files"]["results"] == 2, live)
    return key


def present(step, key):
    live = step("runtime-status")
    check(not live["stations"] and live["files"]["results"] == 2 and "assistant" not in live, live)
    task, = step("assistant-status")["items"]
    check(task["id"] == key["id"] and task["has_result"] and not task["can_compute"], task)
    done = step("assistant", id=key["id"], assistant=dict(use_result=True))
    check(done["next"] == "completed" and done["steps"] == ["wait", "after"]
          and all(done[k] == v for k, v in key.items()), done)
    step("advance", "flushed", seconds=3)
    first = step("dispatch-peek", "outbox")
    check(first["request"] == key["id"] and first["to"] == PEER and first["file"]["status"] == "offered"
          and first["file"]["name"] == SMALL and first["file"]["size"] == len(MEMBERS[SMALL])
          and "/取 " + SMALL in first["parts"][-1] and "attachment" not in first, first)
    step("ack", id=first["id"])
    second = step("dispatch-peek", "notice")
    check(second["kind"] == "output" and second["id"] != first["id"] and second["to"] == PEER
          and "/取 " + LARGE in second["parts"][-1] and "attachment" not in second, second)
    step("ack", id=second["id"])
    step("dispatch-peek", "error")
    live = step("runtime-status")
    check(not live["stations"] and not live["files"]["results"] and not live["assistant"]["stats"]["submissions"]
          and live["assistant"]["stats"]["recovered"] == 1, live)


def migrate(lab, mode, source, target, receipt=None):
    directory = source.parent / mode
    before = tree(source)
    count = transfer(lab, mode + "-export", source, directory)
    files = tree(directory)
    check(count == len(files) and HISTORY not in files and tree(source) == before, "导出依赖历史或修改了原仓")
    if mode == "host":
        index = json.loads(files[INDEX])
        check(not index.get("with_history") and not index.get("replay_only"), "主机迁移依赖回放")
    meta = json.loads(files["study/bridges/ws02.json" if mode == "host" else "snapshot.json"])
    prefix = ("home/ws01/" if mode == "host" else "") + OUT
    queue = ("home/ws02/" if mode == "host" else "") + ".wxbridge/sendq.json"
    check(not json.loads(files[queue]), "已确认的领取提示重新排队")
    expected = [SMALL] if receipt else list(SELECTED)
    check({k for k in files if OUT in k} == {prefix + name for name in expected}
          and sorted(row["name"] for row in meta["outputs"]) == sorted(expected), "成果缺失或多出未选文件")
    for row in meta["outputs"]:
        raw = files[prefix + row["name"]]
        check(raw == MEMBERS[row["name"]] and row["sha256"] == hashlib.sha256(raw).hexdigest()
              and row["once"] and row["owners"] == [PEER] and row["state"] == "offered", row)
    if receipt:
        claim, = meta["claims"]
        check(claim["name"] == LARGE and claim["id"] == receipt and claim["peer"] == PEER, claim)
    else:
        check(not meta.get("claims"), "尚未领取就出现回执")
    count = transfer(lab, mode + "-import", directory, target)
    check(count == len(files) and tree(directory) == files, "导入修改了中转目录")


def idle(step):
    live = step("runtime-status")
    check(not live["stations"] and "assistant" not in live and not live["files"]["results"], live)
    check(not step("assistant-status")["items"], "已完成的回合重新排队")
    step("dispatch-peek", "error")


def denied_text(step, mid, peer, name):
    reply = message(step, mid, peer, "reply", text="/取 " + name)
    check(reply["to"] == peer and reply["file"]["reason"] == "not-found"
          and "attachment" not in reply and "receipt" not in reply, reply)
    return reply["text"]


def denied(step, mid, peer, name):
    reply_notice(step, peer, denied_text(step, mid, peer, name))


def claim(step, name):
    reply = message(step, "get-" + name, PEER, "reply", text="/取 " + name)
    check(reply["to"] == PEER and reply["file"]["status"] == "queued" and reply["attachment"]["name"] == name
          and base64.b64decode(reply["attachment"]["data"], validate=True) == MEMBERS[name],
          "领取结果与所选 ZIP 成员不符")
    return reply["receipt"]


def migrate_claims(lab, root):
    final = root / "final"
    with tempfile.TemporaryDirectory(prefix="claims-", dir=root) as middle:
        pending = Path(middle) / "pending"
        with tempfile.TemporaryDirectory(prefix="unpack-", dir=root) as origin:
            store = Path(origin) / "state"
            with lab.session(NORMAL, store) as step:
                key = select(step, store / "session.json")
            with lab.session(NORMAL, store) as step:
                present(step, key)
            migrate(lab, "bridge", store, pending)
        check(not Path(origin).exists(), "原仓仍存在")
        print("1. 二号站解包三份文件，一次取回摘要和明细。冷启动后分别提示领取，通信区迁移保留两份成果。")
        with lab.session(NORMAL, pending) as step:
            idle(step)
            denied(step, "other-small", OTHER, SMALL)
            denied(step, "other-large", OTHER, LARGE)
            denied(step, "extra", PEER, EXTRA)
            large = claim(step, LARGE)
            denied(step, "repeat", PEER, LARGE)
        migrate(lab, "host", pending, final, large)
    check(not Path(middle).exists(), "中转目录仍存在")
    print("2. 原私聊先领取 300 KiB 明细。主机目录迁移保留待确认回执和未领取的摘要。")
    with lab.session(NORMAL, final) as step:
        idle(step)
        denied(step, "after", PEER, LARGE)
        denied(step, "wrong", OTHER, SMALL)
        small = claim(step, SMALL)
        check(small != large, "两次领取共用了一个回执")
        for receipt in (small, large):
            wrong = delivery(step, receipt, OTHER, "unconfirmed")
            check(wrong["state"]["reason"] == "wrong-chat", wrong)
            check(delivery(step, receipt, PEER, "ack")["id"] == receipt, "回执编号不符")
            delivery(step, receipt, PEER, "error")
    with lab.session(NORMAL, final) as step:
        idle(step)
        for name, receipt in ((SMALL, small), (LARGE, large)):
            denied(step, "again-" + name, PEER, name)
            delivery(step, receipt, PEER, "error")
        journal = message(step, "log", PEER, "reply", text="/文件")["text"]
        reply_notice(step, PEER, journal)
        check(all(name in journal for name in SELECTED) and EXTRA not in journal
              and journal.count("已发出") == 2 and not step("status")["pending"], journal)
    print("3. 原私聊领取摘要并分别确认两份回执。其他私聊、未选文件和重复领取均未得到附件。")
    return lab.count, lab.sessions


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="multi-get-", dir=root) as tmp:
        folder = Path(tmp)
        return migrate_claims(Lab(binary, folder), folder)


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-multi-get-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
