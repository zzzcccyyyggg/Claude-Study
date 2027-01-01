"""Compare fixed, offline WeChat bridge rules with the recovered Python source.

Only named functions and their constants are compiled from verified files.
No deployment module, launcher, GUI, account or desktop store is imported.
"""

from __future__ import annotations

import argparse
import ast
import builtins
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
from types import MethodType, SimpleNamespace
import unicodedata


ROOT = Path(__file__).resolve().parents[1]
SOURCE = ROOT / "recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib"
MANIFEST = (ROOT / "docs/ORIGINAL-DEPLOYMENT-ARCHIVE.md").read_text(encoding="utf-8").splitlines()
BUILTINS = {
    name: getattr(builtins, name)
    for name in ("ValueError all any bool dict enumerate frozenset int isinstance len list "
                 "max min next ord range set sorted str sum zip").split()
}


def extract(file, functions, constants, *, owner=None, **dependencies):
    path = SOURCE / file
    raw = path.read_bytes()
    digest = hashlib.sha256(raw).hexdigest()
    name = path.relative_to(ROOT).as_posix()
    if path.is_symlink() or f"| `{name}` | {len(raw)} | `{digest}` |" not in MANIFEST:
        raise ValueError(f"unverified archive file {name}")
    functions, constants = set(functions.split()), set(constants.split())
    module = ast.parse(raw, filename=name)
    body = module.body
    if owner:
        cls, = [c for c in body if isinstance(c, ast.ClassDef) and c.name == owner]
        body = [n for n in body if isinstance(n, ast.Assign)] + cls.body
    nodes = []
    for node in body:
        if isinstance(node, ast.FunctionDef) and node.name in functions:
            if node.decorator_list:
                if (owner != "OrcaClient" or node.name not in ("why", "retry_id")
                        or len(node.decorator_list) != 1 or not isinstance(node.decorator_list[0], ast.Name)
                        or node.decorator_list[0].id != "staticmethod"):
                    raise ValueError(node.name)
                node.decorator_list = []
            functions.remove(node.name)
        elif (isinstance(node, ast.Assign) and len(node.targets) == 1
              and isinstance(node.targets[0], ast.Name) and node.targets[0].id in constants):
            constants.remove(node.targets[0].id)
        else:
            continue
        if any(isinstance(n, (ast.Import, ast.ImportFrom)) for n in ast.walk(node)):
            raise ValueError(f"unexpected import in {file}")
        nodes.append(node)
    if functions or constants:
        raise ValueError((file, functions, constants))
    env = dict(dependencies, __builtins__=BUILTINS)
    exec(compile(ast.Module(body=nodes, type_ignores=[]), name, "exec"), env)
    return SimpleNamespace(**{key: value for key, value in env.items() if key != "__builtins__"})


def original_rules():
    orca = extract("orca_client.py", "", "MODEL_RE EFFORTS", re=re)
    run = extract("run.py", "_contact_ok _plain_ok _no_at parse_contacts parse_groups confirmed fresh_status",
                  "CONTACTS_MAX GROUPS_MAX AGENTS GROUP_MEMBERS_MAX BRACKETS YES STALE",
                  orca_client=orca, json=SimpleNamespace(loads=json.loads))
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
    gate = extract("gate.py", "member_of strip_at group_incoming", "_H NO_COMMANDS", re=re, sanitize=clean,
                   decide=decide, group_title_matches=common.group_title_matches, same_name=common.same_name)
    return run, decide, gate, backend_rules(common)


def backend_rules(common):
    # No class constructors, client factory or process-running method is loaded.
    client = extract("orca_client.py", "why retry_id send wait_idle screen",
                     "UNREACHABLE_CODES NO_TERMINAL_CODES BLOCKED_RE", owner="OrcaClient", re=re)
    screen = extract("screen_diff.py",
                     "_tail looks_like_agent asks_human _clean_line _is_chrome _find_prompt _new_lines "
                     "extract _indent _segments _dedent _is_tool _drop_lines _only_words",
                     "_BOX _ONLY_BOX _EDGE _SPINNER CHROME SIGNATURE WAITING SCREEN_TAIL _PROMPT BULLETS "
                     "_TOOL_HEAD _TOOL_HEAD_WITH_RESULT _RESULT_MARK _CLAUSE _COLLAPSED _TIP",
                     squash=common.squash, re=re)
    screen.CHROME["default"] = screen.CHROME["claude"] + screen.CHROME["codex"]
    attach = extract("attach.py", "for_agent", "_PATH_MENTION", re=re)
    backend = extract("backend.py", "_mode submit collect",
                      "IDLE_BEFORE_SEND_MS WAIT_CHUNK_MS MIN_TURN_SECS BLOCKED_POLL_SECS",
                      owner="OrcaBackend", screen_diff=screen, attach=attach)
    return client, backend


def original_backend(rules, event):
    client, backend = rules
    handle, agent = "term_sample", event["agent"]
    frames = iter(event["frames"])
    calls, sleeps, submissions = [], [], []

    def consume(args, timeout=30):
        frame = next(frames)
        kind = frame["kind"]
        expected = {"before": "read", "after": "read", "probe": "read", "idle": "wait"}.get(kind, kind)
        if args[:2] != ["terminal", expected] or expected not in ("read", "wait", "send"):
            raise ValueError("unexpected synthetic operation")
        calls.append([args, timeout * 1000])
        return frame["envelope"]

    fake = SimpleNamespace(call=consume, why=client.why, retry_id=client.retry_id)
    for name in ("send", "screen", "wait_idle"):
        setattr(fake, name, MethodType(getattr(client, name), fake))
    state = SimpleNamespace(targets={agent: {"agent": agent}}, handles={agent: handle},
                            _own=lambda target, create: (handle, None, False), _client=lambda target: fake,
                            clock=lambda: sum(sleeps), sleep=sleeps.append)
    state._mode = MethodType(backend._mode, state)
    submitted = backend.submit(state, agent, event["text"])
    submissions.append(submitted)
    if event.get("again"):
        if submitted["ok"] or not submitted.get("retry"):
            raise ValueError("missing retry receipt")
        submitted = backend.submit(state, agent, event["text"], retry=submitted["retry"])
        submissions.append(submitted)
    collected = None
    if submitted["ok"]:
        collected = backend.collect(state, agent, submitted["before"], lambda elapsed, **kw: None)
    if next(frames, None) is not None:
        raise ValueError("unused synthetic frame")
    return dict(submit=submissions, collect=collected, calls=calls, sleeps=sleeps)


def backend_samples():
    def ok(kind, **result):
        return dict(kind=kind, envelope=dict(ok=True, result=result))

    def failure(kind, code, **more):
        return dict(kind=kind, envelope=dict(ok=False, error=dict(code=code, **more)))

    def read(kind, *lines, source="screen"):
        return ok(kind, terminal=dict(handle="term_sample", source=source, tail=lines))

    def send(**prompt):
        return ok("send", send=dict(accepted=True, prompt=prompt))

    before = read("before", "90% context left")
    idle = ok("idle", wait=dict(satisfied=True))
    started = send(stages=["turn_started"])
    wait = ok("wait", wait=dict(satisfied=True))
    answer = read("after", "› 核对 合成/表格.txt", "• 只有这句答复")
    blocked = ok("wait", wait=dict(satisfied=False, blockedReason="permission"))
    blank = read("after", "90% context left")
    probe = failure("wait", "runtime_timeout")
    path = "核对 @合成/表格.txt"
    cases = []

    def case(*frames, text=path, agent="codex", again=False):
        cases.append(dict(agent=agent, text=text, frames=frames, again=again))

    for text, echo in [
        (path, "核对 合成/表格.txt"), ("核对 @合成/表格.txt\n补充 @合成/说明", "核对 合成/表格.txt\n补充 合成/说明"),
        ("通知 @合成", "通知 @合成 "), ("通知 @合成  \n", "通知 @合成 "),
        ("留存 a@合成/表格", "留存 a@合成/表格"), ("读 @甲@乙/丙", "读 @甲@乙/丙 "),
        ("读\t@合成/表格", "读\t合成/表格"), ("核对 @甲/一 @乙/二", "核对 甲/一 乙/二"),
    ]:
        case(before, idle, started, wait, read("after", *("› " + echo).split("\n"), "• 只有这句答复"), text=text)
    case(read("before", "? for shortcuts"), idle, started, wait,
         read("after", "❯ " + path, "● 已核对"), agent="claude")
    case(before, idle, started, wait,
         read("after", "› 核对 合成/表格.txt", "• Explored", "  └ Read example.txt", "• 已核对"))
    case(before, idle, started, wait, read("after", "› 你好", "• 你好，已收到"), text="你好")
    case(before, idle, started, wait, read("after", "90% context left", "• 没有回显"))
    for old in (send(provider="old-host"), send(provider="unsupported"), send(observation="unsupported")):
        case(before, idle, old, wait, answer)
    case(failure("before", "terminal_not_found"))
    case(read("before", "旧输出", source="output"))
    case(before, ok("idle", wait=dict(satisfied=False)))
    case(before, failure("idle", "timeout"))
    case(before, failure("idle", "runtime_unavailable"))
    case(before, idle, ok("send", send=dict(accepted=False)))
    case(before, idle, send(observation="incarnation_replaced"))
    case(before, idle, send(observation="permission", requestId="request-1"))
    case(before, idle, send(stages=[], requestId="request-1"))
    lost = failure("send", "connection_closed", data=dict(orchestrationRequestId="request-1"))
    case(before, idle, lost)
    case(before, idle, lost, before, send(stages=["turn_started"], requestId="request-1"),
         wait, answer, again=True)
    for middle in (
        [failure("wait", "timeout")], [failure("wait", "other", message=" TIMEOUT ")],
        [probe, read("probe", "90% context left")], [blocked, blocked], [wait, blank],
        [ok("wait", wait=dict(satisfied=False, blockedReason="not a reason"))],
    ):
        case(before, idle, started, *middle, wait, answer)
    case(before, idle, started, *([wait, blank] * 11))
    case(before, idle, started, probe, failure("probe", "terminal_exited"))
    case(before, idle, started, ok("wait", wait=dict(status="exited")))
    case(before, idle, started, failure("wait", "terminal_not_found"))
    case(before, idle, started, wait, read("after", "旧输出", source="output"))
    return cases


def samples():
    contacts = [{"name": "@主控"}, {"name": "备用", "agent": "codex"}]
    group = dict(name="项目组", self="@＠助手", members=["@张三", "＠李四"], agent="codex")
    room = dict(contacts=contacts, groups=[group])
    rosters = [
        room, dict(room, private=False), dict(room, group=False), dict(room, private=False, group=False),
        dict(contacts=[{"name": "重复"}, {"name": "重复"}]), dict(contacts=[]),
        dict(contacts=[{"name": f"合成{i}"} for i in range(5)]),
        dict(contacts=[{"name": f"合成{i}"} for i in range(6)]),
    ]
    for change in [
        {"self": "＠"}, {"name": "@主控"}, {"members": ["张三", "@张三"]},
        {"members": ["＠甲", "@"]}, {"members": ["@A", "a"]}, {"members": ["甲"]},
        {"members": [f"@合成{i}" for i in range(10)]}, {"members": [f"@合成{i}" for i in range(11)]},
        {"model": "example-1", "effort": "ultra"}, {"agent": "claude", "effort": "ultra"},
    ]:
        rosters.append(dict(room, groups=[dict(group, **change)]))
    messages = [
        dict(ocr="核对原稿", copied="核对原稿[微笑]"), dict(ocr="/奢停", copied="/暂停"),
        dict(ocr="文件 123", copied="文件１２３"), dict(ocr="甲\n乙", copied="甲  \r\n\u200b乙"),
        dict(ocr="原始文字", copied="完全不同的正文"), dict(ocr="原始文字", copied="完全不同的正文", retried=True),
        dict(ocr="仅有一份"), dict(ocr="全文", notified="全文"), dict(ocr="", copied="一"),
    ]
    for suffix in ("…", "...", "⋯", ""):
        messages.append(dict(ocr="原始文字", copied="完全不同的正文", retried=True, notified="原始文字" + suffix))
    for length in (8, 9, 13, 14, 20):
        messages.append(dict(ocr="甲" * length, copied="乙乙" + "甲" * (length - 2)))
    base = dict(title="项目组（3）", sender="张三", side="L", ocr="@助手 核对")
    groups = [dict(base, ocr=s, copied=s) for s in (
        "@助手 核对", "＠助手\u2005核对", "正文 @ 助手 补充", "没有提及", "@助手", "@助手 /状态",
        "@助手 正文[微笑]", "引用人：@助手 原文\n- - - -\n新内容",
    )]
    groups.extend([base, dict(base, copied="复制了另一段话"), dict(base, side="R"),
                   dict(base, sender="陌生人"), dict(base, sender="@张三"),
                   dict(base, sender="李四", retry_copy=base["ocr"]),
                   dict(base, media=True, retry_copy=base["ocr"])])
    answers = ["", "y", " YES  ", "Y", "是", "好", "是的", "n", "yeah", "yes please", "ｙ"]
    statuses = [dict(now=1000, status={"updatedAt": stamp}, since=since)
                for stamp, since in ((910, None), (909, None), (1001, None), (930, 930), (930, 931),
                                     ("1000", None), (1000.0, None), (None, None))]
    return dict(rosters=rosters, room=room, messages=messages, groups=groups, answers=answers,
                statuses=statuses, backend=backend_samples())


def original(data):
    run, decide, gate, backend = original_rules()

    def roster(item):
        text = json.dumps(item, ensure_ascii=False)
        contacts = run.parse_contacts(text)
        groups = run.parse_groups(text, contacts)
        return dict(names=[p["name"] for p in contacts or []], groups=groups or [],
                    bad=contacts is None or groups is None)

    group = roster(data["room"])["groups"][0]
    cfg = dict(group=group["name"], self=group["self"], members=group["members"])

    def message(event):
        # The pure gate takes the already collected copy. UI relocation
        # and the wait for that copy are exercised by Go integration tests.
        cand = dict(event)
        if "retry_copy" in cand:
            cand["copied"] = cand.pop("retry_copy")
        result, = gate.group_incoming(cand, cfg)
        return list(result)

    def fresh(status, now, since):
        store = SimpleNamespace(load=lambda key, default=None: status if key == "status.json" else default)
        return run.fresh_status(store, now, since) is not None

    return dict(rosters=list(map(roster, data["rosters"])),
                messages=[decide.decide(**e) for e in data["messages"]],
                groups=list(map(message, data["groups"])),
                answers=list(map(run.confirmed, data["answers"])),
                statuses=[fresh(**s) for s in data["statuses"]],
                backend=[original_backend(backend, e) for e in data["backend"]])


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go", help="path to the installed Go executable")
    options = parser.parse_args()
    data = samples()
    expected = original(data)
    env = dict(os.environ, GOPROXY="off", GOSUMDB="off", GOTOOLCHAIN="local", GOTELEMETRY="off",
               GOFLAGS="", GOWORK="off")
    result = subprocess.run([options.go, "run", "-mod=readonly", "-buildvcs=false",
                             "./wxbridge/testdata/source_compare"], cwd=ROOT, env=env,
                            input=json.dumps(data).encode(), stdout=subprocess.PIPE, check=True, timeout=180)
    actual = json.loads(result.stdout)
    counts = {key: len(items) for key, items in expected.items()}
    if counts != {key: len(items) for key, items in actual.items()}:
        raise ValueError("missing or unexpected comparison cases")
    differences = [dict(section=key, index=i, source=want, go=actual[key][i])
                   for key, items in expected.items() for i, want in enumerate(items) if actual[key][i] != want]
    print(json.dumps(dict(checked=sum(counts.values()), sections=counts, differences=differences)))
    return int(bool(differences))


if __name__ == "__main__":
    raise SystemExit(main())
