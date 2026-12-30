"""Check startup-only worktree selection using a private throwaway Orca test peer."""
from contextlib import contextmanager
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import threading

sys.dont_write_bytecode = True
import orca_cli as cli
from bootstrap import check, reply_notice
from demo import build
from host_files import message


# All selector values, including apparent paths, are synthetic CLI arguments.
CASES = (
    ([], "path:/home/ws01"),
    (["-target-home", "/home/ws01"], "path:/home/ws01"),
    (["-target-home", "/home/demoacct"], "path:/home/demoacct"),
    (["-worktree", "path:/demo/资料/Build_1.2+check"], "path:/demo/资料/Build_1.2+check"),
    (["-worktree", "name:Demo Tree"], "name:Demo Tree"),
    (["-worktree", "branch:feature/演示-2"], "branch:feature/演示-2"),
    (["-target-home", "/home/demoacct", "-worktree", "name:中文 示例"], "name:中文 示例"),
)
INVALID = (
    ["-target-home", ""],
    ["-target-home", "/tmp/demoacct"],
    ["-target-home", "/home/a"],
    ["-target-home", "/home/root"],
    ["-worktree", ""],
    ["-worktree", "path:relative"],
    ["-worktree", "path:/two words"],
    ["-worktree", "name:a/b"],
    ["-worktree", "branch:two words"],
    ["-worktree", "branch:"],
    ["-worktree", "name:" + "字" * 81],
    ["-worktree", "path:/" + "a" * 201],
    ["-worktree", "name:line\nbreak"],
    ["-worktree"],
)
TEST_PATH = "/home/ws01/fixture-checkout"
SECOND = "把 -worktree name:仅作正文 当作普通文字"
BASE = ["list", "create", "read", "wait", "send", "wait", "read"]
REUSED = ["list", "read", "wait", "send", "wait", "read"]


def environment(folder):
    return dict(os.environ, TEMP=str(folder), TMP=str(folder), TMPDIR=str(folder))


@contextmanager
def session(station, peer, options):
    with subprocess.Popen([station, "-zones-orca", peer, *options], cwd=peer.parent, env=environment(peer.parent),
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as child:
        timer = threading.Timer(120, child.kill)
        timer.start()

        def step(op, action=None, **fields):
            step.count += 1
            child.stdin.write(json.dumps(dict(op=op, **fields)).encode("ascii") + b"\n")
            child.stdin.flush()
            line = child.stdout.readline()
            check(line, f"第 {step.count} 步站端未响应")
            reply = json.loads(line)
            check(reply.get("action") == (action or op), (op, reply))
            return reply

        step.count = 0
        try:
            yield step
        finally:
            try:
                child.stdin.close()
                child.wait()
            finally:
                timer.cancel()
        check(child.returncode == 0, "站端异常退出")


def snapshot(state):
    panes = json.loads((state / "state.json").read_text(encoding="utf-8"))["panes"]
    calls = [json.loads(line) for line in (state / "trace.jsonl").read_text(encoding="utf-8").splitlines()]
    check(all(c["workspace"] == "ws01" for c in calls), "工作树参数改变了目标工作区")
    return panes, [c["action"] for c in calls]


def follow(step, first, old_handle, *, switched):
    body = "切换模型后的合成消息" if switched else SECOND
    task = message(step, "third" if switched else "second", cli.PEER, "forward", text="@codex " + body)
    check(task["body"] == body and task["session"] == first["session"] and task["thread"] == cli.THREAD, task)
    rid = task["id"]
    sent = step("assistant", id=rid, assistant={})
    expected = ["open", "list"] + (["create"] if switched else []) + ["before", "idle", "send"]
    check(sent["next"] == "wait" and sent["steps"] == expected and sent["transport"] == "orca"
          and (sent["handle"] != old_handle) == switched, sent)
    note = step("dispatch-peek", "notice")
    check(note["kind"] == "ack", note)
    cli.text_receipt(step, note, rid)
    cli.take_reply(step, rid, sent["handle"], f"离线助手已收到第 {1 if switched else 2} 条消息。", automatic=True)
    return sent["handle"]


def case(station, peer, options, selector):
    state = peer.parent / "orca-test-state"
    with session(station, peer, options) as step:
        source = "worktree" if "-worktree" in options else (
            "workspace" if selector == "path:/home/ws01" else "target-home")
        target = step("assistant-status", mode="target")
        check(target["mode"] == "target" and target["workspace"] == "ws01"
              and target["worktree"] == selector and target["source"] == source, target)
        # Even a syntactically valid selector is not an event field.
        step("status", "error", worktree="name:ignored")
        step("assistant-status", "error", mode="target", target_home="/home/otherdemo")
        step("message", "error", message=dict(id="bad", title=cli.PEER, side="L", text="合成", worktree="branch:other"))
        check(not state.exists() and not step("status")["pending"], "无效事件创建了终端或请求")
        first = message(step, "first", cli.PEER, "forward", text="@codex " + cli.INTRO)
        step("assistant", "error", id=first["id"], assistant=dict(worktree="name:ignored"))
        check(not state.exists(), "观察字段启动了测试程序")
        handle = cli.submit(step, first, state, 1)
        cli.take_reply(step, first["id"], handle, "离线助手已收到第 1 条消息。", automatic=False)
        follow(step, first, handle, switched=False)
        panes, calls = snapshot(state)
        pane, = panes
        check(calls == BASE + REUSED and pane["selector"] == selector and pane["command"] == "codex"
              and pane["handle"] == handle and pane["count"] == 2 and not pane["pending"], "创建或复用不符")

        change = message(step, "change", cli.PEER, "reply", text="/模型 TRIAL-1 HIGH")
        reply_notice(step, cli.PEER, change["text"])
        check("trial-1" in change["text"] and "旧会话没关掉" not in change["text"], change)
        panes, calls = snapshot(state)
        check(calls == BASE + REUSED + ["list", "close"] and panes == [dict(pane, closed=True)],
              "切换模型前未确认并关闭原句柄")
        replacement = follow(step, first, handle, switched=True)
        panes, calls = snapshot(state)
        old, new = panes
        check(old == dict(pane, closed=True) and new["handle"] == replacement and new["count"] == 1
              and new["command"] == "codex -m trial-1 -c model_reasoning_effort=high"
              and new["selector"] == selector and calls == BASE + REUSED + ["list", "close"] + BASE,
              "更换终端时模型参数或工作树发生偏差")
        final = step("status")
        check(not final["pending"] and not final["notices"], final)
        check(step("assistant-status", mode="target") == target, "消息或模型切换更改了启动设置")
        events = step.count

    # Independently inspect the test peer's actual list response after station exits.
    extra = subprocess.run([peer, "terminal", "list", "--environment", "ws01", "--json"],
                           cwd=peer.parent, env=environment(peer.parent), stdin=subprocess.DEVNULL,
                           capture_output=True, timeout=15, check=True)
    listed, = json.loads(extra.stdout)["result"]["terminals"]
    path = selector[5:] if selector.startswith("path:") else TEST_PATH
    check(listed["worktreePath"] == path and listed["handle"] == replacement and listed["paneTitle"] == cli.THREAD,
          "列表返回的工作树或终端不符")
    check(set(peer.parent.iterdir()) == {state, peer}, "有未清理的站端文件")
    return events, len(calls)


def exercise(binary, root):
    check(sys.platform in ("win32", "linux"), "仅支持 Windows 和 Linux")
    station = Path(binary).resolve(strict=True)
    events = calls = 0
    with tempfile.TemporaryDirectory(prefix="orca worktree ", dir=root) as tmp:
        folder = Path(tmp).resolve()
        fixture = folder / ("orca.exe" if os.name == "nt" else "orca")
        cli.build_fixture(fixture)
        for options in INVALID:
            result = subprocess.run([station, "-zones-orca", fixture, *options], cwd=folder, env=environment(folder),
                                    input=b'{"op":"status"}\n', capture_output=True, timeout=15)
            check(result.returncode != 0 and not result.stdout and not (folder / "orca-test-state").exists(),
                  "无效参数未在启动时被拒绝")
        print(f"启动阶段拒绝 {len(INVALID)} 组错误参数，未调用测试端。")
        for number, (options, selector) in enumerate(CASES, 1):
            with tempfile.TemporaryDirectory(dir=folder) as case_dir:
                peer = Path(case_dir) / fixture.name
                shutil.copy2(fixture, peer)
                count, commands = case(station, peer, options, selector)
                events += count
                calls += commands
                print(f"{number}. {selector}    同一终端复用成功，核对旧句柄后按原选择器新建终端。")
    check(not folder.exists(), "临时工作目录未清理")
    print(f"{calls} 次站端 CLI 调用，另有 {len(CASES)} 次独立列表核对。无真实工作树访问。")
    return events, len(CASES)


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-worktree-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        count, sessions = exercise(station, root)
    print(f"通过 {count} 次交互，{sessions} 个有效站端会话，已清理临时目录。")
