"""Move an unconfirmed synthetic file across two offline host migrations."""
import base64
import hashlib
import json
import os
from pathlib import Path
import re
import shutil
import sys
import tempfile

sys.dont_write_bytecode = True
import host_files as host
from bootstrap import check
from bridge_files import tree
from demo import build


NAME = "日报.txt"
DATA = "合成日报，第一版。\n".encode()
UPDATED = "合成日报，第二版。\n".encode()
BRIDGE = f"home/{host.USERS['ws04']}/.wxbridge/"
QUEUE = BRIDGE + "sendq.json"
OUT = BRIDGE + "xfer/out/"
ORIGINAL = f"home/{host.USERS['ws03']}/data/transfer/out/{NAME}"


def publish(step, payload, name=NAME):
    event = dict(action="put", name=name, data=base64.b64encode(payload).decode("ascii"))
    row = step("workspace-output", output=event)
    check(row["work"] == "ws03" and row["comm"] == "ws04", row)
    check(dict(name=name, size=len(payload), state="pending") in row["items"], row)
    step("advance", "flushed", seconds=10)
    step("dispatch-peek", "error")
    step("advance", "flushed", seconds=10)


def peek(step, payload=DATA, name=NAME):
    note = step("dispatch-peek", "notice")
    check(note["kind"] == "output" and note["to"] == host.B and not note["parts"], note)
    check(note["file"]["status"] == "queued" and note["file"]["name"] == name, note)
    file = note["attachment"]
    check(file["name"] == name and base64.b64decode(file["data"], validate=True) == payload,
          "待发文件的名称或内容不符")
    return note


def prepare(step):
    host.start_pair(step, "ws01", "ws02", host.A)
    host.panel(step, "/ws02/stop", {})
    host.start_pair(step, "ws03", "ws04", host.B)
    publish(step, DATA)
    return peek(step)


def check_files(files, pending):
    index = json.loads(files[host.INDEX])
    check(host.HISTORY not in files and not index.get("with_history") and not index.get("replay_only"),
          "普通导出不能依赖会话历史")
    check(index["sha256"] == {k: hashlib.sha256(v).hexdigest() for k, v in files.items() if k != host.INDEX},
          "主机索引摘要与文件不一致")
    entries = json.loads(files[QUEUE])
    staged = [name for name in files if "/.wxbridge/xfer/out/" in name]
    check(files[ORIGINAL] == DATA and [k for k in files if "/data/transfer/out/" in k] == [ORIGINAL],
          "原文件缺失或出现在其他工作区")
    digest = hashlib.sha256(DATA).hexdigest()
    sent = json.loads(files[BRIDGE + "sent.json"])
    check(any(r["name"] == NAME and r["size"] == len(DATA) and r["sha256"] == digest
              and r["mtime_ns"] > 0 for r in sent), "未保留内容摘要")
    got = json.loads(files[BRIDGE + "got.json"])
    check(any(r["name"] == NAME and r["sha256"] == digest and r["t"] > 0 for r in got),
          "未保留收件人的近期领取记录")
    journal = json.loads(files[BRIDGE + "files.json"])
    states = [r["status"] for r in journal if r["name"] == NAME and r["dir"] == "out"]
    check(states == (["queued"] if pending else ["queued", "sent"]), states)
    if not pending:
        check(not staged and not entries, "已确认的文件仍在待发队列或暂存目录")
        return
    entry, = entries
    check(re.fullmatch(r"[0-9a-f]{12}", entry["id"]) and entry["to"] == host.B
          and entry["kind"] == "file" and entry["media"] == "file" and entry["text"] == NAME, entry)
    key, = staged
    check(re.fullmatch(re.escape(OUT) + r"[0-9a-f]{12}/" + re.escape(NAME), key)
          and entry["path"] == "/" + key and files[key] == DATA, "暂存文件路径或字节不符")
    return key


def reject_variants(lab, source, key):
    # Compare against a valid index-free directory so a stale manifest
    # cannot mask invalid recipients or duplicate queue records.
    with tempfile.TemporaryDirectory(prefix="changes-", dir=source.parent) as tmp:
        base = Path(tmp)
        bare = base / "bare"
        shutil.copytree(source, bare, ignore=shutil.ignore_patterns("study"))
        # The two synthetic 10-second advances are ahead of wall time.
        # Only this index-free control starts from the real import clock.
        for name in ("files.json", "got.json"):
            file = bare / BRIDGE / name
            entries = json.loads(file.read_bytes())
            for entry in entries:
                entry["t"] -= 60
            file.write_text(json.dumps(entries), encoding="utf8")
        lab.transfer("host-import", bare, base / "control", False, active="ws02")
        for fault in ("bytes", "bare-stage", "bare-output", "recipient", "home", "duplicate"):
            bad, dest = base / fault, base / (fault + "-result")
            shutil.copytree(source if fault == "bytes" else bare, bad)
            if fault in ("bytes", "bare-stage", "bare-output"):
                target = ORIGINAL if fault == "bare-output" else key
                (bad / target).write_bytes(UPDATED)
            else:
                entry, = json.loads((bad / QUEUE).read_bytes())
                if fault == "recipient":
                    entry["to"] = host.A
                elif fault == "home":
                    entry["path"] = entry["path"].replace("/chatbeta/", "/chatalpha/")
                rows = [entry, entry] if fault == "duplicate" else [entry]
                (bad / QUEUE).write_text(json.dumps(rows), encoding="utf8")
            before = tree(bad)
            lab.transfer("host-import", bad, dest, False, reject=True)
            check(not dest.exists() and tree(bad) == before, f"错误目录 {fault} 留下了副作用")


def move(lab, source, target, directory, pending):
    previous = tree(source)
    report = lab.transfer("host-export", source, directory, False)
    files = tree(directory)
    check(tree(source) == previous and report["files"] == len(files), "导出时原会话被改动或文件缺失")
    key = check_files(files, pending)
    if pending:
        reject_variants(lab, directory, key)
    imported = lab.transfer("host-import", directory, target, False)
    check(tree(directory) == files and imported["files"] == len(files), "导入改动了源文件")


def evidence(title):
    return [dict(title=title, checks=[dict(changed=True, cleared=True)])]


def check_wrong_destination(step, note):
    step("use-comm", "using", id="ws02")
    step("dispatch-peek", "error")
    step("ack", "error", id=note["id"])
    step("use-comm", "using", id="ws04")
    wrong = step("verify-delivery", "unconfirmed", id=note["id"], delivery=evidence(host.A))
    check(wrong["state"]["reason"] == "wrong-chat" and step("dispatch-peek", "notice") == note,
          "错误会话改变了待发文件")


def confirm(step, note):
    args = dict(id=note["id"], delivery=evidence(host.B))
    check(step("verify-delivery", "ack", **args)["id"] == note["id"], "确认编号不匹配")
    step("verify-delivery", "error", **args)
    step("ack", "error", id=note["id"])
    step("dispatch-peek", "error")


def exercise(binary, root):
    lab = host.Lab(binary, root)
    restored = root / "final"
    with tempfile.TemporaryDirectory(prefix="middle-", dir=root) as stage:
        second = Path(stage) / "restored"
        with tempfile.TemporaryDirectory(prefix="origin-", dir=root) as original:
            first = Path(original) / "first"
            with lab.session(host.EMPTY, first) as step:
                prepare(step)
            move(lab, first, second, Path(original) / "export", True)
        check(not Path(original).exists(), "第一轮旧目录仍存在")
        print("1. 乙区日报已进入待发队列。错误收件人、目录错配、重复记录和内容篡改均被拒绝。")
        print("   移除附加索引后，修改暂存文件或工作区原件也会导致导入失败。")
        with lab.session(host.NORMAL, second) as step:
            host.inventory(step)
            note = peek(step)
            check_wrong_destination(step, note)
        with lab.session(host.NORMAL, second) as step:
            check(peek(step) == note, "重启改变了待发回执")
            confirm(step, note)
        print("2. 移除原目录后，乙区读回相同字节。甲区不能确认，重启后乙区只能确认一次。")
        move(lab, second, restored, Path(stage) / "export", False)
    check(not Path(stage).exists(), "第二轮旧目录仍存在")
    with lab.session(host.NORMAL, restored) as step:
        step("dispatch-peek", "error")
        step("advance", "flushed", seconds=10)
        publish(step, DATA)
        step("dispatch-peek", "error")
        view = step("workspace-output", output=dict(action="list"))
        check(dict(name=NAME, size=len(DATA), state="duplicate") in view["items"], view)
        check(len(UPDATED) == len(DATA) and UPDATED != DATA, "示例内容应等长且不同")
        publish(step, UPDATED)
        confirm(step, peek(step, UPDATED))
    with lab.session(host.NORMAL, restored) as step:
        step("advance", "flushed", seconds=10)
        step("dispatch-peek", "error")
    print("3. 再迁移后同名同内容没有重发，等长的新版本重新进入乙区队列。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="staged-files-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次离线交互，启动了 {sessions} 个会话进程，临时目录已清理。")
