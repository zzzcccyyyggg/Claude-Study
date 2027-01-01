"""Show why a native WeChat outbox row cannot identify a sent request.

Compare two interruption points using verified dispatcher and splitter
functions. Only memory fixtures are used. No worker, UI or CLI is started.
"""

from contextlib import nullcontext
import json
from pathlib import Path
import re
import sys
from types import MethodType, SimpleNamespace

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))
from wechat_source_compare import extract


class Interrupted(Exception):
    """A fixed scheduling or interruption point in a synthetic trace."""


def interrupt(*args, **kwargs):
    raise Interrupted()


class MemoryCondition(nullcontext):
    def notify_all(self):
        pass


def check(value, message):
    if not value:
        raise ValueError(message)


def trace(splitter, group, parts, early_times, current):
    """Return the exact three JSON payloads at the interruption point.

    current=True retains the second reply. The other run retains the first.
    UUIDs are independent of request order. Choose the same visible row IDs
    in the two possible histories, never reusing an ID within one history.
    """
    target, peer = "codex", "合成组" if group else "主控"
    sender = "甲" if group else None
    answer = "已核对" if parts == 1 else "合" * 3300
    clock = [1699999900, 1699999901, 1699999902, 1699999910, 1699999911, 1699999912]
    if early_times:
        # A timestamp is not an identifier. Simulate a clock returning
        # the same reading for both requests and their early acknowledgments.
        clock = [clock[0]] * 6

    fixed = ["aaaaaa000001", "aaaaaa000002"]
    fixed.extend(f"{(0x500 if current else 0x600) + i:012x}" for i in range(parts))
    fixed.append("bbbbbb000001")
    if current:
        fixed.append("bbbbbb000002")
        fixed.extend(f"{0x600 + i:012x}" for i in range(parts))
    check(len(fixed) == len(set(fixed)), "reused ID")
    ids = iter(fixed)
    uuid = SimpleNamespace(uuid4=lambda: SimpleNamespace(hex=next(ids)))
    disk = {}

    def save(*path, data):
        disk["/".join(path)] = json.dumps(data, ensure_ascii=False, indent=1).encode("utf-8")

    def bind(instance, owner, methods, constants="", **deps):
        source = extract("dispatch.py", methods, constants, owner=owner, float=float, uuid=uuid, **deps)
        for method in methods.split():
            setattr(instance, method, MethodType(getattr(source, method), instance))

    def submit(agent, text, retry):
        check(agent == target and retry is None, "unexpected submission")
        return dict(ok=True, before=dict(handle="term_synthetic", text=text, lines=[]))

    def receive(agent, before, still):
        check(agent == target and before["handle"] == "term_synthetic", "unexpected receipt")
        return dict(ok=True, text=answer)

    store = SimpleNamespace(save=save)
    outbox = SimpleNamespace(store=store, lock=nullcontext(), items=[])
    route = SimpleNamespace(outbox=outbox, to=peer)
    worker = SimpleNamespace(
        store=store, cond=MemoryCondition(), queues={target: []}, info={target: dict(next=0, told=None, phase="idle")},
        turns=[], queue_max=10, group=peer if group else None, admin=None, outbox=route, clock=lambda: wall,
        on_answer=None, _model_hint=lambda *a: None, backend=SimpleNamespace(submit=submit, collect=receive))
    bind(outbox, "Outbox", "put done peek")
    bind(route, "PeerOutbox", "put")
    bind(worker, "Dispatcher", "submit _early_ack _to_speaker _phase _save _update _turn_start _turn_end "
         "_ok _remove _submit _collect answer step", "TURNS_KEEP", reply=splitter,
         redact=SimpleNamespace(is_safe=lambda text: text == answer), stamp=lambda now: "20231114-221320")
    prefix = sender + "：" if sender else ""

    wall = clock[0]
    worker.submit(target, prefix + "第一问", seen=wall, sender=sender)
    if not early_times:
        outbox.done(outbox.peek()["id"])
    for wall in clock[1:3]:
        check(worker.step(target), "first request did not progress")
    check(len(outbox.items) == parts and not worker.queues[target], "bad first reply")
    if current:
        while outbox.items:
            outbox.done(outbox.peek()["id"])
    else:
        # submit notifies the worker before _early_ack runs. Simulate
        # descheduling the producer here, with the first reply still pending.
        worker._early_ack = interrupt
    wall = clock[3]
    try:
        worker.submit(target, prefix + "第二问", seen=wall, sender=sender)
    except Interrupted:
        check(not current, "unexpected producer pause")
    if current and not early_times:
        outbox.done(outbox.peek()["id"])
    wall = clock[4]
    check(worker.step(target), "second request did not progress")
    wall = clock[5]
    if current:
        worker._remove = interrupt  # after answer(), before request removal
    else:
        worker.answer = interrupt   # after _turn_end(), before the new answer
    try:
        worker.step(target)
    except Interrupted:
        pass
    else:
        raise ValueError("missed interruption")
    check(next(ids, None) is None, "unused simulated IDs")
    check(set(disk) == {"queue/codex.json", "sendq.json", "turns.json"}, "unexpected store files")
    pending, = json.loads(disk["queue/codex.json"])
    rows = json.loads(disk["sendq.json"])
    turns = json.loads(disk["turns.json"])
    check(pending["id"] == "bbbbbb000001" and pending["state"] == "sent", "wrong pending request")
    check(len(rows) == parts and ("times" in rows[0]) == early_times, "wrong outbox")
    check(len(turns) == 2 and turns[-1]["start"] == pending["sentAt"] and turns[-1]["end"] == wall,
          "wrong turn interval")
    return disk


def main():
    splitter = extract("reply.py", "split strip_process _cut", "LIMIT MAX_PARTS _IMG _PROCESS _BLANKS", re=re)
    pairs = 0
    for group in (False, True):
        for parts in (1, 3):
            for early_times in (False, True):
                current = trace(splitter, group, parts, early_times, True)
                previous = trace(splitter, group, parts, early_times, False)
                check(current == previous, f"distinguishable queues: {group=} {parts=} {early_times=}")
                pairs += 1
    print(json.dumps(dict(pairs=pairs, traces=pairs * 2, identical_files_per_pair=3)))


if __name__ == "__main__":
    main()
