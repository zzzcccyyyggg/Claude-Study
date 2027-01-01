"""Open v0.1.72 offline histories with both the pinned Windows build and current code."""

import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_folder import SECOND
from assistant_pc import pc, submit_message
from assistant_query_cells import SOURCE
from assistant_tables import setup, take_csv
from bootstrap import check, reply_notice
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL, message
from upgrade_v71 import history
from wechat_failure_compare import fail
from wechat_hint_transfer import MEMBER, hint, roster
from workers import GROUP, TITLE

V72 = "02f8373900143c4bec539c19531972c7e5c1fdb0cc486bb4314d947d95f7c44f"


def unchanged(store, prefix):
    events = history(store / "session.json")
    check(prefix and all(e["Revision"] == 42 for e in prefix), "原始记录版本不符")
    check(events[:len(prefix)] == prefix and len(events) > len(prefix)
          and all(e["Revision"] >= 43 for e in events[len(prefix):]), "旧事件发生变化或未以新版续写")


def fork(source):
    branch = source.with_name(source.name + "-copy")
    shutil.copytree(source, branch)
    return branch, history(source / "session.json")


def group_upgrade(old, current):
    state = old.cwd / "group"
    with old.session(NORMAL, state) as step:
        roster(step)
        task = message(step, "ask", TITLE, "forward", sender=MEMBER, text="@助手 确认任务")
        step("act", "completed", id=task["id"], answer="Unknown model")
        body = step("dispatch-peek", "outbox")
        check(body["to"] == GROUP and body["parts"] == [MEMBER + "：Unknown model"], "原群答复有误")
        step("ack", id=body["id"])
        old_hint = hint(step, task["id"])
        receipt = old_hint["id"]
        fail(step, receipt, False)
    copy, prefix = fork(state)
    with old.session(NORMAL, copy) as step:
        fail(step, receipt, True)
        step("unsent", "error", id=receipt)
    with current.session(NORMAL, copy) as step:
        step("unsent", "error", id=receipt)
        step("dispatch-peek", "error")
    with current.session(NORMAL, state) as step:
        fail(step, receipt, True)
        saved = step("unsent", id=receipt)
        check(saved["text"] == old_hint["parts"][0] and saved["to"] == PEER, "升级后丢失主控私聊提示")
        note = step("dispatch-peek", "notice")
        check(note["to"] == PEER and "unsent/" in note["parts"][0] and GROUP not in note["parts"][0],
              "升级后的失败提示泄露原群或未告知存档")
        step("ack", id=note["id"])
    unchanged(state, prefix)
    with current.session(NORMAL, state) as step:
        step("dispatch-peek", "error")
        item, = step("archive-list", mode="unsent")["entries"]
        check(item["id"] == receipt, "升级后缺少原提示存档")


def private_upgrade(old, current):
    state = old.cwd / "private"
    with old.session(NORMAL, state) as step:
        task = message(step, "answered", PEER, "forward", text="@codex 核对数据")
        step("act", "completed", id=task["id"], answer="已完成")
        step("ack", id=step("dispatch-peek", "outbox")["id"])
        step("advance", "flushed", seconds=120)
    copy, prefix = fork(state)
    for writer, store, expected in ((old, copy, "还没有"), (current, state, "2 分钟前")):
        with writer.session(NORMAL, store) as step:
            change = message(step, "switch", PEER, "reply", text="/模型 picked")
            check("已换成" in change["text"], "模型未切换")
            reply_notice(step, PEER, change["text"])
        with current.session(NORMAL, store) as step:
            status = message(step, "check", PEER, "reply", text="/状态")
            check("上次答复：" + expected in status["text"], "升级改变了旧时钟或丢失新时钟")
            reply_notice(step, PEER, status["text"])
    unchanged(state, prefix)


def table_upgrade(old, current):
    state = old.cwd / "table"

    def count(step):
        setup(step)
        files = {"统计.json": json.dumps(SOURCE, ensure_ascii=False).encode()}
        key, paths = submit_message(step, "codex", files, "统计有值的备注数")
        args = [*SECOND, "run", "表格查询", *paths, "SELECT count(*) AS 全部, count(备注) AS 有值 FROM 表"]
        return key, pc(step, key, args, "completed"), args

    with old.session(NORMAL, state) as step:
        result = count(step)
    copy, prefix = fork(state)
    for reader, store in ((old, copy), (current, state)):
        with reader.session(NORMAL, store) as step:
            check(not step("runtime-status")["stations"], "历史重放时重启了算力站")
            _, raw = take_csv(step, result)
            check(raw == "全部,有值\n3,1\n".encode(), "历史成果被重新计算")
    unchanged(state, prefix)
    with current.session(NORMAL, old.cwd / "new") as step:
        _, fresh = take_csv(step, count(step))
        check(fresh == "全部,有值\n3,2\n".encode(), "新版未按新规则计数")


def exercise(binary, root, previous):
    if os.name != "nt":
        raise RuntimeError("旧版程序对照仅支持 Windows x64")
    old_path = root / "station-v72.exe"
    payload = previous.read_bytes()
    check(hashlib.sha256(payload).hexdigest() == V72, "只接受本项目已核验的 v0.1.72 Windows x64 离线体验包")
    old_path.write_bytes(payload)
    old, current = Lab(old_path, root), Lab(binary, root)
    group_upgrade(old, current)
    private_upgrade(old, current)
    table_upgrade(old, current)
    return old.count + current.count, old.sessions + current.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--v72-station", type=Path, required=True, help="本项目 v0.1.72 Windows x64 体验包的 station.exe")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="offline-upgrade-") as tmp:
        root = Path(tmp).resolve()
        binary = root / "station.exe"
        build(binary)
        count, sessions = exercise(binary, root, args.v72_station)
    print("v0.1.72 旧存档中的群提示、上次答复时间和已生成的统计表保持原状，新操作采用新版规则。")
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
