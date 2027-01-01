"""Compare private no-text notices with the archived gate and Bridge.apply."""

import json
import os
from pathlib import Path
import sys
import tempfile
from types import SimpleNamespace

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check
from chunks import PEER, station
from demo import build
from wechat_confirmation_clock import TITLE, rules
from wechat_source_compare import extract


# Stable first read, first change and stable read of the next bubble, in ms.
# The final case reads the first bubble in manual mode and then resumes.
CASES = ((0, 59000, 61000, False), (5000, 61000, 61000, False),
         (0, 59999, 59999, False), (0, 60000, 60000, False), (0, 1, 1, True))


def exercise(binary, root):
    _, gate, _ = rules()
    source = extract("bridge.py", "apply", "TELL_EVERY NO_TEXT", owner="Bridge")
    total = 0
    for first, change, settled, manual in CASES:
        with station(binary, root) as step:
            worker = SimpleNamespace(no_text_at=None, log=lambda *args: None)

            def tick(rows, ms=0, moving=False):
                read = step("bridge-tick", tick=dict(screen=dict(title=PEER, rows=rows),
                                                     elapsed_ms=ms, moving=moving))
                if moving:
                    check(not read["read"], "read an unstable private screen")
                return read["items"]

            def observe(rows, prior, at, stable, paused):
                sent = []
                worker.paused = lambda: paused
                worker.clock = lambda: stable / 1000
                worker.say = sent.append
                act, = gate.incoming(dict(side="L", title=PEER, ocr="", copied=None),
                                     dict(contact=PEER), None, None, paused=paused)
                check(act == ("drop", "no-text"), "unexpected no-text action")
                source.apply(worker, act, at=at / 1000)
                if stable > at:
                    check(not tick(rows, at - prior, True), "processed moving private screen")
                    prior = at
                item, = tick(rows, stable - prior)
                expected = ("reply", PEER, sent[0]) if sent else ("drop", None, None)
                actual = item["action"], item.get("to"), item.get("text")
                check(item["peer"] == PEER and item["reason"] == "no-text" and len(sent) <= 1
                      and actual == expected, f"no-text mismatch: {(first, change, settled, paused)}")

            old, blank, anchor = dict(side="L", text="历史记录"), dict(side="L"), dict(side="R", text="定位行")
            check(not tick([old]), "unexpected baseline notice")
            step("bridge-tick", tick=dict(screen=dict(title=TITLE, group=True, rows=[])))
            if manual:
                step("mode", mode="manual", seq=1)
            observe([old, blank, anchor], 0, 0, first, manual)
            if manual:
                step("mode", mode="auto", seq=2)
                check(not tick([old, blank, anchor]), "processed an old bubble on resume")
            observe([blank, anchor, blank], first, change, settled, False)
            check(not tick([blank, anchor, blank], 60000), "repeated an already read notice")
            total += step.count
    return total, len(CASES)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="offline-notice-clock-") as folder:
        root = Path(folder).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(json.dumps(dict(paired_cases=len(CASES), interactions=count, sessions=sessions)))
