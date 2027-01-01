"""Recover the two recipients of a group model error and preserve private reply time."""

import hashlib
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check, reply_notice
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, INDEX, Lab, NORMAL, message
from turns import transfer
from wechat_failure_compare import fail
from workers import GROUP, TITLE

MEMBER = "张三"
CHOICE = dict(agent="codex", model="picked", effort="high")


def roster(step, *, primary=PEER):
    contacts = [dict(name=primary)]
    if primary != PEER:
        contacts.append(dict(name=PEER))
    group = dict(name=GROUP, self="助手", members=[MEMBER, "李四"], **CHOICE)
    step("roster", roster=dict(contacts=contacts, groups=[group]))


def hint(step, request=""):
    row = step("dispatch-peek", "notice")
    check(row["kind"] == "model-hint" and row["to"] == PEER and (row.get("request") or "") == request
          and "attachment" not in row and len(row["parts"]) == 1
          and "[群「项目组」的 codex] 智能体说模型「picked」" in row["parts"][0], "提示未送回原主控私聊")
    return row


def migrate(lab, mode, src, dest):
    export = lab.cwd / ("export-" + mode)
    before = tree(src)
    count = transfer(lab, mode + "-export", src, export)
    files = tree(export)
    host = mode == "host"
    outer = INDEX if host else "snapshot.json"
    index = json.loads(files[outer])
    check(before == tree(src) and HISTORY not in files and not index.get("with_history")
          and not index.get("replay_only") and len(files) == count, "普通迁移改写了来源或依赖历史")
    check(index["sha256"] == {k: hashlib.sha256(v).hexdigest() for k, v in files.items() if k != outer},
          "目录清单不一致")
    meta = json.loads(files["study/bridges/ws02.json"]) if host else index
    item, = json.loads(files[("home/ws02/" if host else "") + ".wxbridge/sendq.json"])
    (nid, link), = meta["group_model_hints"].items()
    check(item == dict(id=nid, text=item["text"], to=PEER) and link["to"] == PEER
          and link["peer"] == GROUP and link["slot"] == "g1" and link["to_slot"] == "1"
          and link["member"] == MEMBER and link["self"] == "助手" and link["agent"] == "codex"
          and link["choice"] == CHOICE and link["work"] == "ws01" and link["comm"] == "ws02"
          and link["binding"], "提示的原群、模型、成员、主控或工作区缺失")
    check(transfer(lab, mode + "-import", export, dest) == count and tree(export) == files, "导入修改了来源清单")
    return item, link


def group_cases(lab):
    src, host, bridge = (lab.cwd / name for name in ("original", "host", "bridge"))
    with lab.session(NORMAL, src) as step:
        roster(step)
        request = message(step, "question", TITLE, "forward", sender=MEMBER, text="@助手 确认任务")
        step("act", "completed", id=request["id"], answer="Unknown model")
        body = step("dispatch-peek", "outbox")
        check(body["to"] == GROUP and body["parts"] == [MEMBER + "：Unknown model"], "群答复丢失发话人")
        step("ack", id=body["id"])
        old = hint(step, request["id"])
    first = migrate(lab, "host", src, host)
    second = migrate(lab, "bridge", host, bridge)
    check(first == second and first[0]["text"] == old["parts"][0], "二次迁移改变提示或归属")
    with lab.session(NORMAL, host) as step:
        row = hint(step)
        roster(step, primary="接班人")
        step("ack", "error", id=row["id"])
        step("dispatch-peek", "error")
        roster(step)
    with lab.session(NORMAL, host) as step:
        step("dispatch-peek", "error")
    with lab.session(NORMAL, bridge) as step:
        current = hint(step)
        check(current["parts"] == old["parts"] and current["id"] != old["id"], "未换发新回执或正文变化")
        step("ack", "error", id=old["id"])
        fail(step, current["id"], False)
        step("unsent", "error", id=current["id"])
    with lab.session(NORMAL, bridge) as step:
        fail(step, current["id"], True)
        saved = step("unsent", id=current["id"])
        entry, = step("archive-list", mode="unsent")["entries"]
        check(saved["text"] == old["parts"][0] and saved["to"] == PEER and entry["id"] == current["id"],
              "提示未归档到主控")
        note = step("dispatch-peek", "notice")
        text, = note["parts"]
        check(note["to"] == PEER and GROUP not in text and "picked" not in text
              and "unsent/" + entry["name"] in text, "失败说明带有原群内容或归属不符")
        step("ack", id=note["id"])
    with lab.session(NORMAL, bridge) as step:
        step("dispatch-peek", "error")
        check(step("archive-list", mode="unsent")["entries"] == [entry], "重开出现重复归档")


def private_clock(lab):
    state = lab.cwd / "private"

    def say(step, key, text, expected):
        reply = message(step, key, PEER, "reply", text=text)
        check(expected in reply["text"], "切换模型改变了最后答复时间或回执")
        reply_notice(step, PEER, reply["text"])

    two = "上次答复：2 分钟前"
    with lab.session(NORMAL, state) as step:
        task = message(step, "begin", PEER, "forward", text="@codex 核对数据")
        step("act", "completed", id=task["id"], answer="已完成")
        step("ack", id=step("dispatch-peek", "outbox")["id"])
        step("advance", "flushed", seconds=120)
        say(step, "before", "/状态", two)
        say(step, "choose", "/模型 picked", "已换成")
        say(step, "after", "/状态", two)
    with lab.session(NORMAL, state) as step:
        say(step, "reopened", "/状态", two)
        say(step, "default", "/模型 默认", "已回到管理页面里的设置")
        say(step, "reset", "/状态", two)
        step("advance", "flushed", seconds=60)
        say(step, "later", "/状态", "上次答复：3 分钟前")


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="group-hints-", dir=root) as tmp:
        lab = Lab(binary, Path(tmp))
        group_cases(lab)
        private_clock(lab)
        print("群答复与主控私聊提示分开发送，连续迁移后归属不变。私聊切换模型、重开和恢复默认均保留上次答复时间。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-group-hints-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        events, sessions = exercise(binary, root)
    print(f"通过 {events} 次交互和 {sessions} 个外层会话，临时目录已清理。")
