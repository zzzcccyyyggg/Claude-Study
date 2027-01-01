"""Compare the archived OCR confirmation clock with private and group screen reads."""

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
from wechat_source_compare import extract


GROUP, SENDER, SELF = "项目组", "张三", "助手"
TITLE, BODY = GROUP + "(3)", "本次问题"
# Milliseconds from first change to OCR read, then from that read to the
# first change and stable read of the confirmation. There are no real sleeps.
CASES = (
    (0, 598000, 599999, "/确认"),
    (0, 599000, 600000, "/确认"),
    (0, 599000, 601000, "/确认"),
    (5000, 595000, 596000, "/确认"),
    (5000, 595000, 596000, "确定。"),
    (0, 599000, 600000, "确认"),
    (0, 599000, 600000, "/取消"),
    (0, 599000, 600000, "下一条待确认"),
)


def rules():
    common = extract("common.py",
                     "norm squash levenshtein similarity _label _core _pieces _close title_matches "
                     "split_group_title group_title_matches same_name",
                     "_ZERO_WIDTH _TRAILING_TIME _GROUP_COUNT", re=re, unicodedata=unicodedata)
    clean = extract("sanitize.py", "strip_emoji normalize split_quote clean",
                    "EMOJI_ZH EMOJI_EN _EMOJI PLACEHOLDERS _PLACEHOLDER _QUOTE_RULE _QUOTE_HEAD _SPACES",
                    norm=common.norm, re=re)
    decide = extract("decide.py", "_close decide", "THRESHOLD _TRUNCATED", norm=common.norm,
                     squash=common.squash, similarity=common.similarity, levenshtein=common.levenshtein,
                     strip_emoji=clean.strip_emoji)
    commands = extract("commands.py", "_lead parse", "COMMANDS WITH_ARG WITH_GROUP _AT", re=re)
    pending = extract("commands.py", "put _expired waiting take cancel", "PENDING_TTL", owner="Pending")
    gate = extract("gate.py", "incoming _command member_of strip_at group_incoming",
                   "NO_PENDING BARE_CONFIRM _H NO_COMMANDS", re=re, commands=commands, decide=decide, sanitize=clean,
                   title_matches=common.title_matches, group_title_matches=common.group_title_matches,
                   same_name=common.same_name)
    bridge = extract("bridge.py", "apply_group", "", owner="Bridge")
    return pending, gate, bridge


def reference(source, group, delays):
    pending, gate, bridge = source
    created, _, settled, response = delays
    now = 1700000000 + created / 1000
    slot = SimpleNamespace(item=None, clock=lambda: now, ttl=pending.PENDING_TTL)
    for method in ("put", "_expired", "waiting", "take", "cancel"):
        setattr(slot, method, MethodType(getattr(pending, method), slot))
    router = SimpleNamespace(targets=["claude", "codex"], current="claude", pick=lambda target: target)
    cfg = dict(contact=PEER, groups=[GROUP])
    if group:
        cand = dict(side="L", title=TITLE, sender=SENDER, ocr=f"@{SELF} {BODY}")
        action, = gate.group_incoming(cand, dict(group=GROUP, members=[SENDER], self=SELF))
        check(action[0] == "confirm", "unexpected group rule")
        prompts = []
        admin = SimpleNamespace(pending=slot, save=lambda: None, outbox=SimpleNamespace(put=prompts.append))
        worker = SimpleNamespace(peer=SimpleNamespace(name=GROUP), admin=admin, log=lambda *args: None)
        bridge.apply_group(worker, action, at=1700000000)
        prompt, = prompts
    else:
        action, = gate.incoming(dict(side="L", title=PEER, ocr=BODY), cfg, router, slot)
        check(action[0] == "reply", "unexpected private rule")
        prompt = action[1]
    check(slot.item["at"] == now, "pending created before the stable read")
    now = 1700000000 + (created + settled) / 1000
    cand = dict(side="L", title=PEER, ocr=response)
    if response != "下一条待确认":
        cand["copied"] = response
    result, = gate.incoming(cand, cfg, router, slot)
    if result[0] == "group-forward":
        check(result[1:3] == (GROUP, SENDER), "group owner changed")
        return prompt, ("forward", result[1], result[3])
    if result[0] == "forward":
        return prompt, ("forward", PEER, result[2])
    check(result[0] == "reply", "unexpected confirmation action")
    return prompt, ("reply", PEER, result[1])


def exercise(binary, root):
    source = rules()
    total = sessions = 0
    for group in (False, True):
        for delays in CASES:
            prompt, expected = reference(source, group, delays)
            created, first, settled, response = delays
            with station(binary, root) as step:
                def tick(title, rows, ms=0, moving=False):
                    screen = dict(title=title, group=title == TITLE, rows=rows)
                    out = step("bridge-tick", tick=dict(screen=screen, elapsed_ms=ms, moving=moving))
                    check(out["read"] is not moving, "unexpected read before the stable screen")
                    return out["items"]

                private = [dict(side="L", text="以前的私聊")]
                room = [dict(side="L", sender=SENDER, text="以前的群聊")]
                tick(PEER, private)
                tick(TITLE, room)
                if group:
                    room.append(dict(side="L", sender=SENDER, ocr=f"@{SELF} {BODY}"))
                else:
                    private.append(dict(side="L", ocr=BODY))
                title, rows = (TITLE, room) if group else (PEER, private)
                if created:
                    tick(title, rows, moving=True)
                question, = tick(title, rows, created)
                check(question["reason"] == "pending" and question["to"] == PEER and question["text"] == prompt,
                      "prompt mismatch")
                field = "ocr" if response == "下一条待确认" else "text"
                private.append({"side": "L", field: response})
                tick(PEER, private, first, moving=True)
                item, = tick(PEER, private, settled - first)
                got = item["action"], item.get("to") if item["action"] == "reply" else item["peer"], item.get("body", item.get("text"))
                check(got == expected, f"confirmation mismatch at {delays} group={group}")
                total += step.count
                sessions += 1
    return total, sessions


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="offline-confirmation-") as folder:
        root = Path(folder).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(json.dumps(dict(source_cases=len(CASES) * 2, paired_cases=sessions, interactions=count, sessions=sessions)))
