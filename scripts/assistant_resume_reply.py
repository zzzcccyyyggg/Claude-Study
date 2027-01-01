"""Recover all three unsent answer segments and their station ZIP offline."""

import base64
from contextlib import nullcontext
import hashlib
import io
import json
import os
from pathlib import Path
import sys
import tempfile
from types import SimpleNamespace
import zipfile

sys.dont_write_bytecode = True
from assistant_completed import after_restart
from assistant_deferred import fetch, wait_for_path
from assistant_handoff import BRIDGE, HOME, OUT
from assistant_multi_get import OTHER, denied, zip_offer
from assistant_partial import blocked, drain
from assistant_recipient import check_queue
from assistant_replies import evidence
from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, INDEX, Lab, NORMAL, message
from native_targets import FILES
from results import delivery
from turns import transfer
from wechat_source_compare import extract


def present(step, store):
    key, _, ready, name = wait_for_path(step)
    got = fetch(step, key, ready, name, store / "session.json")
    paragraphs = [
        "首段仅此一次。\n" + got["result"] + "\n" + "核对第一份材料。" * 120,
        "压缩包 SHA-256 为 " + got["sha256"] + "\n" + "核对第二份材料。" * 120,
        "末段领取说明。\n" + "请核对压缩包内容。" * 120,
    ]
    text = "\n\n".join(paragraphs)
    reply = step("assistant", id=key["id"], assistant=dict(answer=text))
    check(reply["next"] == "completed" and reply["steps"] == ["wait", "after"]
          and all(reply[k] == v for k, v in key.items()), reply)
    step("advance", "flushed", seconds=3)
    row = step("dispatch-peek", "outbox")
    original = extract("reply.py", "_cut split", "LIMIT MAX_PARTS")
    expected, truncated = original.split(text, "codex")
    check(not truncated and expected == [f"[codex {n}/3] {p}" for n, p in enumerate(paragraphs, 1)],
          "测试正文未覆盖原版三段上限")
    expected.append(zip_offer(name, got["size"]))
    check(row["request"] == key["id"] and row["to"] == PEER and not row["truncated"]
          and row.get("index", 0) == 0 and row["parts"] == expected and "attachment" not in row
          and row["file"]["name"] == name and row["file"]["status"] == "offered",
          "首段待送时的三段答复或 ZIP 领取提示有误")
    return got, row


def original_queue(rows):
    # Only Outbox's load/peek/done logic, with an in-memory sendq.json.
    methods = extract("dispatch.py", "__init__ peek done", "", owner="Outbox",
                      threading=SimpleNamespace(Lock=nullcontext))
    saved = {"sendq.json": rows}

    def save(filename, data):
        check(filename == "sendq.json", filename)
        saved[filename] = data

    queue = SimpleNamespace()
    methods.__init__(queue, SimpleNamespace(load=lambda key, default: saved.get(key, default), save=save))
    for i, row in enumerate(rows):
        check(methods.peek(queue) == row, "原版队首与导出目录不符")
        methods.done(queue, row["id"])
        check(saved["sendq.json"] == rows[i + 1:], "原版移除后的待送队列有误")
        yield saved["sendq.json"]


def inspect(files, mode, got, expected):
    host = mode == "host"
    bridge = BRIDGE if host else ".wxbridge/"
    meta = json.loads(files["study/bridges/ws02.json" if host else "snapshot.json"])
    check(HISTORY not in files and not any(meta.get(k) for k in ("tasks", "finals", "stages", "claims"))
          and not json.loads(files[bridge + "queue/codex.json"]), "导出依赖历史、重复派单或提前领取")
    if host:
        index = json.loads(files[INDEX])
        check(not index.get("with_history") and not index.get("replay_only"), "整机副本依赖回放")
    rows = json.loads(files[bridge + "sendq.json"])
    count = len(expected) - 1
    check([r["kind"] for r in rows] == ["answer"] * count + ["output"]
          and [r["text"] for r in rows] == expected and len({r["id"] for r in rows}) == len(expected)
          and all(r["to"] == PEER and "times" not in r and "path" not in r for r in rows)
          and all(r["target"] == "codex" and r["id"].startswith("filepart-v1-") for r in rows[:-1])
          and "target" not in rows[-1], "原版队列的分段、顺序、编号或收件人不符")
    if count:
        link, = meta["partial_replies"]
        slot = json.loads(files[bridge + "peers.json"])["slots"][PEER]
        check(link["start"] == 0 and link["count"] == count and link["slot"] == str(slot)
              and link["name"] == got["name"] and link["sha256"] == got["sha256"] and link["binding"],
              "剩余正文与私聊文件授权的关联有误")
    else:
        check(not meta.get("partial_replies"), "正文发完仍存在分段索引")
    output, = meta["outputs"]
    path = OUT + got["name"]
    data = files[(HOME if host else "") + path]
    check(output["state"] == "offered" and output["once"] and output["owners"] == [PEER]
          and output["name"] == got["name"] and output["mtime_ns"] > 0 and len(data) == got["size"]
          and hashlib.sha256(data).hexdigest() == got["sha256"] == output["sha256"] == meta["sha256"][path],
          "导出 ZIP 与二号站取件回执不符")
    return rows, output, data


def migrate(lab, mode, source, target, got, expected):
    with tempfile.TemporaryDirectory(prefix="wire-", dir=lab.cwd) as tmp:
        directory = Path(tmp) / mode
        before = tree(source)
        count = transfer(lab, mode + "-export", source, directory)
        files = tree(directory)
        check(tree(source) == before and len(files) == count, "导出改写原会话或遗漏文件")
        snapshot = inspect(files, mode, got, expected)
        check(transfer(lab, mode + "-import", directory, target) == count and tree(directory) == files,
              "导入改写了来源目录或遗漏文件")
        return snapshot


def pending(step, expected):
    live, state = step("runtime-status"), step("status")
    check(not live["stations"] and "assistant" not in live and not live["files"]["results"]
          and not state["pending"] and state["notices"] == len(expected), (live, state))
    check(not step("assistant-status", mode="collect")["items"], "已完成的助手任务被重新派发")
    row = check_queue(step, PEER, expected[0])
    check(row["kind"] == ("answer" if len(expected) > 1 else "output") and "attachment" not in row,
          "恢复后队首类型错误或提前交付 ZIP")
    return row


def claim_once(step, got, data):
    step("dispatch-peek", "error")
    denied(step, "foreign", OTHER, got["name"])
    reply = message(step, "claim", PEER, "reply", text="/取 " + got["name"])
    check(reply["to"] == PEER and reply["file"]["status"] == "queued"
          and reply["attachment"]["name"] == got["name"]
          and base64.b64decode(reply["attachment"]["data"], validate=True) == data, "领取的 ZIP 有误")
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        check(sorted(archive.namelist()) == sorted(FILES) and all(archive.read(k) == v for k, v in FILES.items()),
              "打包前后的两份合成附件不一致")
    receipt = reply["receipt"]
    check(delivery(step, receipt, OTHER, "unconfirmed")["state"]["reason"] == "wrong-chat",
          "其他私聊确认了文件")
    check(delivery(step, receipt, PEER, "ack")["id"] == receipt, "原私聊未能确认文件")
    return receipt


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="resume-reply-", dir=work) as tmp:
        root = Path(tmp)
        lab = Lab(binary, root)
        store = root / "all"
        with tempfile.TemporaryDirectory(prefix="source-", dir=root) as origin:
            source, relay = Path(origin) / "store", Path(origin) / "relay"
            with lab.session(NORMAL, source) as step:
                got, item = present(step, source)
            parts = item["parts"]
            with lab.session(NORMAL, source) as step:
                check(step("dispatch-peek", "outbox") == item, "重开时首段或领取提示变动")
            rows, output, data = migrate(lab, "host", source, relay, got, parts)
            with lab.session(NORMAL, relay) as step:
                blocked(step)
                first = pending(step, parts)
                wrong = step("verify-delivery", "unconfirmed", id=first["id"], delivery=evidence(OTHER, parts[0]))
                check(wrong["state"]["reason"] == "wrong-chat" and check_queue(step, PEER, parts[0]) == first,
                      "非原私聊推进了首段")
            check(migrate(lab, "bridge", relay, store, got, parts) == (rows, output, data),
                  "首段未确认时再迁移改变了队列或 ZIP")
        check(not Path(origin).exists(), "仍依赖原会话或中转副本")
        print("1. 二号站生成 ZIP。三段正文均待送时重开进程，整机和通信区各迁移一次，异人不能确认首段。")

        for i, suffix in enumerate(original_queue(rows)):
            with lab.session(NORMAL, store) as step:
                row = pending(step, parts[i:])
                drain(step, row, parts[i])
                step("drain", "error", id=row["id"], index=0, delivery=evidence(PEER, parts[i]))
                step("ack", "error", id=row["id"])
                step("advance", "flushed", seconds=2)
                if not suffix:
                    receipt = claim_once(step, got, data)
                    break
            mode = ("host", "bridge", "host")[i]
            target = root / f"after-{i + 1}"
            check(migrate(lab, mode, store, target, got, parts[i + 1:]) == (suffix, output, data),
                  "已送正文重新入队，或未送内容、文件和编号改变")
            store = target
        print("2. 原私聊逐段确认后分别迁移。剩余正文依次为两段、一段、零段，最后单独投递领取提示。")
        with lab.session(NORMAL, store) as step:
            after_restart(step, got, receipt)
        print("3. 仅原私聊能领取并确认相同 ZIP。重开后旧回执和重复领取均被拒绝。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="station-resume-") as tmp:
        work = Path(tmp).resolve()
        binary = work / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, work)
        print(f"三段答复恢复验收通过，共 {count} 次交互，{sessions} 次会话。")
