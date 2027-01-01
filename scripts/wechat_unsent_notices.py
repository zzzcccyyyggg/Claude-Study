"""Compare a private missing-file failure and four read clocks, entirely offline."""

import argparse
from contextlib import nullcontext
import json
import os
from pathlib import Path
import posixpath
import re
import subprocess
import sys
from types import MethodType, SimpleNamespace
import urllib.parse

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))
from wechat_answer_compare import check, fingerprint
from wechat_confirmation_clock import rules
from wechat_failure_compare import reference
from wechat_source_compare import ROOT, extract


def missing_file():
    inventory = SimpleNamespace(configured=lambda: True, ls=lambda folder: [] if folder == "out" else None)
    records, commits = [], []
    files = extract("outfiles.py", "safe_name _variants _squash mentioned", "_OUT_AT _NAMED _SPACE",
                    re=re, TypeError=TypeError, urllib=urllib, os=SimpleNamespace(path=SimpleNamespace(basename=posixpath.basename)))
    source = extract("outfiles.py", "_mention", "MENTION_MAX", owner="OutFiles", _NAMED=files._NAMED,
                     _variants=files._variants, safe_name=files.safe_name, mentioned=files.mentioned,
                     record=lambda store, direction, name, status, clock: records.append((direction, name, status)))
    store = SimpleNamespace(save=lambda path, data: commits.append((path, list(data))))
    box = SimpleNamespace(lock=nullcontext(), items=[], store=store)
    outbox = SimpleNamespace(to="主控", outbox=box)
    uuid = SimpleNamespace(uuid4=lambda: SimpleNamespace(hex="abcdef123456"))
    for owner, obj in (("Outbox", box), ("PeerOutbox", outbox)):
        obj.put = MethodType(extract("dispatch.py", "put", "", owner=owner, uuid=uuid, float=float).put, obj)
    output = SimpleNamespace(client=inventory, clock=lambda: 1700000000, log=lambda *args: None)
    source._mention(output, SimpleNamespace(store=store, outbox=outbox), "已整理 data/transfer/out/日报.txt")
    item, = box.items
    check(records == [("out", "日报.txt", "not-found")] and commits == [("sendq.json", [item])]
          and set(item) == {"id", "to", "text"}, "unexpected missing-file record")
    clock = SimpleNamespace(strftime=lambda fmt, t: "20231114-221320", localtime=lambda value: value)
    bridge = extract("bridge.py", "_send_failed _tell", "SEND_TRIES", owner="Bridge", OSError=OSError, time=clock)
    writes, notices = reference(bridge, item, False, False)
    (_, name, saved), = writes
    (to, _, message), = notices
    message = message.replace("~/.wxbridge/unsent/" + name, "unsent/<file>")
    text = fingerprint(item["text"])
    return dict(text=text, to=item["to"], saved=fingerprint(saved), saved_to=item["to"],
                recipient=to, message=fingerprint(message),
                wire=dict(to=item["to"], target=item.get("target", ""), kind=item.get("kind", ""), text=text))


def original():
    result = {"TestUnsentMissingNotice": missing_file()}
    _, gate, _ = rules()
    gate.maybe_at = extract("gate.py", "maybe_at", "").maybe_at
    handlers = extract("bridge.py", "handle handle_group apply", "", owner="Bridge", gate=gate)
    for reason, sender in (("paused", None), ("no-at", "张三"), ("not-member", "未登记"), ("no-sender", "")):
        group = sender is not None
        peer = SimpleNamespace(name="项目组" if group else "主控", is_group=group, members=["张三"])
        events, sent, pending = [], [], []
        # No UI object exists. All group cases stop before copy, and the
        # private manual case must decide solely from the observed bubble.
        worker = SimpleNamespace(peer=peer, peers=[peer], cfg={}, paused=lambda: not group, blocked=None,
                                 wall=lambda: 1700000011, last_in=0, log=lambda *args: events.append(args),
                                 router=SimpleNamespace(targets=["codex"]), pending=None, _save_session=lambda: None,
                                 say=sent.append, batch=SimpleNamespace(add_text=lambda *args: pending.append(args)))
        worker.apply = MethodType(handlers.apply, worker)
        bubble = dict(text="普通发言", sender=sender)
        if group:
            handlers.handle_group(worker, bubble, "项目组(3)", at=1700000001)
        else:
            handlers.handle(worker, bubble, peer.name, at=1700000001)
        check(events == [("drop", reason)] and not sent and not pending, "unexpected input effect")
        fields = dict(last_in=worker.last_in, sent=len(sent), queued=len(pending))
        # Existing offline identity filters intentionally omit some group
        # items. Compare activity and absence of side effects in those cases.
        if reason in ("paused", "no-at"):
            fields.update(action=events[0][0], reason=events[0][1])
        result["TestObservedIncomingDrop/" + reason] = fields
    return result


def exercise(go="go"):
    expected = original()
    env = {k: v for k, v in os.environ.items() if k not in ("GOOS", "GOARCH")}
    env.update(CGO_ENABLED="0", GOENV="off", GOWORK="off", GOTOOLCHAIN="local", GOPROXY="off",
               GONOPROXY="none", GOSUMDB="off", GOVCS="*:off", GOTELEMETRY="off",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    run = subprocess.run([go, "test", "-count=1", "-json", "-run", "^Test(UnsentMissingNotice|ObservedIncomingDrop)",
                          "./cmd/station"], stdout=subprocess.PIPE, cwd=ROOT, env=env)
    if run.returncode:
        sys.stderr.buffer.write(run.stdout)
        run.check_returncode()
    observed, passed = {}, set()
    for rec in map(json.loads, run.stdout.splitlines()):
        case = rec.get("Test", "")
        if rec["Action"] == "pass":
            passed.add(case)
        if rec["Action"] == "output":
            for marker in ("observed-pair ", "answer-pair "):
                if marker in rec["Output"]:
                    check(case not in observed, "duplicate pair: " + case)
                    observed[case] = json.loads(rec["Output"].partition(marker)[2])
    check(observed.keys() == expected.keys(), "missing or extra observations")
    for case, want in expected.items():
        check(case in passed and observed[case] == want, "source comparison failed: " + case)
    return dict(source_cases=len(expected), paired=len(observed), missing_file=1, read_clocks=4)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go")
    print(json.dumps(exercise(parser.parse_args().go)))
