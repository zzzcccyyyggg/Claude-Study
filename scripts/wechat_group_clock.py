"""Replay synthetic group screens against the archived GroupLimit and offline station."""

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
from chunks import PEER, station
from demo import build
from wechat_confirmation_clock import GROUP, SELF, SENDER, TITLE, rules
from wechat_source_compare import extract


# Each frame provides the first change, stable read (both in ms) and
# sender order. Lowercase b is a missed first copy followed by relocation.
# C consumes one of A's slots with a group command rejection, so that
# two full windows do not also hit the separate five-request queue cap.
FIRST = (0, 0, "AAA")
CASES = {
    "late-fourth": [FIRST, (59000, 61000, "A")],
    "late-first": [(0, 5000, "AAA"), (61000, 61000, "A")],
    "before": [FIRST, (59999, 59999, "A")],
    "exact": [FIRST, (60000, 60000, "A")],
    "same-frame-copy": [FIRST, (59000, 59000, "bA")],
    "independent-members": [(0, 0, "AAAABA")],
    "notice-exact": [(0, 0, "CAAA"), (60000, 60000, "AAAA")],
    "notice-delay": [(0, 0, "CAA"), (2000, 5000, "A"), (60000, 60000, "AAA"), (63000, 63000, "A"),
                     (65000, 65000, "A")],
}
SECOND = "李四"


def limiter(source, clock):
    state = SimpleNamespace(times={}, told={}, per_minute=source.GROUP_PER_MINUTE, clock=clock)
    state.allow = MethodType(source.allow, state)
    state.tell = MethodType(source.tell, state)
    return state


def separate_samples(source):
    # A station tick supplies a single synthetic clock. Independently check
    # the two original calls across the boundary, as in TestGroupClockSeparateSamples.
    samples = iter((0, 0, 0, 0, 0, 59.999, 60, 60))
    state = limiter(source, lambda: next(samples))
    for _ in range(3):
        check(state.allow(GROUP, SENDER), "early refusal")
    for _ in range(2):
        check(not state.allow(GROUP, SENDER) and state.tell(GROUP, SENDER), "allow and tell shared a timestamp")
    check(state.allow(GROUP, SENDER) and next(samples, None) is None, "unexpected count of samples")


class Screen:
    def __init__(self, source, handler):
        self.ms = 0
        self.rows = [dict(side="L", sender=SENDER, text="旧记录")]
        self.handler = handler
        peer = SimpleNamespace(name=GROUP, self_name=SELF, members=[SENDER, SECOND],
                               dispatcher=SimpleNamespace(submit=self.accept), router=SimpleNamespace(current="codex"),
                               outbox=SimpleNamespace(put=lambda text: self.results.append(("reply", text))))
        self.worker = SimpleNamespace(
            peer=peer, limit=limiter(source, lambda: self.ms / 1000), wall=lambda: self.ms / 1000,
            paused=lambda: False, blocked=None, log=lambda *args: None, sleep=self.advance,
            _read=lambda: [self.bubble], ui=SimpleNamespace(copy=self.copy))
        self.worker.apply_group = MethodType(handler.apply_group, self.worker)
        self.worker._relocate = MethodType(handler._relocate, self.worker)

    def advance(self, seconds):
        self.ms += round(seconds * 1000)

    def copy(self, bubble):
        check(bubble is self.bubble, "unexpected synthetic bubble")
        if self.missing:
            self.missing = False
            return None
        return bubble["text"]

    def accept(self, engine, body, seen, sender):
        check(engine == "codex" and seen == self.change and sender == self.bubble["sender"], "incorrect dispatch")
        self.results.append(("forward", body))

    def frame(self, step, name, change, stable, senders):
        elapsed = change - self.ms
        check(elapsed >= 0 and stable >= change, "nonmonotone test input")
        self.ms = stable
        self.change = change / 1000
        expected = []
        for code in senders:
            text = f"@{SELF} /帮助" if code == "C" else f"@{SELF} 合成问题{len(self.rows)}"
            who = SECOND if code in ("B", "b") else SENDER
            self.missing = code == "b"
            self.bubble = dict(side="L", sender=who, text=text)
            row = dict(self.bubble)
            if self.missing:
                row["ocr"] = row.pop("text")
                row["retry_copy"] = text
            self.rows.append(row)
            self.results = []
            self.handler.handle_group(self.worker, self.bubble, TITLE, self.change)
            observed, = self.results or [("drop", "")]
            expected.append(observed)
        screen = dict(title=TITLE, group=True, rows=self.rows)
        if stable > change:
            moving = step("bridge-tick", tick=dict(screen=screen, elapsed_ms=elapsed, moving=True))
            check(not moving["read"] and not moving["items"], "processed unstable frame")
            elapsed = stable - change
        items = step("bridge-tick", tick=dict(screen=screen, elapsed_ms=elapsed))["items"]
        actual = []
        for item in items:
            check(item.get("peer") == GROUP and (item["action"] in ("forward", "reply") or item.get("reason") == "rate"),
                  f"{name} unexpected owner or rejection at {stable}ms: {item.get('reason')}")
            if item["action"] == "reply":
                check(item["to"] == GROUP, f"{name} misdirected warning")
            actual.append((item["action"], item.get("text", item.get("body", ""))))
        check(expected == actual, f"{name} at {stable}ms differs from source")


def exercise(binary, root):
    _, gate, _ = rules()
    gate.maybe_at = extract("gate.py", "maybe_at", "").maybe_at
    source = extract("bridge.py", "allow tell", "GROUP_PER_MINUTE", owner="GroupLimit")
    # The single object available to _relocate is the same original bubble.
    handler = extract("bridge.py", "handle_group apply_group _relocate", "", owner="Bridge", gate=gate,
                      seen=SimpleNamespace(same=lambda a, b: a is b))
    separate_samples(source)
    total = 0
    for name, frames in CASES.items():
        with station(binary, root) as step:
            sample = Screen(source, handler)
            group = dict(name=GROUP, self=SELF, members=[SENDER, SECOND], agent="codex")
            step("roster", roster=dict(contacts=[dict(name=PEER)], groups=[group]))
            step("bridge-tick", tick=dict(screen=dict(title=PEER, rows=[])))
            step("bridge-tick", tick=dict(screen=dict(title=TITLE, group=True, rows=sample.rows)))
            for frame in frames:
                sample.frame(step, name, *frame)
            total += step.count
    return total, len(CASES)


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="offline-group-clock-") as folder:
        root = Path(folder).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(json.dumps(dict(paired_cases=len(CASES), separate_samples=1, interactions=count, sessions=sessions)))
