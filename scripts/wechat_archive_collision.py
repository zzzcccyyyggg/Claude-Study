"""Check the eight refused WeChat archive writes without launching a bridge.

The source uses an in-memory outbox and a fake exclusive open. Go's tests
collide in their private scratch store. Only the non-journaled event path
is paired. The journaled path independently checks atomicity on reopening.
"""

import argparse
from contextlib import nullcontext
import json
import os
from pathlib import Path
import subprocess
import sys
from types import MethodType, SimpleNamespace

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))
from wechat_source_compare import ROOT, extract


def check(value, message):
    if not value:
        raise ValueError(message)


def source_case(item, group, *, short_write=False):
    trace, problems = [], []

    def save(name, *, data):
        check(name == "sendq.json" and len(data) <= 1, "unexpected outbox update")
        trace.append("notice" if data else "removed")

    fragments = []

    def short_file(fd, kind, encoding):
        check(fd == 11 and kind == "w" and encoding == "utf-8", "unexpected source file mode")

        def write(text):
            raw = text.encode("utf-8")
            check(text == item["text"] and len(raw) > 7, "bad short-write input")
            fragments.append(raw[:7])
            trace.append("short")
            raise OSError("synthetic file size limit")

        return nullcontext(SimpleNamespace(write=write))

    def occupied(path, flags, mode):
        check(path == ("unsent", "20231114-221320-abcdef.txt") and flags == 15 and mode == 0o600,
              "unexpected non-exclusive write")
        if short_write:
            return 11
        trace.append("collision")
        raise FileExistsError("synthetic exclusive open")

    # No filesystem, clock, random ID generator or UI is exposed to the source.
    fake_os = SimpleNamespace(open=occupied, fdopen=short_file, O_WRONLY=1, O_CREAT=2, O_EXCL=4, O_NOFOLLOW=8)
    clock = SimpleNamespace(strftime=lambda fmt, t: "20231114-221320", localtime=lambda now: now)
    uuid = SimpleNamespace(uuid4=lambda: SimpleNamespace(hex="888888000001"))
    archive = extract("store.py", "write_text", "", owner="Store", os=fake_os)
    dispatch = extract("dispatch.py", "put done", "", owner="Outbox", uuid=uuid)
    address = extract("dispatch.py", "put", "", owner="PeerOutbox")
    rule = extract("bridge.py", "_send_failed _tell", "SEND_TRIES", owner="Bridge", OSError=OSError, time=clock)
    store = SimpleNamespace(path=lambda *parts: parts, save=save)
    store.write_text = MethodType(archive.write_text, store)
    queue = SimpleNamespace(items=[item.copy()], store=store, lock=nullcontext())
    queue.done, queue.put = MethodType(dispatch.done, queue), MethodType(dispatch.put, queue)

    def peer(name, is_group=False):
        outbox = SimpleNamespace(to=name, outbox=queue)
        outbox.put = MethodType(address.put, outbox)
        return SimpleNamespace(name=name, is_group=is_group, outbox=outbox)

    owner = peer(item["to"], group)
    bridge = SimpleNamespace(store=store, outbox=queue, send_fails=0, _note=problems.append,
                             log=lambda *args: None, wall=lambda: 1700000000, admin=peer("主控"),
                             _by_name=lambda name: owner if name == owner.name else None)
    bridge._tell = MethodType(rule._tell, bridge)
    rule._send_failed(bridge, item, "switch")
    check(queue.items == [item] and not trace and not problems, "premature first failure")
    rule._send_failed(bridge, item, "switch")
    plain = item.get("kind") not in ("ack", "notice")
    fault = "short" if short_write else "collision"
    check(trace == (["removed", fault, "notice"] if plain else ["removed"]), "wrong source ordering")
    check(fragments == ([item["text"].encode("utf-8")[:7]] if short_write and plain else []),
          "unexpected source fragment")
    check(len(queue.items) == int(plain) and all(n["kind"] == "notice" for n in queue.items), "wrong source queue")
    notices = [dict(to=n["to"], text=n["text"]) for n in queue.items]
    return dict(item=item, attempted=fault in trace, problems=problems, unsent=0, notices=notices)


def expected_failures(*, short_write=False):
    expected = {}
    for group in (False, True):
        for kind in (("", "answer") if short_write else ("", "answer", "notice", "ack")):
            item = dict(id="abcdef123456", target="codex", to="合成组" if group else "乙方",
                        text="甲：核对完毕" if group else "[codex] 核对完毕")
            if kind:
                item["kind"] = kind
            expected[f"group={str(group).lower()}/kind={kind}"] = source_case(item, group, short_write=short_write)
    return expected


def exercise(go="go"):
    expected = expected_failures()
    env = dict(os.environ)
    for name in ("GOOS", "GOARCH"):
        env.pop(name, None)
    env.update(CGO_ENABLED="0", GOENV="off", GOWORK="off", GOTOOLCHAIN="local", GOPROXY="off",
               GONOPROXY="none", GOSUMDB="off", GOVCS="*:off", GOTELEMETRY="off",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    test = "TestNativeArchiveCollision"
    result = subprocess.run([go, "test", "-count=1", "-json", "-run", f"^{test}$", "./cmd/station"],
                            stdout=subprocess.PIPE, cwd=ROOT, env=env)
    if result.returncode:
        sys.stderr.buffer.write(result.stdout)
        result.check_returncode()
    paired, stored, passed = {}, {}, set()
    for record in map(json.loads, result.stdout.splitlines()):
        case = record.get("Test", "")
        if record["Action"] == "pass":
            passed.add(case)
        if record["Action"] != "output" or not case.startswith(test + "/"):
            continue
        _, marker, data = record["Output"].partition("archive-collision ")
        if marker:
            _, mode, key = case.split("/", 2)
            results = {"live": paired, "stored": stored}[mode]
            check(key not in results, f"duplicate result for {case}")
            results[key] = json.loads(data)
    check(paired.keys() == stored.keys() == expected.keys(), "missing or extra station observations")
    for key, want in expected.items():
        check(paired[key] == want, f"non-journaled result differs from source for {key}")
        check(stored[key] is want["attempted"], f"unexpected stored checkpoint change for {key}")
        for mode in ("live", "stored"):
            check(f"{test}/{mode}/{key}" in passed, f"missing {mode} regression for {key}")
    rollbacks = sum(stored.values())
    return dict(source_cases=len(expected), paired_live=len(paired), stored_regressions=len(stored),
                stored_rollbacks=rollbacks, stored_exempt_commits=len(stored) - rollbacks)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go")
    print(json.dumps(exercise(parser.parse_args().go)))
