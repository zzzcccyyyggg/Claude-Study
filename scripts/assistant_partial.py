"""Resume a partly delivered private answer and its single ZIP offer offline."""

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
from assistant_completed import after_restart
from assistant_deferred import fetch, wait_for_path
from assistant_handoff import BRIDGE, HOME, OUT
from assistant_multi_get import OTHER, denied, zip_offer
from assistant_replies import evidence
from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, INDEX, Lab, NORMAL, message
from native_targets import FILES
from results import delivery
from turns import transfer


KINDS = ["answer", "answer", "output"]


def drain(step, item, text, *, sent=True, done=True):
    row = step("drain", "drained", id=item["id"], index=0, delivery=evidence(PEER, text))
    check(row["id"] == item["id"] and row["index"] == 0 and row["delay_ms"] == 1500
          and row["status"] == ("sent" if sent else "wait") and row["done"] is done, row)


def begin(step, store):
    key, _, ready, name = wait_for_path(step)
    got = fetch(step, key, ready, name, store / "session.json")
    # Three natural paragraphs, short enough to keep all of the original text.
    paragraphs = ["材料清单。\n" + "核对第一份材料。" * 120,
                  got["result"] + "\n" + "核对第二份材料。" * 120,
                  "领取说明。\n" + "请核对压缩包内容。" * 120]
    reply = step("assistant", id=key["id"], assistant=dict(answer="\n\n".join(paragraphs)))
    check(reply["next"] == "completed" and reply["steps"] == ["wait", "after"]
          and all(reply[k] == v for k, v in key.items()), reply)
    step("advance", "flushed", seconds=3)
    item = step("dispatch-peek", "outbox")
    parts = [f"[codex {i}/3] {text}" for i, text in enumerate(paragraphs, 1)]
    parts.append(zip_offer(name, got["size"]))
    check(item["request"] == key["id"] and item["to"] == PEER and not item["truncated"]
          and item["parts"] == parts and item["file"]["status"] == "offered"
          and item["file"]["name"] == name and "attachment" not in item, "正文分段或领取提示不符")
    drain(step, item, parts[0], done=False)
    step("drain", "error", id=item["id"], index=0, delivery=evidence(PEER, parts[0]))
    return got, parts[1:]


def inspect(files, mode, remaining, got):
    host = mode == "host"
    check(HISTORY not in files, "普通目录含完整历史")
    if host:
        index = json.loads(files[INDEX])
        check(not index.get("with_history") and not index.get("replay_only"), "普通整机目录依赖回放")
    bridge = BRIDGE if host else ".wxbridge/"
    queue = json.loads(files[bridge + "sendq.json"])
    check([item["kind"] for item in queue] == KINDS and [item["text"] for item in queue] == remaining
          and len({item["id"] for item in queue}) == 3
          and all(item["to"] == PEER and "times" not in item and "path" not in item for item in queue),
          "剩余段落、顺序、编号或所属私聊变化")
    check(all(item.get("target") == "codex" for item in queue[:2]) and "target" not in queue[-1],
          "答复或领取提示的发送目标不符")
    meta = json.loads(files["study/bridges/ws02.json" if host else "snapshot.json"])
    check(not json.loads(files[bridge + "queue/codex.json"])
          and not any(meta.get(k) for k in ("tasks", "finals", "stages", "claims")), "迁移重新派单或预先领取")
    link, = meta["partial_replies"]
    slot = json.loads(files[bridge + "peers.json"])["slots"][PEER]
    check(link["start"] == 0 and link["count"] == 2 and link["slot"] == str(slot)
          and link["name"] == got["name"] and link["sha256"] == got["sha256"] and link["binding"],
          "剩余正文与原私聊 ZIP 的关联不符")
    output, = meta["outputs"]
    path = OUT + got["name"]
    data = files[(HOME if host else "") + path]
    check(output["name"] == got["name"] and output["once"] and output["state"] == "offered"
          and output["owners"] == [PEER] and len(data) == got["size"]
          and hashlib.sha256(data).hexdigest() == got["sha256"] == output["sha256"] == meta["sha256"][path],
          "迁移改变了 ZIP 的归属或内容")
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        check(sorted(archive.namelist()) == sorted(FILES) and all(archive.read(k) == v for k, v in FILES.items()),
              "ZIP 内的两份合成材料发生变化")
    return data, output["mtime_ns"]


def migrate(lab, mode, store, target, remaining, got):
    directory = store.parent / mode
    before = tree(store)
    count = transfer(lab, mode + "-export", store, directory)
    files = tree(directory)
    check(tree(store) == before and len(files) == count, "普通导出修改了会话或遗漏文件")
    result = inspect(files, mode, remaining, got)
    check(transfer(lab, mode + "-import", directory, target) == count and tree(directory) == files,
          "普通导入改写了目录或遗漏文件")
    return result


def restored(step):
    live, state = step("runtime-status"), step("status")
    check(not live["stations"] and "assistant" not in live and not live["files"]["results"]
          and not state["pending"] and state["notices"] == 3, (live, state))
    check(not step("assistant-status", mode="collect")["items"], "已完成的助手回合重新排队")


def blocked(step):
    step("file-unlink")
    step("dispatch-peek", "error")
    step("file-link")


def finish(step, remaining, got, data):
    restored(step)
    seen = set()
    for kind, text in zip(KINDS, remaining, strict=True):
        if kind == "output":
            blocked(step)
        item = step("dispatch-peek", "notice")
        check(item["kind"] == kind and item["id"] not in seen and item["to"] == PEER
              and item["parts"] == [text] and "attachment" not in item, "重发了首段或改变了待发顺序")
        if seen:
            drain(step, item, text, sent=False, done=False)
            step("advance", "flushed", seconds=2)
        drain(step, item, text)
        step("ack", "error", id=item["id"])
        seen.add(item["id"])
    step("advance", "flushed", seconds=2)
    step("dispatch-peek", "error")
    denied(step, "foreign", OTHER, got["name"])
    claim = message(step, "claim", PEER, "reply", text="/取 " + got["name"])
    check(claim["to"] == PEER and claim["file"]["status"] == "queued"
          and claim["attachment"]["name"] == got["name"]
          and base64.b64decode(claim["attachment"]["data"], validate=True) == data,
          "领取的 ZIP 与首个迁移目录不同")
    receipt = claim["receipt"]
    check(delivery(step, receipt, OTHER, "unconfirmed")["state"]["reason"] == "wrong-chat",
          "非原私聊确认了文件")
    check(delivery(step, receipt, PEER, "ack")["id"] == receipt, "原私聊确认失败")
    return receipt


def exercise(station, outside):
    with tempfile.TemporaryDirectory(prefix="partial-", dir=outside) as tmp:
        root = Path(tmp)
        lab = Lab(station, root)
        target = root / "restored"
        with tempfile.TemporaryDirectory(prefix="source-", dir=root) as temp:
            base = Path(temp)
            store, relay = base / "store", base / "relay"
            with lab.session(NORMAL, store) as step:
                got, remaining = begin(step, store)
            before = tree(store)
            for mode in ("host", "bridge"):
                early = base / ("early-" + mode)
                lab.transfer(mode + "-export", store, early, False, reject=True)
                check(not early.exists() and tree(store) == before, "拒绝导出后留下残件或改写会话")
            with lab.session(NORMAL, store) as step:
                check(step("delivery-status")["delay_ms"] == 1500, "重启丢失了发送间隔")
                step("advance", "flushed", seconds=2)
                item = step("dispatch-peek", "outbox")
                check(item["index"] == 1 and item["parts"] == remaining, "重启后首段重复或末段丢失")
            print("1. 二号站打包一次，私聊首段确认。发送间隔内拒绝两种普通导出，重启后保留剩余两段和领取提示。")
            data, stamp = migrate(lab, "host", store, relay, remaining, got)
            with lab.session(NORMAL, relay) as step:
                restored(step)
                blocked(step)
            check(stamp > 0 and migrate(lab, "bridge", relay, target, remaining, got) == (data, stamp),
                  "两次迁移的 ZIP 字节或生成时间不一致")
        check(not base.exists(), "迁移仍依赖中转目录")
        print("2. 整机和通信区目录各导入一次。撤权时暂停投递，恢复后仍按原顺序接续，无需重新派单。")
        with lab.session(NORMAL, target) as step:
            receipt = finish(step, remaining, got, data)
        with lab.session(NORMAL, target) as step:
            after_restart(step, got, receipt)
        print("3. 余下正文和领取提示依次确认。原私聊领取同一 ZIP，重启后重复领取和旧回执均被拒绝。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-partial-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        count, sessions = exercise(station, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
