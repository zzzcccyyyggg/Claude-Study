"""Let the local test terminal request one ZIP job and read its returned filename."""

import base64
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
import orca_cli as cli
from bootstrap import check
from demo import build
from host_files import message
from orca_handoff import HandoffError, handoff


def second_turn(step, first, state, handle, content=cli.CONTENT):
    packet = dict(name=cli.NAME, data=base64.b64encode(content).decode("ascii"))
    upload = message(step, "upload", cli.PEER, "buffer", attachment=packet)
    message(step, "caption", cli.PEER, "buffer", text="@codex " + cli.CAPTION)
    task, = step("advance", "flushed", seconds=4)["items"]
    check(task["action"] == "forward" and task["id"] != first["id"] and task["session"] == first["session"]
          and task["attachments"] == task["uploaded"] == 1 and task["body"] == cli.BODY, task)
    check(cli.submit(step, task, state, 2) == handle, "第二轮没有复用原终端")
    request = state / f"request-{handle}.json"
    check(json.loads(request.read_text(encoding="utf-8")) == dict(
        version=1, workspace=task["work"], title=task["thread"], handle=handle,
        count=2, op="archive", file=cli.NAME), "测试终端未为本轮附件提出唯一的打包请求")
    step("assistant", "error", id=first["id"], assistant={})
    return dict(task, inbound=upload["inbound"])


def one_handoff(step, state, task, handle):
    # Observe the adapter's real station requests. It alone submits the fixed task.
    submissions = []

    def observed(op, *args, **fields):
        if op == "assistant-pc":
            call = fields["pc"]
            check(call["thread"] == task["thread"] and call["handle"] == handle
                  and call["argv"] == ["pc", "--站", "1", "run", "ZIP打包",
                                      "data/transfer/in/" + task["inbound"]["name"]], "工具请求与本轮不匹配")
            submissions.append((fields.get("id"), call["argv"][4]))
            check(submissions == [(task["id"], "ZIP打包")], "交接目标错误或重复提交")
        return step(op, *args, **fields)

    job = handoff(observed, state, task, handle)
    trace = job["requests"]
    check(job["job"] and job["slot"] == 1 and job["result"] and job["archive"] == f'packed-{job["job"]}.zip'
          and trace.count("run") == trace.count("get") == 1, "未收到单次打包任务的完整回执")
    claimed = state / f"claimed-{handle}-2.json"
    result = state / f"result-{handle}.json"
    check(claimed.is_file() and result.is_file() and not list(state.glob("request-*.json")),
          "工具交接后未留下本轮标记或没有消费原请求")
    snapshot = claimed.read_bytes(), result.read_bytes()
    try:
        handoff(observed, state, task, handle)
    except HandoffError:
        pass
    else:
        raise RuntimeError("已交接的请求被重复接受")
    check(submissions == [(task["id"], "ZIP打包")] and snapshot == (claimed.read_bytes(), result.read_bytes()),
          "重复交接改变了原回执或再次提交固定任务")
    pending, = step("assistant-status", mode="collect")["items"]
    check(pending["id"] == task["id"] and pending["handle"] == handle and pending["next"] == "wait"
          and pending["has_result"] and not pending["can_compute"], pending)
    cli.check_calls(state, 2, handle, collected=False)
    return job


def exercise(binary, root, *, large=False):
    check(sys.platform in ("win32", "linux"), "Orca 子进程示例仅支持 Windows 和 Linux")
    content = cli.CONTENT
    if large:
        from results import sample
        content = sample()
    binary = Path(binary).resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix="orca tool ", dir=root) as tmp:
        folder = Path(tmp).resolve()
        fixture = folder / ("orca.exe" if os.name == "nt" else "orca")
        state = folder / "orca-test-state"
        cli.build_fixture(fixture)
        with cli.session(binary, fixture, folder) as step:
            route = step("status")
            check(route["linked"] and route["files"] and route["mode"] == "auto" and not route["pending"], route)
            first = message(step, "intro", cli.PEER, "forward", text="@codex " + cli.INTRO)
            handle = cli.submit(step, first, state, 1)
            cli.take_reply(step, first["id"], handle, "离线助手已收到第 1 条消息。", automatic=False)
            cli.check_calls(state, 1, handle, collected=True)
            check(not list(state.glob("request-*.json")), "普通文字触发了工具请求")
            print("1. 主控私聊完成第一轮，普通消息没有触发工具请求。")

            with (state / "tool-profile").open("xb") as profile:
                profile.write(b"zip-v1")
            task = second_turn(step, first, state, handle, content)
            job = one_handoff(step, state, task, handle)
            print("2. 测试终端请求打包，算力站执行一次 ZIP 打包，重复交接被拒绝。")

            expected = f'已将附件打包为「{job["archive"]}」。'
            offer = cli.take_reply(step, task["id"], handle, expected, automatic=True)
            check(offer["file"]["name"] == job["archive"] and offer["file"]["size"] == job["size"], "答复中的文件名与可领取文件不符")
            size = cli.claim_zip(step, offer, content)
            if large:
                trace = job["requests"]
                check(trace[:5] == ["put", "xfer.pc", "chunk", "commit", "run"]
                      and trace[-4:] == ["get", "xfer.pc", "want", "sum"], trace)
                print(f"   分块上传 {len(content)} 字节，下载 {size} 字节。")
            step("assistant", "error", id=task["id"], assistant={})
            step("dispatch-peek", "error")
            check(not step("assistant-status")["items"], "有未收取的回合")
            final = step("status")
            check(not final["pending"] and not final["notices"], final)
            live = step("runtime-status")
            check(not live["files"]["results"] and live["stations"][0]["process"], live)
            calls = cli.check_calls(state, 2, handle, collected=True)
            events = step.count
        check(set(folder.iterdir()) == {fixture, state} and not list(state.glob("result-*.json")),
              "测试程序未收取结果或站端留有临时文件")
        print(f"3. {calls} 次独立 CLI 调用，主循环读回答复，原私聊领取 {size} 字节 ZIP，解包内容一致。")
    check(not folder.exists(), "临时目录未清理")
    return events, 1


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-orca-tool-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        if sys.argv[1:] not in ([], ["--large"]):
            raise SystemExit("Usage: python scripts/orca_tool.py [--large]")
        count, sessions = exercise(station, root, large=bool(sys.argv[1:]))
    print(f"通过 {count} 次交互，启动 {sessions} 个站端会话，已清理临时目录。")
