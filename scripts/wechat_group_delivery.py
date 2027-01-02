"""Check group notice failures against the archived bridge with synthetic data.

No real UI, account, assistant or sender is used. Only verified methods and
fixed in-memory dependencies take part on the reference side. The station
side uses local offline JSON lines and fresh temporary host directories.
"""

import argparse
import json
import os
from pathlib import Path
import sys
import tempfile
import time
from types import SimpleNamespace

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check
from demo import build
from host_files import Lab, NORMAL
from wechat_failure_compare import fail, reference
import wechat_group_mention as mention
import wechat_group_restart as restart
from wechat_source_compare import extract


def rules():
    clock = SimpleNamespace(strftime=lambda fmt, t: "20231114-221320", localtime=lambda now: now)
    rule = extract("bridge.py", "drain _send_failed _tell", "SEND_TRIES", owner="Bridge",
                   time=clock, OSError=OSError, Exception=Exception)
    check(rule.SEND_TRIES == 2, "原版重试次数有变化")
    return rule


def original(rule, item):
    # Both warnings already target a private chat. A subsequent failure
    # message therefore has neither a group prefix nor the original text.
    entry = dict(item, id="abcdef123456")
    calls = []
    bridge = SimpleNamespace(state="running", paused=lambda: True,
                             outbox=SimpleNamespace(peek=lambda: entry),
                             pacer=SimpleNamespace(wait=lambda: 0), _drain_one=calls.append)
    # The real screen operation is not selected. Check only its entry gate.
    rule.drain(bridge)
    check(not calls, "原版人工模式下仍进入发送")
    bridge.paused = lambda: False
    rule.drain(bridge)
    check(calls == [entry], "原版恢复自动后未选中原消息")
    writes, replies = reference(rule, entry, group=False, write_error=False)
    if "kind" in item:
        check(item["kind"] == "notice" and not writes and not replies, "群中断不应存档或追加说明")
        return None
    (folder, name, text), = writes
    (to, kind, body), = replies
    check(folder == "unsent" and text == item["text"] and kind == "notice" and to == item["to"]
          and "~/.wxbridge/unsent/" + name in body, "原版提及存档或私聊说明有误")
    check(reference(rule, dict(id="abcdef654321", kind=kind, to=to, text=body),
                    group=False, write_error=False) == ([], []), "原版失败说明递归补发")
    return name, body


def archives(step, note, count):
    entries = step("archive-list", mode="unsent")["entries"]
    check(len(entries) == step("delivery-status")["unsent"] == count, "未送达数量或可见性有误")
    if not count:
        step("unsent", "error", id=note["id"])
        return
    record, = entries
    check(record["folder"] == "unsent" and record["index"] == 0 and record["id"] == note["id"]
          and record["to"] == note["to"] and "text" not in record, "存档索引丢失原收件人或编号")
    for saved in (step("unsent", id=note["id"]), step("archive-read", id=record["name"])):
        check(saved["to"] == note["to"] and saved["text"] == note["parts"][0], "未保留提及提醒原文")
    return record


def rejected(step, receipt):
    step("ack", "error", id=receipt)
    step("drain", "error", id=receipt, delivery=[dict(title="其他会话")])


def compared(lab, state, item, expected, prior="", problems=()):
    kind = "restarted" if expected is None else "mention-off-screen"
    with lab.session(NORMAL, state) as step:
        note = step("dispatch-peek", "notice")
        check(note["kind"] == kind and note["parts"] == [item["text"]] and note["to"] == item["to"]
              and note["id"] and note["id"] != prior, "待发类型、正文、收件人或迁移编号错误")
        if prior:
            rejected(step, prior)
        fail(step, note["id"], False)
        archives(step, note, 0)
        step("mode", mode="manual", seq=11)
        step("dispatch-peek", "error")
        rejected(step, note["id"])
    with lab.session(NORMAL, state) as step:
        check(step("mode-status")["mode"] == "manual", "重开提前恢复自动模式")
        rejected(step, note["id"])
        step("mode", mode="auto", seq=12)
        check(step("dispatch-peek", "notice") == note, "暂停后待发内容或收件人变化")
        fail(step, note["id"], True)
    with lab.session(NORMAL, state) as step:
        rejected(step, note["id"])
        check(step("delivery-status")["problems"] == [*problems, "send-failed"], "失败记录重复或遗漏")
        record = archives(step, note, int(expected is not None))
        if expected:
            name, text = expected
            # The offline archive uses a local sequence and a logical path.
            body = text.replace("~/.wxbridge/unsent/" + name, "unsent/" + record["name"])
            issue = step("dispatch-peek", "notice")
            check(issue["kind"] == "delivery-issue" and issue["id"] != note["id"]
                  and issue["to"] == note["to"] and issue["parts"] == [body], "失败说明正文或归属不符")
            fail(step, issue["id"], False)
        else:
            step("dispatch-peek", "error")
    if expected:
        with lab.session(NORMAL, state) as step:
            check(step("dispatch-peek", "notice") == issue, "重开时重复或替换失败说明")
            fail(step, issue["id"], True)
            rejected(step, issue["id"])
            step("unsent", "error", id=issue["id"])
    with lab.session(NORMAL, state) as step:
        step("dispatch-peek", "error")
        rejected(step, note["id"])
        check(step("delivery-status")["problems"] == [*problems, *(["send-failed"] * (1 + bool(expected)))],
              "重开时重复处理已结束的失败")
        check(archives(step, note, int(expected is not None)) == record, "重开后旧存档变化")
        status = step("status")
        check(not status["pending"] and not status["notices"], "失败后触发任务或重复补发")
        if expected:
            # Replacing the admin must not transfer or revive their archive.
            mention.roster(step, primary=restart.PRIMARY)
            step("archive-read", "error", id=record["name"])
            archives(step, note, 0)
            mention.roster(step)
    if expected:
        with lab.session(NORMAL, state) as step:
            step("dispatch-peek", "error")
            step("archive-read", "error", id=record["name"])
            archives(step, note, 0)


def exercise(binary, work):
    lab = Lab(binary, work)
    rule = rules()
    files = restart.fixture(lab)
    now = int(time.time())
    marker = dict(t=now - 10, text="核对数据")
    files[restart.MARKER] = restart.packed(marker)
    notes, sent = restart.original(restart.source_rules(), json.loads(files[restart.CONTACTS]), marker, now)
    item, = sent
    check(notes == ["restarted"] and item.get("kind") == "notice", "原文群中断种类错误")
    expected = original(rule, item)
    current = restart.import_raw(lab, "restart", files)
    with lab.session(NORMAL, current) as step:
        first = restart.pending(step, notes, sent)
    cold = restart.ordinary(lab, current, "restart", sent)
    compared(lab, current, item, expected, problems=notes)
    compared(lab, cold, item, expected, prior=first["id"])

    prior, visible, via, _ = mention.CASES["missed"]
    source = mention.original(mention.rules(), prior, visible, via)
    item, = source[2]
    check("kind" not in item and item["text"] == mention.TEXT, "原文提及意外增加了消息类型")
    expected = original(rule, item)
    current = lab.cwd / "mention"
    with lab.session(NORMAL, current) as step:
        first = mention.screens(step, prior, visible, via, source)
    cold = mention.migrate(lab, "host", current, source[2])
    compared(lab, current, item, expected)
    compared(lab, cold, item, expected, prior=first["id"])
    print("群中断和屏外提及各核对原会话及普通迁移。中断失败不归档，提及只存一次，失败说明不会递归补发。")
    return lab.count, lab.sessions


def run(binary):
    with tempfile.TemporaryDirectory(prefix="offline-group-delivery-") as tmp:
        return exercise(Path(binary).resolve(strict=True), Path(tmp).resolve())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--station", type=Path, help="使用已编译的本项目离线 station 程序")
    args = parser.parse_args()
    if args.station:
        count, sessions = run(args.station)
    else:
        with tempfile.TemporaryDirectory(prefix="offline-group-delivery-build-") as tmp:
            binary = Path(tmp).resolve() / ("station.exe" if os.name == "nt" else "station")
            build(binary)
            count, sessions = run(binary)
    print(f"通过 {count} 次离线交互、{sessions} 个会话进程。临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
