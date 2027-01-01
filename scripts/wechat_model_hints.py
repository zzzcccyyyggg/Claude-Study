"""Compare group model guidance and target status with the archived logic.

Only checksum-verified functions, memory queues, a fixed clock and an
injected close result are used. No terminal command is executed.
"""

import argparse
from contextlib import nullcontext
import json
import os
from pathlib import Path
import re
import subprocess
import sys
from types import MethodType, SimpleNamespace

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))
from wechat_answer_compare import check, fingerprint
from wechat_failure_compare import reference
from wechat_source_compare import ROOT, extract


def group_hint(model):
    ids = iter(("abcdef123456", "abcdef234567"))
    uuid = SimpleNamespace(uuid4=lambda: SimpleNamespace(hex=next(ids)))
    store = SimpleNamespace(save=lambda *args, **kwargs: None)
    box = SimpleNamespace(lock=nullcontext(), store=store, items=[])
    group, admin = (SimpleNamespace(to=name, outbox=box) for name in ("项目组", "主控"))
    for owner, obj in (("Outbox", box), ("PeerOutbox", group), ("PeerOutbox", admin)):
        obj.put = MethodType(extract("dispatch.py", "put", "", owner=owner, uuid=uuid, float=float).put, obj)
    reply = extract("reply.py", "strip_process split _cut", "LIMIT MAX_PARTS _IMG _PROCESS _BLANKS", re=re)
    rule = extract("dispatch.py", "answer _to_admin _model_hint", "", owner="Dispatcher", reply=reply,
                   stamp=lambda ts: "fixed", orca_client=model, getattr=getattr,
                   redact=SimpleNamespace(is_safe=lambda text: text == "Unknown model"))
    command = model.agent_command("codex", "picked", "high")
    worker = SimpleNamespace(backend=SimpleNamespace(command_of=lambda target: command), clock=lambda: 1700000000,
                             group=group.to, outbox=group, admin=admin, store=store, on_answer=None)
    worker._to_admin = MethodType(rule._to_admin, worker)
    worker._model_hint = MethodType(rule._model_hint, worker)
    rule.answer(worker, "codex", "Unknown model", sender="张三")
    body, item = box.items
    check(body["text"] == "张三：Unknown model" and body["to"] == group.to, "incorrect group answer")
    check(item["to"] == admin.to and set(item) == {"id", "to", "text"}, "incorrect private model guidance")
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


def status(model, mode):
    dispatch = extract("dispatch.py", "status relaunch", "", owner="Dispatcher")
    bridge = extract("bridge.py", "_model _model_usage _relaunch", "", owner="Bridge", orca_client=model)
    info = {"codex": dict(phase="idle", since=None, lastReply=1700000000)}
    worker = SimpleNamespace(cond=nullcontext(), queues={"codex": []}, info=info, clock=lambda: 1700000120,
                             backend=SimpleNamespace(relaunch=lambda *args: mode != "close-failed"))
    worker.relaunch = MethodType(dispatch.relaunch, worker)
    peer = SimpleNamespace(targets={"codex": {"command": "codex"}}, saved_commands={})
    obj = SimpleNamespace(dispatcher=worker, peer=peer)
    obj._model_usage = MethodType(bridge._model_usage, obj)
    obj._relaunch = MethodType(bridge._relaunch, obj)
    before = dispatch.status(worker, "codex")
    if mode == "busy":
        worker.queues["codex"].append({})
    if mode == "default":
        bridge._model(obj, "codex", "picked")
    reply = bridge._model(obj, "codex", "默认" if mode == "default" else "picked")
    after = dispatch.status(worker, "codex")
    selected = model.command_model(peer.targets["codex"]["command"]) or ""
    return dict(before=before, after=after, model=selected, reply=reply)


def original():
    model = extract("orca_client.py", "agent_command norm_model command_model model_trouble",
                    "EFFORTS MODEL_RE MODEL_TROUBLE_RE MODEL_TROUBLE_MAX", re=re)
    results = {"TestGroupHintFailure": group_hint(model)}
    for mode in ("ok", "close-failed", "default", "busy"):
        results["TestModelStatusSwitch/" + mode] = status(model, mode)
    return results


def exercise(go="go"):
    expected = original()
    env = {k: v for k, v in os.environ.items() if k not in ("GOOS", "GOARCH")}
    env.update(CGO_ENABLED="0", GOENV="off", GOWORK="off", GOTOOLCHAIN="local", GOPROXY="off",
               GONOPROXY="none", GOSUMDB="off", GOVCS="*:off", GOTELEMETRY="off",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    run = subprocess.run([go, "test", "-count=1", "-json", "-run", "^Test(GroupHint|ModelStatus)",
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
            for marker in ("model-status-pair ", "answer-pair "):
                if marker in rec["Output"]:
                    check(case not in observed, "duplicate pair: " + case)
                    observed[case] = json.loads(rec["Output"].partition(marker)[2])
    check(observed.keys() == expected.keys(), "missing or extra observations")
    for case, want in expected.items():
        check(case in passed and observed[case] == want, "source comparison failed: " + case)
    return dict(source_cases=len(expected), paired=len(observed), group_hint=1, model_status=4)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go")
    print(json.dumps(exercise(parser.parse_args().go)))
