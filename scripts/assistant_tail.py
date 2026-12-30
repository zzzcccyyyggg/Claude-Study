"""Migrate the last file offer after a confirmed assistant text, without replay."""

import base64
import hashlib
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_completed import after_restart, complete, parts
from assistant_handoff import BRIDGE, HOME, OUT
from assistant_multi_get import OTHER, denied
from assistant_replies import evidence
from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, INDEX, Lab, NORMAL, message
from results import delivery
from turns import transfer


def diagnosis():
    marker = "合成样本乙"
    group = dict(group="样本群", at=dict(self="助手", bubbles=[dict(side="L", text="@助手 " + marker)],
                                      copied="@助手\u2004" + marker))
    notify = dict(seconds=5, events=[dict(at_ms=10, body=marker, replaces=17),
                                     dict(at_ms=20, method="CloseNotification", id=17),
                                     dict(at_ms=30, body="[2条]")])
    redact = dict(texts=[marker, "密码为" + marker])
    return dict(group=group, samples=[marker], notify=notify, redact=redact)


def diagnose(step, store):
    before = tree(store)
    sample = diagnosis()
    step("diagnose", "error", diagnostic=sample)
    sample["redact"]["texts"].pop()
    report = step("diagnose", "diagnostic", diagnostic=sample)
    at, notify, redact = (report["group"]["at"], report["notify"], report["redact"])
    check(at["foundBubble"] and at["copyForm"]["separator"] == [8196], "群内提及分隔符变化")
    check(notify["ids"] == [17, 2] and notify["closed"] == [17] and notify["complete"] == 1
          and notify["merged"] == 1 and notify["released"] and notify["removed"], "通知计数或释放错误")
    check(redact["held"] == 0 and not redact["counts"]
          and "合成样本乙" not in json.dumps(report, ensure_ascii=False), "诊断输出不符合预期")
    step("diagnose", "error", diagnostic=dict(notify={}, notifications=[]))
    check(tree(store) == before, "诊断改写了原会话")


def inspect(files, got, prompt):
    check(HISTORY not in files and not json.loads(files[INDEX]).get("replay_only"), "普通导出依赖历史")
    pending, = json.loads(files[BRIDGE + "sendq.json"])
    check(pending["kind"] == "output" and pending["text"] == prompt and pending["to"] == PEER
          and "times" not in pending and "path" not in pending, "已确认的段落被重发或领取提示被改写")
    data = files[HOME + OUT + got["name"]]
    meta = json.loads(files["study/bridges/ws02.json"])
    output, = meta["outputs"]
    check(output["once"] and output["state"] == "offered" and output["owners"] == [PEER]
          and output["sha256"] == hashlib.sha256(data).hexdigest() and len(data) == got["size"],
          "迁移后文件或联系人变化")
    return data


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="tail-", dir=work) as temp:
        root = Path(temp)
        lab = Lab(binary, root)
        target = root / "restored"
        with tempfile.TemporaryDirectory(prefix="original-", dir=root) as source:
            base = Path(source)
            store, folder, relay = base / "store", base / "host", base / "relay"
            with lab.session(NORMAL, store) as step:
                key, got = complete(step, store)
                step("advance", "flushed", seconds=3)
                item = step("dispatch-peek", "outbox")
                answer, prompt = parts(got)
                check(item["request"] == key["id"] and item["parts"] == [answer, prompt], item)
                result = step("drain", "drained", id=item["id"], index=0, delivery=evidence(PEER, answer))
                check(result["status"] == "sent" and not result["done"] and result["delay_ms"] == 1500, result)
            lab.transfer("host-export", store, base / "early", False, reject=True)
            with lab.session(NORMAL, store) as step:
                diagnose(step, store)
                step("advance", "flushed", seconds=2)
                check(step("dispatch-peek", "outbox")["parts"] == [prompt], "重启后重新派发正文")
            original = tree(store)
            n = transfer(lab, "host-export", store, folder)
            files = tree(folder)
            check(tree(store) == original and len(files) == n, "原目录变化")
            data = inspect(files, got, prompt)
            check(transfer(lab, "host-import", folder, relay) == n and tree(folder) == files, "主机目录变化")
            bridge = base / "bridge"
            count = transfer(lab, "bridge-export", relay, bridge)
            check(transfer(lab, "bridge-import", bridge, target) == count, "通信区目录变化")
        check(not base.exists(), "恢复依赖原工作区")
        print("1. 二号站打包后，正文已确认。重启、只读诊断和两次普通目录迁移都保留了唯一的领取提示。")
        with lab.session(NORMAL, target) as step:
            live = step("runtime-status")
            check(not live["stations"] and "assistant" not in live, "迁移重新启动了算力站或助手")
            row = step("dispatch-peek", "notice")
            check(row["kind"] == "output" and row["to"] == PEER and row["parts"] == [prompt], row)
            sent = step("drain", "drained", id=row["id"], index=0, delivery=evidence(PEER, prompt))
            check(sent["status"] == "sent" and sent["done"], sent)
            step("advance", "flushed", seconds=2)
            step("dispatch-peek", "error")
            denied(step, "foreign", OTHER, got["name"])
            reply = message(step, "claim", PEER, "reply", text="/取 " + got["name"])
            check(reply["to"] == PEER and reply["attachment"]["name"] == got["name"]
                  and base64.b64decode(reply["attachment"]["data"], validate=True) == data,
                  "领取内容与原工作区文件不符")
            receipt = reply["receipt"]
            delivery(step, receipt, OTHER, "unconfirmed")
            delivery(step, receipt, PEER, "ack")
        with lab.session(NORMAL, target) as step:
            after_restart(step, got, receipt)
        print("2. 原私聊领取一次，字节一致。其他人无法领取或确认，重启后旧回执与重复领取均无效。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-tail-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
        print(f"通过 {count} 步，{sessions} 次独立启动。")
