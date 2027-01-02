"""Compare synthetic assistant echoes with the archived extraction rules and local station."""

import argparse
import base64
from dataclasses import dataclass
import hashlib
import json
from pathlib import Path
import re
import sys
import tempfile
import unicodedata

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check
from demo import build
from host_files import Lab, NORMAL, message
from workers import GROUP, TITLE, verify


@dataclass(frozen=True)
class Case:
    tag: str
    sent: str
    echo: str
    answer: str
    agent: str = "codex"
    group: bool = False
    changed: bool = True

    def prompt(self):
        return ("张三：" if self.group else "") + self.sent

    def before(self):
        if self.agent == "claude":
            return ["❯", "⏵⏵ auto mode on (shift+tab to cycle)"]
        return ["› Ask Codex to do anything", "90% context left"]

    def lines(self, *, empty=False):
        bullet = "● " if self.agent == "claude" else "• "
        old = bullet + "上一问回放 data/transfer/out/上一问.txt"
        # One case exercises the reference's multiset fallback after the
        # prompt has scrolled off. In all others there is a previous answer.
        lines = [old, *self.echo.split("\n")] if self.echo else self.before()
        if not empty:
            lines.append(bullet + self.answer)
        return lines + self.before() if self.echo else lines

    def expected(self):
        return [("张三：" if self.group else f"[{self.agent}] ") + self.answer]


CASES = (
    Case("circles", "比较①和②", "› 比较1和2", "① 和 ② 是两个项目。"),
    Case("unit", "单价25㎏", "❯ 单价25kg", "总重 25㎏。", "claude"),
    Case("second", "请核对\n数量③份", "› 请核对\n数量3份", "数量③份，核对完毕。"),
    Case("group", "报告Ⅳ已出", "› 张三：报告IV已出", "报告Ⅳ已出，正文保留。", group=True),
    Case("composed", "cafe\u0301价格", "❯ CAFÉ 价格", "cafe\u0301 和 café。", "claude"),
    Case("hangul", "韩文가", "› 韩文가", "保留原字形 가 和 가。"),
    Case("lower", "统计ΟΣ", "› 统计ος", "中文和 ΟΣ。"),
    Case("dot", "İ份", "› i\u0307份", "İ 和 i 的区别。"),
    Case("cut40", "单位㎏" + "字"*39, "› 单位kg" + "字"*36 + "…", "边界仍可对齐。"),
    Case("loose", "日报①", "日报1", "完成日期核对。"),
    Case("wait", "任务②", "› 任务2", "迟到的答复，见 data/transfer/out/本轮.txt"),
    Case("same", "比较①和②", "› 比较①和②", "比较①和②", changed=False),
    Case("ascii", "报价ＡＢＣ", "› 报价abc", "保留 ＡＢＣ。", changed=False),
    Case("gone", "请核对汇总", "", "提问已经滚出画面。", changed=False),
)


def compare_source():
    # The shared loader verifies file length and SHA-256 against the archive
    # manifest and compiles only the named constants and pure functions.
    from wechat_source_compare import extract
    common = extract("common.py", "squash", "_ZERO_WIDTH", re=re, unicodedata=unicodedata)
    screen = extract("screen_diff.py", "_clean_line _is_chrome _find_prompt _new_lines extract "
                     "_indent _segments _dedent _is_tool _drop_lines _only_words",
                     "_BOX _ONLY_BOX _EDGE _SPINNER CHROME _PROMPT BULLETS _TOOL_HEAD "
                     "_TOOL_HEAD_WITH_RESULT _RESULT_MARK _CLAUSE _COLLAPSED _TIP", re=re,
                     squash=common.squash)
    screen.CHROME["default"] = screen.CHROME["claude"] + screen.CHROME["codex"]
    reply = extract("reply.py", "_cut split", "LIMIT MAX_PARTS")
    for case in CASES:
        text = screen.extract(case.before(), case.lines(), case.prompt(), case.agent)
        parts, overflow = reply.split(text, case.agent, who="张三" if case.group else None)
        check(not overflow and text == case.answer and parts == case.expected(), (case.tag, text, parts))
        if case.tag == "wait":
            check(not screen.extract(case.before(), case.lines(empty=True), case.prompt(), case.agent),
                  "原版空屏取到了提问")


def records(store):
    raw = base64.b64decode(json.loads((store / "session.json").read_bytes())["snapshot"], validate=True)
    check(hashlib.sha256(raw[32:]).digest() == raw[:32], "会话摘要不符")
    return json.loads(raw[32:])["Events"]


def frame(step, case, task, kind, expected, **result):
    data = dict(kind=kind)
    if kind not in ("open", "list", "create"):
        data["handle"] = "term_" + case.tag
    if result:
        data["envelope"] = dict(ok=True, result=result)
    state = step("backend", id=task["id"], backend=data)["state"]
    check(state["next"] == expected and not any("echo" in k.lower() for k in state),
          (case.tag, kind, state))
    return state


def send(step, case):
    if case.group:
        task = message(step, case.tag, TITLE, "forward", text="@助手 " + case.sent, sender="张三")
    else:
        task = message(step, case.tag, "主控", "forward", text="@" + case.agent + " " + case.sent)
    check(task["agent"] == case.agent and task["peer"] == (GROUP if case.group else "主控")
          and task["body"] == case.prompt() and task["position"] == 1, task)
    frame(step, case, task, "open", "list")
    frame(step, case, task, "list", "create", terminals=[])
    frame(step, case, task, "create", "before", pane=dict(handle="term_" + case.tag))
    frame(step, case, task, "before", "idle", terminal=dict(source="screen", tail=case.before()))
    frame(step, case, task, "idle", "send", wait=dict(satisfied=True, status="running"))
    frame(step, case, task, "send", "wait", send=dict(accepted=True, prompt=dict(stages=["turn_started"])))
    return task


def receive(step, case, task, *, empty=False):
    frame(step, case, task, "wait", "after", wait=dict(satisfied=True, status="running"))
    data = dict(source="screen", tail=case.lines(empty=empty))
    state = frame(step, case, task, "after", "wait" if empty else "completed", terminal=data)
    if empty:
        check(state["delay"] == 3, state)
        step("peek", "error")


def deliver(step, case, task, *, old=False):
    body = step("dispatch-peek", "outbox")
    want = case.expected()
    if old:
        want = ["[codex] 上一问回放 data/transfer/out/上一问.txt\n› 比较1和2\n" + case.answer]
    check(body["parts"] == want and body["to"] == task["peer"] and body["request"] == task["id"]
          and not body.get("attachment"), (case.tag, body))
    if case.group:
        verify(step, body, "主控", False)
    verify(step, body, TITLE if case.group else "主控", True)
    if old or case.tag == "wait":
        note = step("dispatch-peek", "notice")
        check(note["to"] == "主控" and ("上一问.txt" if old else "本轮.txt") in note["parts"][0]
              and not note.get("attachment"), note)
        verify(step, note, "主控", True)
    step("dispatch-peek", "error")


def check_flags(store, count, prefix=()):
    rows = records(store)
    marked = [r for r in rows if r.get("UnicodeEcho")]
    check(len(marked) == count and all(r["Request"]["op"] == "backend" and
          r["Request"]["backend"]["kind"] == "after" for r in marked), "误标或漏标回显事件")
    check(rows[:len(prefix)] == list(prefix), "历史前缀改变")
    return rows


def exercise(binary, work):
    lab = Lab(binary, work)
    for case in CASES:
        store = work / ("echo-" + case.tag)
        with lab.session(NORMAL, store) as step:
            task = send(step, case)
            if case.tag == "wait":
                receive(step, case, task, empty=True)
            else:
                receive(step, case, task)
        if case.tag == "wait":
            with lab.session(NORMAL, store) as step:
                step("advance", "flushed", seconds=3)
                receive(step, case, task)
        expected = int(case.changed) + int(case.tag == "wait")
        rows = check_flags(store, expected)
        with lab.session(NORMAL, store) as step:
            deliver(step, case, task)
        check_flags(store, expected, rows)
    return lab.count, lab.sessions


def upgrade(binary, work, previous):
    # Only the exact frozen Windows offline build supplied for this check.
    data = previous.read_bytes()
    check(sys.platform == "win32" and hashlib.sha256(data).hexdigest() ==
          "37f393ed13117ea53365b7468ec3e40fa7e7ca89f0101a2f939ac4550ede1698", "旧版摘要或平台不符")
    old = work / "checked-station-77.exe"
    old.write_bytes(data)
    before, after = Lab(old, work), Lab(binary, work)
    store = work / "upgrade-echo"
    first, later = CASES[:2]
    with before.session(NORMAL, store) as step:
        task = send(step, first)
        receive(step, first, task)
    prefix = check_flags(store, 0)
    check(len(prefix) == 9 and all(r["Revision"] == 44 for r in prefix), "旧版记录不符")
    with after.session(NORMAL, store) as step:
        deliver(step, first, task, old=True)
        another = send(step, later)
        receive(step, later, another)
    mixed = check_flags(store, 1, prefix)
    with after.session(NORMAL, store) as step:
        deliver(step, later, another)
    all_rows = check_flags(store, 1, mixed)
    with after.session(NORMAL, store) as step:
        step("dispatch-peek", "error")
    check(check_flags(store, 1, all_rows) == all_rows, "确认后重开多写了记录")
    return before.count + after.count, before.sessions + after.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--v77-station", type=Path, help="已核验的旧版离线 station-preview-77.exe")
    args = parser.parse_args()
    compare_source()
    with tempfile.TemporaryDirectory(prefix="offline-echo-") as tmp:
        root = Path(tmp).resolve()
        station = root / "station.exe"
        build(station)
        n, sessions = exercise(station, root)
        print(f"原函数和离线站端核对 {len(CASES)} 组答复，另核对一次空屏等待。共 {n} 次交互、{sessions} 个会话。")
        if args.v77_station:
            n, sessions = upgrade(station, root, args.v77_station)
            print(f"旧版历史混合重开通过，共 {n} 次交互、{sessions} 个会话。")
