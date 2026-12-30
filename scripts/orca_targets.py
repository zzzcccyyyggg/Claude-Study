"""Exercise per-thread worktrees with a throwaway Orca peer and one local ZIP job."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

sys.dont_write_bytecode = True
import orca_cli as cli
import orca_tool as tool
from bootstrap import check, reply_notice
from demo import build
from host_files import message
from orca_worktree import BASE, REUSED, environment, session, snapshot


CLAUDE = "ext-claude"
SECOND = "ext-claude-2"
SECOND_PEER = "值班员"
GROUP = "ext-codex-g1"
LOCAL = "name:Claude 资料"
GLOBAL = "branch:global/演示"
HOME = "/home/demoacct"
TARGETS = {"claude": {"environment": "ws01"}, "codex": {"environment": "ws01"}}
CUSTOM = {"worktree": GLOBAL, "targets": dict(TARGETS, claude=dict(environment="ws01", worktree=LOCAL))}
NO_DIRECTORY = {"targets": TARGETS}


def encoded(value):
    return json.dumps(value, ensure_ascii=False).encode("utf-8")


def rejected(station, fixture):
    folder = fixture.parent
    config = folder / "invalid.json"
    cases = [
        ("missing", config, None),
        ("relative", config.name, encoded(CUSTOM)),
        ("json", config, b"{"),
        ("oversize", config, b"{}" + b" " * 65535),
        ("duplicate", config, b'{"worktree":"name:A","worktree":"name:B"}'),
        ("options", config, encoded(CUSTOM)),
        ("worktree", config, encoded(dict(CUSTOM, worktree="path:relative"))),
    ]
    for key, value in (("environment", "ws02"), ("mode", "attach"), ("command", "custom-demo"),
                       ("title", "other"), ("worktree", "name:bad/tree")):
        target = dict(CUSTOM["targets"]["claude"], **{key: value})
        cases.append((key, config, encoded(dict(CUSTOM, targets=dict(TARGETS, claude=target)))))
    for label, arg, content in cases:
        if content is not None:
            config.write_bytes(content)
        extra = ["-worktree", "name:conflict"] if label == "options" else []
        result = subprocess.run([station, "-zones-orca", fixture, "-target-config", arg, *extra],
                                cwd=folder, env=environment(folder), input=b'{"op":"status"}\n',
                                capture_output=True, timeout=15)
        check(result.returncode != 0 and not result.stdout and not (folder / "orca-test-state").exists(),
              f"启动阶段未拒绝错误配置 {label}")
    return len(cases)


def target(step, thread, selector, source):
    row = step("assistant-status", mode="target", id=thread)
    check(row["mode"] == "target" and row["workspace"] == "ws01" and row["thread"] == thread
          and row["worktree"] == selector and row["source"] == source, row)


def zipped_turns(step, state):
    first = message(step, "intro", cli.PEER, "forward", text="@codex " + cli.INTRO)
    handle = cli.submit(step, first, state, 1)
    cli.take_reply(step, first["id"], handle, "离线助手已收到第 1 条消息。", automatic=False)
    cli.check_calls(state, 1, handle, collected=True)
    with (state / "tool-profile").open("xb") as profile:
        profile.write(b"zip-v1")
    task = tool.second_turn(step, first, state, handle)
    job = tool.one_handoff(step, state, task, handle)
    expected = f'已将附件打包为「{job["archive"]}」。'
    offer = cli.take_reply(step, task["id"], handle, expected, automatic=True)
    check(offer["file"]["name"] == job["archive"] and offer["file"]["size"] == job["size"], offer["file"])
    check(cli.claim_zip(step, offer) == job["size"], "领取文件大小不符")
    check(cli.check_calls(state, 2, handle, collected=True) == 13 and not list(state.glob("result-*.json")),
          "打包结果未被准确消费")
    return handle


def receipt(step, item, rid, thread):
    if thread not in (GROUP, SECOND):
        cli.text_receipt(step, item, rid)
        return
    if thread == GROUP:
        title = cli.GROUP
        check(item["to"] == "项目组" and "张三" in item["parts"][0], item)
    else:
        title = SECOND_PEER
        check(item["to"] == title, item)
    check(item["request"] == rid and item["parts"], item)
    before = [dict(side="L", text="合成前文")]
    proof = []
    for part in item["parts"]:
        after = before + [dict(side="R", text=part)]
        proof.append(dict(title=title, before=before, checks=[dict(after=after)]))
        before = after
    check(step("verify-delivery", "ack", id=item["id"], delivery=proof)["id"] == item["id"], item)
    step("ack", "error", id=item["id"])


def turn(step, mid, thread, count=1, previous=None):
    if thread == GROUP:
        task = message(step, mid, cli.GROUP, "forward", sender="张三", text="@助手 合成群消息 " + mid)
    elif thread == SECOND:
        task = message(step, mid, SECOND_PEER, "forward", text="第二位联系人确认资料")
    else:
        agent = "claude" if thread == CLAUDE else "codex"
        task = message(step, mid, cli.PEER, "forward", text=f"@{agent} 合成私聊 {mid}")
    rid = task["id"]
    check(task["thread"] == thread and task["work"] == "ws01" and task["comm"] == "ws02", task)
    sent = step("assistant", id=rid, assistant={})
    expected = ["open", "list"] + ([] if previous else ["create"]) + ["before", "idle", "send"]
    check(sent["thread"] == thread and sent["steps"] == expected and sent["next"] == "wait"
          and (not previous or previous == sent["handle"]), sent)
    note = step("dispatch-peek", "notice")
    check(note["kind"] == "ack", note)
    receipt(step, note, rid, thread)
    done = step("assistant", id=rid, assistant={})
    check(done["id"] == rid and done["handle"] == sent["handle"] and done["next"] == "completed"
          and done["steps"] == ["wait", "after"], done)
    step("advance", "flushed", seconds=3)
    out = step("dispatch-peek", "outbox")
    check(f"离线助手已收到第 {count} 条消息。" in "".join(out["parts"]) and "attachment" not in out, out)
    receipt(step, out, rid, thread)
    return done["handle"]


def mixed(step, state):
    target(step, CLAUDE, LOCAL, "target")
    target(step, cli.THREAD, GLOBAL, "worktree")
    target(step, GROUP, GLOBAL, "worktree")
    step("assistant-status", "error", mode="target")
    step("assistant-status", "error", mode="target", id="ext-codex-g9")
    step("assistant-status", "error", mode="target", id=CLAUDE, worktree="name:override")
    step("message", "error", message=dict(id="bad", title=cli.PEER, side="L", text="合成", targets=TARGETS))
    message(step, "outside", "陌生人", "drop", text="@claude 合成")
    check(not state.exists() and not step("status")["pending"], "查询或无效消息创建了终端或请求")

    codex = zipped_turns(step, state)
    group = turn(step, "group1", GROUP)
    claude = turn(step, "claude1", CLAUDE)
    before, calls = snapshot(state)
    expected = [(cli.THREAD, codex, GLOBAL, "codex"), (GROUP, group, GLOBAL, "codex"),
                (CLAUDE, claude, LOCAL, "claude")]
    check(calls == BASE + REUSED + BASE + BASE and len({codex, group, claude}) == 3
          and [(p["title"], p["handle"], p["selector"], p["command"]) for p in before] == expected,
          "私聊和群聊的终端或工作树不一致")

    change = message(step, "change", cli.PEER, "reply", text="/模型 TRIAL-1 HIGH")
    reply_notice(step, cli.PEER, change["text"])
    check("trial-1" in change["text"] and "旧会话没关掉" not in change["text"], change)
    panes, switched = snapshot(state)
    check(switched == calls + ["list", "close"] and panes == before[:2] + [dict(before[2], closed=True)],
          "切换模型时未准确关闭 Claude 私聊的旧终端")
    replacement = turn(step, "claude2", CLAUDE)
    turn(step, "group2", GROUP, 2, group)
    turn(step, "codex3", cli.THREAD, 3, codex)
    final, calls = snapshot(state)
    a, b, old, new = final
    check(calls == switched + BASE + REUSED * 2 and a == dict(before[0], count=3)
          and b == dict(before[1], count=2) and old == panes[2] and replacement not in {codex, group, claude}
          and new["handle"] == replacement and new["selector"] == LOCAL and new["title"] == CLAUDE
          and new["command"] == "claude --model trial-1 --effort high", "终端重建或复用不符")
    target(step, CLAUDE, LOCAL, "target")
    final_status = step("status")
    check(not final_status["pending"] and not final_status["notices"], final_status)
    contacts = [dict(name=p, agent="claude") for p in (cli.PEER, SECOND_PEER)]
    step("roster", roster=dict(contacts=contacts))
    step("assistant-status", "error", mode="target", id=GROUP)
    message(step, "retired", cli.GROUP, "drop", sender="张三", text="@助手 移除群聊之后")
    check(snapshot(state) == (final, calls), "名单外请求触发了终端调用")
    target(step, SECOND, GLOBAL, "worktree")
    step("roster", roster=dict(contacts=contacts[::-1]))
    target(step, SECOND, GLOBAL, "worktree")
    target(step, CLAUDE, LOCAL, "target")
    second = turn(step, "second", SECOND)
    panes, prior = snapshot(state)
    check(prior == calls + BASE and panes[:-1] == final and panes[-1]["title"] == SECOND
          and panes[-1]["handle"] == second and panes[-1]["selector"] == GLOBAL
          and panes[-1]["command"] == "claude", "换序后第二位联系人继承了首位的模型或目录")
    step("roster", roster=dict(contacts=contacts[:1]))
    step("assistant-status", "error", mode="target", id=SECOND)
    message(step, "removed", SECOND_PEER, "drop", text="已移除的私聊")
    check(snapshot(state) == (panes, prior), "撤销名单后仍调用了终端")
    return len(prior)


def fallback(step, state, home):
    selector, source = ("path:" + HOME, "target-home") if home else ("path:/home/ws01", "workspace")
    target(step, GROUP, selector, source)
    for thread in (CLAUDE, cli.THREAD):
        step("assistant-status", "error", mode="target", id=thread)
    task = message(step, "private", cli.PEER, "forward", text="@claude 私聊没有指定目录")
    # The queue acknowledges the message before the first terminal operation.
    early = step("dispatch-peek", "notice")
    check(early["kind"] == "ack", early)
    cli.text_receipt(step, early, task["id"])
    step("assistant", "error", id=task["id"], assistant={})
    stopped = message(step, "cancel", cli.PEER, "reply", text="/停")
    reply_notice(step, cli.PEER, stopped["text"])
    check(not step("status")["pending"], "私聊未成功撤回")
    check(not state.exists(), "私聊没有可用目录时仍调用了 CLI")
    handle = turn(step, "group", GROUP)
    panes, calls = snapshot(state)
    pane, = panes
    check(calls == BASE and pane["title"] == GROUP and pane["handle"] == handle and pane["selector"] == selector,
          "群聊终端没有使用预期目录")
    return len(calls)


def exercise(binary, root):
    check(sys.platform in ("win32", "linux"), "仅支持 Windows 和 Linux")
    station = Path(binary).resolve(strict=True)
    events = calls = 0
    cases = [(CUSTOM, True), (NO_DIRECTORY, True), (NO_DIRECTORY, False)]
    with tempfile.TemporaryDirectory(prefix="orca targets ", dir=root) as tmp:
        folder = Path(tmp).resolve()
        fixture = folder / ("orca.exe" if os.name == "nt" else "orca")
        cli.build_fixture(fixture)
        invalid = rejected(station, fixture)
        print(f"启动时拒绝 {invalid} 组错误配置，未启动测试终端。")
        for number, (settings, home) in enumerate(cases, 1):
            with tempfile.TemporaryDirectory(dir=folder) as child:
                peer = Path(child) / fixture.name
                shutil.copy2(fixture, peer)
                state = peer.parent / "orca-test-state"
                config = peer.parent / "合成目标.json"
                data = encoded(settings)
                config.write_bytes(data)
                options = (["-target-home", HOME] if home else []) + ["-target-config", config]
                with session(station, peer, options) as step:
                    if settings is CUSTOM:
                        calls += mixed(step, state)
                        print("1. 私聊与群聊分配独立终端，原私聊领取 ZIP。切换模型仅更换 Claude 终端。")
                    else:
                        calls += fallback(step, state, home)
                        source = "指定家目录" if home else "工作区编号"
                        print(f"{number}. 私聊缺少目录时未启动终端，群聊按{source}确定目录。")
                    events += step.count
                check(config.read_bytes() == data and set(peer.parent.iterdir()) == {config, peer, state},
                      "站端改写了配置或临时文件未清理")
    check(not folder.exists(), "临时目录未清理")
    print(f"通过 {calls} 次测试 CLI 调用，所有目录选择器均为合成标识。")
    return events, len(cases)


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-targets-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        count, sessions = exercise(station, root)
    print(f"通过 {count} 次交互，启动 {sessions} 个有效站端会话，已清理临时目录。")
