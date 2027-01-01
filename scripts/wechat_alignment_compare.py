"""Compare private-screen recovery with the archived bridge using only synthetic chat rows."""

import ast
import hashlib
import json
import os
from pathlib import Path
import re
import sys
import tempfile
from types import MethodType, SimpleNamespace
import unicodedata

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check
from chunks import PEER, station
from demo import build
from wechat_source_compare import MANIFEST, ROOT, SOURCE, extract


def missed_rule(seen):
    # The shared extractor rejects decorated Bridge methods. This is the only
    # static method needed here. Verify and strip just that one decorator.
    path = SOURCE / "bridge.py"
    raw = path.read_bytes()
    name = path.relative_to(ROOT).as_posix()
    digest = hashlib.sha256(raw).hexdigest()
    check(not path.is_symlink() and f"| `{name}` | {len(raw)} | `{digest}` |" in MANIFEST,
          "archive mismatch for bridge.py")
    cls, = [node for node in ast.parse(raw, name).body if isinstance(node, ast.ClassDef) and node.name == "Bridge"]
    fn, = [node for node in cls.body if isinstance(node, ast.FunctionDef) and node.name == "_maybe_missed"]
    deco, = fn.decorator_list
    check(isinstance(deco, ast.Name) and deco.id == "staticmethod", "unexpected _maybe_missed decorator")
    fn.decorator_list = []
    env = {"seen": seen, "__builtins__": {"any": any}}
    exec(compile(ast.Module(body=[fn], type_ignores=[]), name, "exec"), env)
    return env["_maybe_missed"]


def rules():
    common = extract("common.py", "squash levenshtein similarity", "_ZERO_WIDTH", re=re, unicodedata=unicodedata)
    seen = extract("seen.py", "same _score align slim", "MIN_RATIO", similarity=common.similarity)
    memory = extract("seen.py", "plan commit", "KEEP", owner="Seen", align=seen.align, slim=seen.slim)
    process = extract("bridge.py", "process _note say write_status", "STATUS_EVERY VERSION", owner="Bridge", seen=seen)
    return memory, process, missed_rule(seen)


def reference(source, previous, current):
    memory, process, maybe_missed = source
    files, queue, plans = {}, [], []

    def save(name, *, data):
        check(name in ("bubbles.json", "status.json"), "unexpected write outside screen and status")
        files[name] = data

    def plan(rows):
        result = memory.plan(history, rows)
        plans.append(result["how"])
        return result

    def read(selected):
        check(selected is peer, "unexpected conversation")
        return current

    now = lambda: 1700000010
    store = SimpleNamespace(save=save)
    history = SimpleNamespace(seq=previous, store=store, plan=plan)
    history.commit = MethodType(memory.commit, history)
    peer = SimpleNamespace(name=PEER, is_group=False, outbox=SimpleNamespace(put=queue.append))
    # The only available UI observation is a synthetic title. No copy,
    # handler, dispatch or send method is present on this fixture.
    bridge = SimpleNamespace(ui=SimpleNamespace(title=lambda: PEER), clock=now, wall=now, store=store, seen=history,
                             _peer_for=lambda title: peer if title == PEER else None, _read=read, visited={},
                             change_at=None, via_mention=None, log=lambda *args: None, _maybe_missed=maybe_missed,
                             peers=[peer], outbox=queue, state="running", last_in=None, last_out=None, notes=[],
                             router=SimpleNamespace(current="claude"), _queued=lambda: {}, paused=lambda: False,
                             timing=None, blocked=None, cfg={})
    bridge.say = MethodType(process.say, bridge)
    bridge._note = MethodType(process._note, bridge)
    for _ in range(2):
        process.process(bridge)
        check(not bridge.handled, "a warning was treated as an incoming bubble")
    process.write_status(bridge, force=True)
    status = files["status.json"]
    return dict(plans=plans, seen=files["bubbles.json"], notes=status["notes"], last_in=status["lastIn"],
                count=status["sendq"], replies=queue)


def rows(*entries):
    return [dict(side=entry[0], text=entry[1:]) for entry in entries]


OLD = rows("L已处理的问题", "R较早答复", "L当时的末尾")
CASES = {
    "first": (None, rows("L之前的问题", "L第二条")),
    "empty": ([], rows("R刚才发出的提醒")),
    "overlap": (OLD, OLD + rows("R又一段答复")),
    "outgoing": (OLD, rows("R长答复第一段", "R长答复第二段")),
    "clipped": (OLD, rows("L顶部半截", "R继续答复")),
    "known": (OLD, rows("R另一个片段", "L已处理 的问题")),
    "single": (OLD, rows("R另一段文字", "L请重新看一看")),
    "burst": (OLD, rows("L顶部半截", "L/暂停", "L/确认", "L新问题")),
}


def exercise(binary, root):
    source = rules()
    total = 0
    for name, (previous, current) in CASES.items():
        expected = reference(source, previous, current)
        with station(binary, root) as step:
            step("roster", roster=dict(contacts=[dict(name=PEER)]))
            if previous is not None:
                step("seen-load", seen=dict(title=PEER, bubbles=previous))
            view = dict(title=PEER, rows=current)
            first = step("bridge-tick", tick=dict(screen=view, elapsed_ms=10000))
            # Invalidate the snapshot without changing the committed chat
            # history. The next stable observation must read the same rows.
            step("bridge-tick", tick=dict(screen=view, moving=True))
            repeat = step("bridge-tick", tick=dict(screen=view, elapsed_ms=10000))
            status = step("bridge-status")
            saved = step("seen-export", seen=dict(title=PEER))
            check(not repeat["items"], f"{name} processed the same screen twice")
            replies = []
            for item in first["items"]:
                note = step("dispatch-peek", "notice")
                check(item["reason"] == "lost-alignment" and item["to"] == note["to"] == PEER and
                      [item["text"]] == note["parts"], f"{name} queued an unrelated reply")
                replies.extend(note["parts"])
            observed = dict(plans=[first["alignment"], repeat["alignment"]], seen=saved["bubbles"],
                            notes=status["notes"], last_in=status["last_in"] or None,
                            count=status["sendq"], replies=replies)
            check(observed == expected, f"{name} differs in {[key for key in expected if observed[key] != expected[key]]}")
            total += step.count
    return total, len(CASES)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="offline-alignment-") as folder:
        root = Path(folder).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(json.dumps(dict(source_cases=len(CASES), paired_cases=sessions, interactions=count, sessions=sessions)))
