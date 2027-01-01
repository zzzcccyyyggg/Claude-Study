"""Compare eight archived WeChat answer and progress paths against Go.

Use only pinned pure functions, synthetic inputs and memory stand-ins. No
desktop, agent command or production filesystem is available to the source.
"""

import argparse
from contextlib import nullcontext
import hashlib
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
from wechat_failure_compare import reference
from wechat_reply_window import MemoryCondition
from wechat_source_compare import ROOT, extract


def check(value, message):
    if not value:
        raise ValueError(message)


def fingerprint(text):
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


class ProgressObserved(Exception):
    """Stop a synthetic collect immediately after its sole still callback."""


def original():
    ids = iter(range(64))
    uuid = SimpleNamespace(uuid4=lambda: SimpleNamespace(hex=f"abcdef{next(ids):06x}"))
    now = lambda: 1700000000
    clock = SimpleNamespace(strftime=lambda fmt, t: "20231114-221320", localtime=lambda value: value)
    bridge = extract("bridge.py", "_send_failed _tell", "SEND_TRIES", owner="Bridge", OSError=OSError, time=clock)
    reply = extract("reply.py", "strip_process split _cut", "LIMIT MAX_PARTS _IMG _PROCESS _BLANKS", re=re)
    model = extract("orca_client.py", "command_model model_trouble", "MODEL_TROUBLE_RE MODEL_TROUBLE_MAX", re=re)
    # safe_name only gets POSIX basename. The inventory below is the
    # complete universe of files. Even a matching URI cannot be opened.
    path = SimpleNamespace(basename=posixpath.basename)
    files = extract("outfiles.py", "safe_name wants_files _variants _squash mentioned",
                    "_OUT_AT _NAMED _SPACE", re=re, TypeError=TypeError, urllib=urllib, os=SimpleNamespace(path=path))
    missing = []
    output = extract("outfiles.py", "answered _mention", "MENTION_MAX", owner="OutFiles",
                     wants_files=files.wants_files, _NAMED=files._NAMED, _variants=files._variants,
                     safe_name=files.safe_name, mentioned=files.mentioned,
                     record=lambda store, direction, name, state, time: missing.append((direction, name, state)))

    def bind(instance, owner, methods, constants="", **deps):
        source = extract("dispatch.py", methods, constants, owner=owner, uuid=uuid, float=float, **deps)
        for method in methods.split():
            setattr(instance, method, MethodType(getattr(source, method), instance))

    def collect(target, before, still):
        still(180)
        raise ProgressObserved()

    store = SimpleNamespace(save=lambda *args, **kwargs: None)
    box = SimpleNamespace(lock=nullcontext(), store=store, items=[])
    bind(box, "Outbox", "put")
    routed = SimpleNamespace(to="主控", outbox=box)
    bind(routed, "PeerOutbox", "put")
    peer = SimpleNamespace(name=routed.to, store=store, outbox=routed)
    backend = SimpleNamespace(command_of=lambda target: "claude --model picked" if target == "claude" else None,
                              collect=collect)
    worker = SimpleNamespace(group=None, outbox=routed, clock=now, backend=backend, admin=routed,
                             cond=MemoryCondition(), store=store, queues={"codex": [{}]}, queue_max=10,
                             _phase=lambda *args, **kwargs: None, on_answer=None)
    # Only nonsecret fixtures enter this probe. Redaction has separate Go tests.
    bind(worker, "Dispatcher", "submit _save _tell _to_admin _collect _model_hint answer",
         "STILL_FIRST STILL_EVERY STILL_MAX", reply=reply, stamp=lambda ts: "fixed",
         redact=SimpleNamespace(is_safe=lambda text: True), orca_client=model, getattr=getattr)

    result = {}

    def file_case(key, answer, names):
        requested, sent = [], []

        def inventory(directory):
            check(directory == "out", "unexpected directory")
            return [dict(name=name) for name in names]

        def stage(owner, item, how):
            check(owner is peer and how == "mention", "unexpected recipient or transfer")
            sent.append(item["name"])

        client = SimpleNamespace(configured=lambda: True, ls=inventory)
        out = SimpleNamespace(client=client, clock=now, requests=SimpleNamespace(put=requested.append),
                              log=lambda *args: None, _send=stage)
        worker.on_answer = lambda text: output.answered(out, peer, text)
        worker.answer("codex", answer)
        worker.on_answer = None
        check(requested == [(peer, "mention", answer)], "answer hook did not receive the original exactly once")
        body, = box.items
        box.items.clear()
        check("file://" not in body["text"], "generated path was exposed")
        output._mention(out, peer, requested[0][2])
        fields = dict(shown=fingerprint(body["text"]), to=body["to"])
        if names:
            check(sent == names and not missing and not box.items, "missing or duplicate staged file")
            fields.update(found=sent[0], recipient=peer.name)
        else:
            (direction, name, state), = missing
            note, = box.items
            check((direction, state) == ("out", "not-found") and not sent, "incorrect missing-file record")
            fields.update(missing=name, recipient=note["to"], message=fingerprint(note["text"]))
            missing.clear()
            box.items.clear()
        result["TestAnswerSource" + key] = fields

    uri = "file:///data/transfer/out/"
    file_case("HiddenFile", "已完成\nSaved to: " + uri + "日报.txt", ["日报.txt"])
    key = "ScreenAndMissing/"
    file_case(key + "generated", "已完成\nGenerated Image: └ synthetic Saved to: " + uri + "卡片.png", ["卡片.png"])
    file_case(key + "duplicate", "已完成 data/transfer/out/卡片.png\nSaved to: " + uri + "卡片.png", ["卡片.png"])
    file_case(key + "missing", "已完成\nSaved to: " + uri + "卡片.png", [])

    def failed(key, item, model_hint=False):
        check("kind" not in item and ("target" in item) == model_hint, "unexpected original outbox fields")
        # These four messages all go to a private recipient. The group's
        # reminder has already been routed to the primary contact by _tell.
        writes, notices = reference(bridge, item, False, False)
        (_, name, saved), = writes
        (to, _, issue), = notices
        issue = issue.replace("~/.wxbridge/unsent/" + name, "unsent/<file>")
        fields = dict(text=fingerprint(item["text"]), to=item["to"], saved=fingerprint(saved),
                      saved_to=item["to"], recipient=to, message=fingerprint(issue))
        if model_hint:
            fields["wire"] = dict(to=item["to"], target=item["target"], kind=item.get("kind", ""),
                                  text=fingerprint(item["text"]))
        result["TestAnswerSource" + key] = fields

    worker.answer("claude", "Unknown model")
    _, hint = box.items
    failed("PrivateModelHint", hint, True)
    box.items.clear()
    check(worker.submit("codex", "second") == 1, "unexpected queue depth")
    queued, = box.items
    failed("ProgressFailure/queued", queued)
    box.items.clear()
    for group, key in ((None, "waiting"), ("项目组", "group-waiting")):
        worker.group = group
        if group is not None:
            # Sending back to the source group must be distinguishable
            # from the private admin route, even in the memory fixture.
            worker.outbox = SimpleNamespace(to=group, outbox=box)
            bind(worker.outbox, "PeerOutbox", "put")
        try:
            worker._collect("codex", {})
        except ProgressObserved:
            pass
        waiting, = box.items
        failed("ProgressFailure/" + key, waiting)
        box.items.clear()
    check(len(result) == 8, "missing source case")
    return result


def exercise(go="go"):
    expected = original()
    env = dict(os.environ)
    for name in ("GOOS", "GOARCH"):
        env.pop(name, None)
    env.update(CGO_ENABLED="0", GOENV="off", GOWORK="off", GOTOOLCHAIN="local", GOPROXY="off",
               GONOPROXY="none", GOSUMDB="off", GOVCS="*:off", GOTELEMETRY="off",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    proc = subprocess.run([go, "test", "-count=1", "-json", "-run", "^TestAnswerSource", "./cmd/station"],
                          stdout=subprocess.PIPE, cwd=ROOT, env=env)
    if proc.returncode:
        sys.stderr.buffer.write(proc.stdout)
        proc.check_returncode()
    observed, passed = {}, set()
    for record in map(json.loads, proc.stdout.splitlines()):
        case = record.get("Test", "")
        if record["Action"] == "pass":
            passed.add(case)
        if record["Action"] != "output":
            continue
        _, marker, data = record["Output"].partition("answer-pair ")
        if marker:
            check(case not in observed, f"duplicate observation for {case}")
            observed[case] = json.loads(data)
    check(observed.keys() == expected.keys(), "missing or extra answer observations")
    for case, want in expected.items():
        check(case in passed, f"no passing Go test for {case}")
        got = observed[case]
        if got != want:
            changed = sorted(k for k in set(got) | set(want) if got.get(k) != want.get(k))
            raise ValueError(f"{case} differs from source in {changed}")
    return dict(source_cases=len(expected), paired=len(observed), file_mentions=4, model_hint=1, progress=3)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go")
    print(json.dumps(exercise(parser.parse_args().go)))


if __name__ == "__main__":
    main()
