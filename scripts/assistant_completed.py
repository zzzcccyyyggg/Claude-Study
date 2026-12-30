"""Migrate one completed private ZIP answer before and after its first preview."""

import base64
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_deferred import fetch, wait_for_path
from assistant_handoff import BRIDGE, HOME, OUT
from assistant_multi_get import OTHER, denied, denied_text, idle, zip_offer
from bootstrap import check, reply_notice
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, INDEX, Lab, NORMAL, message
from native_targets import FILES
from results import delivery
from turns import transfer


def complete(step, store):
    key, _, done, name = wait_for_path(step)
    got = fetch(step, key, done, name, store / "session.json")
    answer = step("assistant", id=key["id"], assistant=dict(use_result=True))
    check(answer["next"] == "completed" and answer["steps"] == ["wait", "after"]
          and all(answer[k] == v for k, v in key.items()), answer)
    check(not step("assistant-status", mode="collect")["items"], "已答复的请求仍在等待助手")
    return key, got


def parts(got, legacy=False):
    return ["[codex] " + got["result"], zip_offer(got["name"], got["size"], legacy)]


def inspect(files, key, got, presented=False, legacy=False):
    index = json.loads(files[INDEX])
    check(HISTORY not in files and not index.get("with_history") and not index.get("replay_only"),
          "普通目录不能依赖会话历史")
    meta = json.loads(files["study/bridges/ws02.json"])
    check(not meta.get("tasks") and not meta.get("stages") and not meta.get("claims")
          and not json.loads(files[BRIDGE + "queue/codex.json"]), "已完成答复意外恢复为助手请求或暂存件")
    queue = json.loads(files[BRIDGE + "sendq.json"])
    check(all(r["to"] == PEER and "path" not in r for r in queue), "收件人或发送方式错误")
    text, prompt = parts(got, legacy)
    if presented:
        check(not meta.get("finals") and [r["kind"] for r in queue] == ["answer", "output"]
              and [r["text"] for r in queue] == [text, prompt], "预览后的答复或领取提示改变")
        output, = meta["outputs"]
        check(output["once"] and output["state"] == "offered" and output["owners"] == [PEER], output)
    else:
        row, = queue
        check("kind" not in row and row["target"] == "codex" and row["text"] == text, row)
        check(not meta.get("outputs") and json.loads(files[BRIDGE + "sent.json"]) == [],
              "未预览的 ZIP 被提前登记为已发或可领取")
        check(list(meta["finals"]) == [row["id"]], "组合答复没有绑定到首段")
        final = meta["finals"][row["id"]]
        check(final["slot"] == "1" and final["thread"] == key["thread"] and final["text"] == got["result"]
              and final["start"] == 0 and final["count"] == 1, "答复文字或段落索引不符")
        result = final["result"]
        check(result["answer"] == got["result"] and result["task"] == "ZIP打包"
              and result["slot"] == 2 and result["binding"], "二号站结果与答复不符")
        output, = result["files"]
        check(output["size"] == got["size"], "ZIP 清单长度错误")
    path = OUT + got["name"]
    check([k for k in files if k.startswith(HOME + OUT)] == [HOME + path], "工作区成果路径不唯一")
    data = files[HOME + path]
    check(output["name"] == got["name"] and output["mtime_ns"] > 0 and len(data) == got["size"]
          and hashlib.sha256(data).hexdigest() == got["sha256"] == output["sha256"]
          == meta["sha256"][path] == index["sha256"][HOME + path], "导出 ZIP 与显式取件回执不符")
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        check(sorted(archive.namelist()) == sorted(FILES) and all(archive.read(k) == v for k, v in FILES.items()),
              "ZIP 中的原始附件改变")
    return data


def acknowledge(step, row):
    check(step("ack", id=row["id"])["id"] == row["id"], "答复确认编号错误")
    step("ack", "error", id=row["id"])


def deliver(step, got, data, presented=False, legacy=False):
    live = step("runtime-status")
    check(not live["stations"] and "assistant" not in live and not live["files"]["workspace"]
          and live["files"]["results"] == (0 if presented else 1), live)
    check(not step("assistant-status", mode="collect")["items"], "助手重新收到了已完成的任务")
    state = step("status")
    if presented:
        check(not state["pending"] and state["notices"] == 2, state)
        for kind, text in zip(("answer", "output"), parts(got, legacy), strict=True):
            row = step("dispatch-peek", "notice")
            check(row["kind"] == kind and row["to"] == PEER and row["parts"] == [text]
                  and "attachment" not in row, row)
            acknowledge(step, row)
    else:
        check(state["pending"] == 1 and not state["notices"], state)
        waiting = step("dispatch-peek", "waiting")
        check(waiting["request"] and "file" not in waiting and "attachment" not in waiting, waiting)
        early = denied_text(step, "before-preview", PEER, got["name"])
        step("advance", "flushed", seconds=3)
        row = step("dispatch-peek", "outbox")
        check(row["request"] == waiting["request"] and row["to"] == PEER and row["parts"] == parts(got, legacy)
              and row["downloaded"] and "attachment" not in row and row["file"]["status"] == "offered"
              and row["file"]["name"] == got["name"] and row["file"]["size"] == len(data), row)
        check(step("dispatch-peek", "outbox") == row, "重复预览生成了第二份领取提示")
        acknowledge(step, row)
        reply_notice(step, PEER, early)
    step("dispatch-peek", "error")
    denied(step, "other", OTHER, got["name"])
    reply = message(step, "original", PEER, "reply", text="/取 " + got["name"])
    check(reply["to"] == PEER and reply["file"]["status"] == "queued"
          and reply["attachment"]["name"] == got["name"]
          and base64.b64decode(reply["attachment"]["data"], validate=True) == data,
          "原私聊收到的文件与迁移目录不同")
    rid = reply["receipt"]
    check(delivery(step, rid, OTHER, "unconfirmed")["state"]["reason"] == "wrong-chat", "异人确认成功")
    check(delivery(step, rid, PEER, "ack")["id"] == rid, "原私聊确认失败")
    return rid


def after_restart(step, got, receipt):
    idle(step)
    delivery(step, receipt, PEER, "error")
    denied(step, "repeat", PEER, got["name"])


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="completed-", dir=work) as tmp:
        root = Path(tmp)
        lab = Lab(binary, root)
        phases = ("immediate", "elapsed", "presented")
        with tempfile.TemporaryDirectory(prefix="source-", dir=root) as source:
            base = Path(source)
            store = base / "presented"
            with lab.session(NORMAL, store) as step:
                key, got = complete(step, store)
                # Each copy freezes the same synthetic turn at a different instant.
                shutil.copytree(store, base / "immediate")
                step("advance", "flushed", seconds=3)
                shutil.copytree(store, base / "elapsed")
                offer = step("dispatch-peek", "outbox")
                check(offer["request"] == key["id"] and offer["parts"] == parts(got), offer)
            archives = []
            for phase in phases:
                original, folder = base / phase, base / (phase + "-host")
                before = tree(original)
                count = transfer(lab, "host-export", original, folder)
                files = tree(folder)
                check(tree(original) == before and len(files) == count, "导出修改了原会话或遗漏文件")
                archives.append(inspect(files, key, got, phase == "presented"))
                check(transfer(lab, "host-import", folder, root / phase) == count and tree(folder) == files,
                      "导入修改了主机目录")
            check(archives[0] == archives[1] == archives[2], "同一 ZIP 在三个时点的字节不同")
        check(not base.exists(), "原会话和中转目录未清理")
        print("1. 二号站打包一次，工作区显式取件。刚答复、等待三秒及首次预览后的普通目录均可恢复。")
        for phase, data in zip(phases, archives, strict=True):
            with lab.session(NORMAL, root / phase) as step:
                rid = deliver(step, got, data, phase == "presented")
            with lab.session(NORMAL, root / phase) as step:
                after_restart(step, got, rid)
        print("2. 未预览的答复恢复后重新观察文件，已预览的保留两条通知。每个独立会话仅原私聊可领取一次。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-completed-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
