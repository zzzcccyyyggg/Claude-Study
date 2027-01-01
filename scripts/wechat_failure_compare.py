"""Compare failed WeChat text records with the archived dispatcher offline.

Only the two named Python methods run, with a fixed clock and memory stores.
The station sees synthetic queue files and mismatched titles via local pipes.
"""

import json
import os
from pathlib import Path
import sys
import tempfile
from types import MethodType, SimpleNamespace

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))
from bootstrap import check
from demo import build
from host_files import Lab, NORMAL
from turns import transfer
from wechat_source_compare import extract


def reference(rule, item, group, write_error):
    writes, notices, removed, problems = [], [], [], []

    def save(folder, name, text):
        if write_error:
            raise OSError("synthetic archive failure")
        writes.append((folder, name, text))

    def recipient(name, is_group=False):
        def put(text, kind=None):
            notices.append((name, kind, text))
        return SimpleNamespace(name=name, is_group=is_group, outbox=SimpleNamespace(put=put))

    owner = recipient(item["to"], group)
    bridge = SimpleNamespace(send_fails=0, store=SimpleNamespace(write_text=save),
                             outbox=SimpleNamespace(done=removed.append), _note=problems.append,
                             log=lambda *args: None, wall=lambda: 1700000000, admin=recipient("主控"),
                             _by_name=lambda to: owner if to == owner.name else None)
    bridge._tell = MethodType(rule._tell, bridge)
    # The switch failure never asks a desktop adapter for a diagnosis.
    rule._send_failed(bridge, item, "switch")
    check(not (writes or notices or removed or problems), "原版首次失败提前结束")
    rule._send_failed(bridge, item, "switch")
    check(removed == [item["id"]] and problems == ["send-failed"], "原版失败记录不一致")
    plain = item.get("kind") not in ("notice", "ack")
    check(len(writes) == int(plain and not write_error) and len(notices) == int(plain), "原版存档数量不符")
    if writes:
        folder, name, text = writes[0]
        check(folder == "unsent" and name.endswith("-abcdef.txt") and text == item["text"], "原版存档正文错误")
    if notices:
        to, kind, text = notices[0]
        check(kind == "notice" and to == ("主控" if group else item["to"]), "原版提示归属错误")
        check(("全文也没能存下来" in text) == write_error and item["text"] not in text, "原版提示内容错误")
    return writes, notices


def fail(step, receipt, last):
    result = step("drain", "drained", id=receipt, delivery=[dict(title="其他会话")])
    check(result["status"] == ("failed" if last else "retry") and result["done"] == last
          and result["delay_ms"] == 0 and result["reason"] == "switch", "站端重试次序错误")


def compare(lab, root, item, expected):
    source, current, copy, restored = (root / part for part in ("source", "current", "copy", "restored"))
    roster = dict(contacts=[dict(name="主控"), dict(name="乙方")],
                  groups=[dict(name="合成组", self="助手", agent="codex", members=["甲"])])
    for key, data in {"control/contacts.json": roster, ".wxbridge/sendq.json": [item]}.items():
        file = source / key
        file.parent.mkdir(parents=True, exist_ok=True)
        file.write_text(json.dumps(data, ensure_ascii=False), encoding="utf-8")
    transfer(lab, "bridge-import", source, current)
    transfer(lab, "bridge-export", current, copy)
    check(json.loads((copy / ".wxbridge/sendq.json").read_bytes()) == [item], "普通导出改变了待发类型或内容")
    transfer(lab, "bridge-import", copy, restored)
    with lab.session(NORMAL, restored) as step:
        message = step("dispatch-peek", "notice")
        check(message["to"] == item["to"] and message["parts"] == [item["text"]], "待发归属错误")
        fail(step, message["id"], False)
        step("unsent", "error", id=message["id"])
    with lab.session(NORMAL, restored) as step:
        fail(step, message["id"], True)
    with lab.session(NORMAL, restored) as step:
        writes, notices = expected
        status = step("delivery-status")
        check(status["problems"] == ["send-failed"] and status["unsent"] == len(writes), "失败计数不符")
        entries = step("archive-list", mode="unsent")["entries"]
        check(len(entries) == len(writes), "未送达记录数量不符")
        if notices:
            (folder, name, body), = writes
            entry, = entries
            check(entry["folder"] == folder and entry["id"] == message["id"] and entry["index"] == 0
                  and entry["to"] == item["to"], "存档绑定错误")
            saved = step("unsent", id=message["id"])
            check(saved["to"] == item["to"] and saved["text"] == body, "站端未保留原文")
            to, _, text = notices[0]
            # Offline archives use a local sequence, not a deployment path.
            shown = text.replace("~/.wxbridge/unsent/" + name, "unsent/" + entry["name"])
            issue = step("dispatch-peek", "notice")
            check(issue["kind"] == "delivery-issue" and issue["to"] == to
                  and issue["parts"] == [shown], "说明内容或收件人不一致")
            fail(step, issue["id"], False)
            fail(step, issue["id"], True)
            check(step("delivery-status")["unsent"] == 1, "说明失败后重复归档")
        else:
            step("unsent", "error", id=message["id"])
        step("dispatch-peek", "error")


def exercise(binary, root):
    clock = SimpleNamespace(strftime=lambda fmt, t: "20231114-221320", localtime=lambda now: now)
    rule = extract("bridge.py", "_send_failed _tell", "SEND_TRIES", owner="Bridge", OSError=OSError, time=clock)
    lab = Lab(binary, root)
    for group in (False, True):
        for kind in (None, "answer", "notice", "ack"):
            item = dict(id="abcdef123456", target="codex", to="合成组" if group else "乙方",
                        text="甲：核对完毕" if group else "[codex] 核对完毕")
            if kind is not None:
                item["kind"] = kind
            expected = reference(rule, item, group, False)
            reference(rule, item, group, True)  # archive I/O fault is Python-only
            with tempfile.TemporaryDirectory(prefix="failed-text-", dir=root) as tmp:
                compare(lab, Path(tmp), item, expected)
    return lab.count, lab.sessions


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="offline-failure-") as folder:
        root = Path(folder).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(json.dumps(dict(source_cases=16, paired_cases=8, interactions=count, sessions=sessions)))
