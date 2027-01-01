"""Import two indistinguishable native histories and review possible replies offline."""

import hashlib
import json
import os
from pathlib import Path
import re
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))
from bootstrap import check
from bridge_files import tree
from demo import build
from host_files import Lab, NORMAL
from turns import transfer
from wechat_reply_window import trace
from wechat_source_compare import extract


def native_inputs(splitter, group, parts, times):
    sent = trace(splitter, group, parts, times, True)
    pending = trace(splitter, group, parts, times, False)
    check(sent == pending and len(sent) == 3, "两个中断点的原版文件未能复现相同内容")
    roster = dict(contacts=[dict(name="主控", agent="codex")],
                  groups=[dict(name="合成组", agent="codex", self="助手", members=["甲"])])
    files = {"control/contacts.json": json.dumps(roster, ensure_ascii=False).encode()}
    for key, data in sent.items():
        prefix = "peers/g1/" if group and key != "sendq.json" else ""
        files[".wxbridge/" + prefix + key] = data
    return files


def review(step, group, parts):
    waiting, = step("assistant-status", mode="collect")["items"]
    thread = "ext-codex-g1" if group else "ext-codex"
    check(waiting["thread"] == thread and waiting["next"] == "wait" and waiting["position"] == 1
          and waiting["agent"] == "codex" and waiting["handle"] == "term_synthetic"
          and not waiting["can_compute"] and not waiting["has_result"], "原待收取请求没有保留")
    expected = dict(id=waiting["id"], reason="possible-repeat", thread=thread,
                    agent="codex", same_route_rows=parts)
    for _ in range(2):
        answer = step("assistant-status", mode="review")
        check(answer == dict(action="assistant-status", mode="review", items=[expected]),
              "复核状态多报了个人信息或未保留候选计数")
    check(step("assistant-status", mode="collect")["items"] == [waiting],
          "查看复核标记改变了原有收取凭据")
    return expected


def exported(files, source, group, parts):
    index = json.loads(files["snapshot.json"])
    check(index["sha256"] == {k: hashlib.sha256(v).hexdigest() for k, v in files.items()
                              if k != "snapshot.json"}, "导出校验清单有误")
    for path, raw in source.items():
        if not path.startswith(".wxbridge/"):
            continue
        expected = json.loads(raw)
        if path == ".wxbridge/sendq.json":
            # Native rows omit kind. The offline export makes the inferred
            # value explicit. All other fields must survive unchanged.
            kind = "answer" if group and parts == 3 else "notice"
            expected = [dict(row, kind=kind) for row in expected]
        check(json.loads(files[path]) == expected, "待收取请求、原答复或会话时间改变")
    rows = json.loads(source[".wxbridge/sendq.json"])
    labels = [dict(id=row["id"], slot="g1", peer="合成组", member="甲", target="codex",
                   part=i, total=parts) for i, row in enumerate(rows, 1)] if group and parts == 3 else []
    check(index.get("group_parts", []) == labels, "群聊的成员或分段标记发生改变")
    return rows


def one(lab, root, splitter, group, parts, times):
    raw = native_inputs(splitter, group, parts, times)
    source, current, snapshot, restored = (root / n for n in ("native", "current", "copy", "restored"))
    for name, content in raw.items():
        path = source / name
        path.parent.mkdir(exist_ok=True, parents=True)
        path.write_bytes(content)
    check(transfer(lab, "bridge-import", source, current) == len(raw), "原版输入数量有误")
    before = tree(current)
    with lab.session(NORMAL, current) as step:
        expected = review(step, group, parts)
    check(tree(current) == before and tree(source) == raw, "只读复核写入了原目录或会话")
    count = transfer(lab, "bridge-export", current, snapshot)
    copy = tree(snapshot)
    check(len(copy) == count, "复核后导出不完整")
    rows = exported(copy, raw, group, parts)
    check(transfer(lab, "bridge-import", snapshot, restored) == count, "迁移后丢失文件")
    with lab.session(NORMAL, restored) as step:
        check(review(step, group, parts) == expected, "重启后待复核对象改变")
        for i, row in enumerate(rows, 1):
            # Only acknowledge the generated local row. Do not collect
            # the ambiguous pending request or start a real assistant.
            note = step("dispatch-peek", "notice")
            check(not note.get("request") and note["to"] == row["to"] and note["parts"] == [row["text"]]
                  and "attachment" not in note, "把同文答复错误绑定到了待收取请求")
            step("ack", id=note["id"])
            step("ack", "error", id=note["id"])
            expected = dict(expected, same_route_rows=parts-i)
            check(step("assistant-status", mode="review")["items"] == [expected],
                  "确认一段后待复核请求或余量错误")
        step("dispatch-peek", "error")
    with lab.session(NORMAL, restored) as step:
        check(review(step, group, 0) == expected, "待发清空后错误取消了待收取任务")
    check(tree(snapshot) == copy and tree(source) == raw, "迁移过程更改了输入副本")


def exercise(binary, root):
    lab = Lab(binary, root)
    splitter = extract("reply.py", "split strip_process _cut", "LIMIT MAX_PARTS _IMG _PROCESS _BLANKS", re=re)
    for group in (False, True):
        for parts in (1, 3):
            for times in (False, True):
                with tempfile.TemporaryDirectory(prefix="review-", dir=root) as tmp:
                    one(lab, Path(tmp), splitter, group, parts, times)
        name = "群聊" if group else "私聊"
        print(f"{name}四对原版中断状态已核对。只读复核不写入会话，重启后按原顺序保留每一段。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-review-") as folder:
        root = Path(folder).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个会话，临时目录已清理。")
