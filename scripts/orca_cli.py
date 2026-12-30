"""Drive two turns through a throwaway local Orca CLI and one fixed ZIP job."""

import base64
from contextlib import contextmanager
import io
import json
import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import threading
import zipfile

sys.dont_write_bytecode = True
from bootstrap import check, reply_notice
from demo import ROOT, build
from host_files import message
from integrated_route import GROUP, PEER, tick
from results import delivery


NAME = "合成记录.txt"
CONTENT = "从通信区到隔离区，再从算力站回到原私聊。\n".encode("utf-8")
THREAD = "ext-codex"
INTRO = '请核对 "合成记录" 的标题'
CAPTION = "请打包合成记录"
BODY = CAPTION + " data/transfer/in/" + NAME


def build_fixture(path):
    go = shutil.which("go")
    check(go, "需要在 PATH 中提供 Go 1.26 或更高版本")
    env = dict(os.environ)
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    env.update(CGO_ENABLED="0", GOENV="off", GOWORK="off", GOTOOLCHAIN="local",
               GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTELEMETRY="off", GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    subprocess.run([go, "build", "-o", path, "./scripts/testdata/orca"], cwd=ROOT, env=env, check=True)


@contextmanager
def session(station, fixture, folder):
    env = dict(os.environ, TEMP=str(folder), TMP=str(folder), TMPDIR=str(folder))
    with subprocess.Popen([station, "-zones-orca", fixture], cwd=folder, env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        timer = threading.Timer(120, proc.kill)
        timer.start()

        def step(op, action=None, **fields):
            step.count += 1
            raw = json.dumps(dict(op=op, **fields), separators=(",", ":")).encode("ascii")
            proc.stdin.write(raw + b"\n")
            proc.stdin.flush()
            line = proc.stdout.readline()
            check(line, (step.count, op, "站端提前退出"))
            result = json.loads(line)
            check(result.get("action") == (action or op), (step.count, op, result))
            return result

        step.count = 0
        try:
            yield step
        finally:
            try:
                proc.stdin.close()
                proc.wait()
            finally:
                timer.cancel()
        check(proc.returncode == 0, f"站端退出码 {proc.returncode}")


def check_calls(state, turn, handle, *, collected):
    lines = (state / "trace.jsonl").read_text(encoding="utf-8").splitlines()
    calls = [json.loads(line) for line in lines]
    submit = ["list", "create", "read", "wait", "send"]
    collect = ["wait", "read"]
    expected = submit if turn == 1 else submit + collect + ["list", "read", "wait", "send"]
    if collected:
        expected = expected + collect
    check([call["action"] for call in calls] == expected, "实际调用次序与预期不符")
    check(all(c["workspace"] == "ws01" and c.get("title", "") == ("" if c["action"] == "list" else THREAD)
              for c in calls), "CLI 调用了其他工作区或终端")
    sends = [c for c in calls if c["action"] == "send"]
    check([c["count"] for c in sends] == list(range(1, turn + 1)), "出现重复提交或漏交")
    check([c["text_bytes"] for c in sends] == [len(s.encode("utf-8")) for s in (INTRO, BODY)[:turn]],
          "实际收到的正文参数长度不符")
    pane, = json.loads((state / "state.json").read_text(encoding="utf-8"))["panes"]
    check(pane["handle"] == handle and pane["title"] == THREAD and pane["workspace"] == "ws01"
          and pane["count"] == turn and pane["pending"] == (not collected), "终端复用状态不符")
    return len(calls)


def text_receipt(step, item, rid):
    check(item["request"] == rid and item["to"] == PEER and item["parts"], item)
    before = [dict(side="L", text="合成前文")]
    proof = []
    for part in item["parts"]:
        after = before + [dict(side="R", text=part)]
        proof.append(dict(title=PEER, before=before, checks=[dict(after=after)]))
        before = after
    ack = step("verify-delivery", "ack", id=item["id"], delivery=proof)
    check(ack["id"] == item["id"], ack)
    step("ack", "error", id=item["id"])


def submit(step, task, state, turn):
    rid = task["id"]
    check(task["work"] == "ws01" and task["comm"] == "ws02" and task["peer"] == PEER
          and task["agent"] == "codex" and task["thread"] == THREAD, task)
    sent = step("assistant", id=rid, assistant={})
    expected = ["open", "list"] + (["create"] if turn == 1 else []) + ["before", "idle", "send"]
    check(sent["id"] == rid and sent["steps"] == expected and sent["next"] == "wait"
          and sent["can_compute"] and sent["thread"] == THREAD, sent)
    handle = sent["handle"]
    check(re.fullmatch(r"term_lab-[0-9]{8}", handle), "测试终端编号不合法")
    early = step("dispatch-peek", "notice")
    check(early["kind"] == "ack", early)
    text_receipt(step, early, rid)
    check_calls(state, turn, handle, collected=False)
    return handle


def take_reply(step, rid, handle, expected, *, automatic):
    if automatic:
        result, = tick(step, ms=3000)["assistants"]
    else:
        result = step("assistant", id=rid, assistant={})
    check(result["id"] == rid and result["handle"] == handle and result["next"] == "completed"
          and result["steps"] == ["wait", "after"], result)
    step("advance", "flushed", seconds=3)
    out = step("dispatch-peek", "outbox")
    check(expected in "".join(out["parts"]) and "attachment" not in out, out)
    text_receipt(step, out, rid)
    return out


def claim_zip(step, offer, content=CONTENT):
    check(offer["downloaded"] and offer["file"]["status"] == "offered", offer)
    filename = offer["file"]["name"]
    cmd = "/取 " + filename
    refused = message(step, "wrong-group", GROUP, "reply", sender="张三", text="@助手 " + cmd)
    reply_notice(step, "项目组", refused["text"])
    check("attachment" not in refused and "receipt" not in refused, "群聊领到了私聊文件")
    claim = message(step, "claim", PEER, "reply", text=cmd)
    check(claim["to"] == PEER and claim["file"]["status"] == "queued"
          and claim["attachment"]["name"] == filename, claim.get("file"))
    raw = base64.b64decode(claim["attachment"]["data"], validate=True)
    with zipfile.ZipFile(io.BytesIO(raw)) as archive:
        check(archive.namelist() == [NAME] and archive.read(NAME) == content, "打包内容不符")
    receipt = claim["receipt"]
    wrong = delivery(step, receipt, GROUP, "unconfirmed")
    check(wrong["state"]["reason"] == "wrong-chat", wrong)
    check(delivery(step, receipt, PEER, "ack")["id"] == receipt, "领取回执不符")
    delivery(step, receipt, PEER, "error")
    again = message(step, "again", PEER, "reply", text=cmd)
    check("attachment" not in again, "重复领取了文件")
    reply_notice(step, PEER, again["text"])
    return len(raw)


def exercise(binary, root):
    check(sys.platform in ("win32", "linux"), "Orca 子进程示例仅支持 Windows 和 Linux")
    binary = Path(binary).resolve(strict=True)
    with tempfile.TemporaryDirectory(prefix="orca cli ", dir=root) as tmp:
        folder = Path(tmp).resolve()
        fixture = folder / ("orca.exe" if os.name == "nt" else "orca")
        state = folder / "orca-test-state"
        build_fixture(fixture)
        with session(binary, fixture, folder) as step:
            route = step("status")
            check(route["linked"] and route["files"] and route["mode"] == "auto" and not route["pending"], route)
            first = message(step, "intro", PEER, "forward", text="@codex " + INTRO)
            handle = submit(step, first, state, 1)
            take_reply(step, first["id"], handle, "离线助手已收到第 1 条消息。", automatic=False)
            check_calls(state, 1, handle, collected=True)
            print("1. 首轮建立终端，以空观察查询，核对试验程序返回的文字和私聊回执。")

            packet = dict(name=NAME, data=base64.b64encode(CONTENT).decode("ascii"))
            message(step, "upload", PEER, "buffer", attachment=packet)
            message(step, "caption", PEER, "buffer", text="@codex " + CAPTION)
            second, = step("advance", "flushed", seconds=4)["items"]
            rid = second["id"]
            check(first["id"] != rid and first["session"] == second["session"] and second["action"] == "forward"
                  and second["attachments"] == second["uploaded"] == 1
                  and second["body"] == BODY, second)
            check(submit(step, second, state, 2) == handle, "第二轮没有复用原终端")
            step("assistant", "error", id=first["id"], assistant={})
            step("compute", "error", id=first["id"], task="ZIP打包")
            job = step("compute", "completed", id=rid, task="ZIP打包")
            trace = job["requests"]
            check(job["id"] == rid and job["work"] == "ws01" and job["slot"] == 1
                  and job["job"] and job["result"] and trace[:2] == ["put", "run"]
                  and trace[-1] == "get" and all(op == "wait" for op in trace[2:-1]), job)
            step("compute", "error", id=rid, task="ZIP打包")
            pending, = step("assistant-status", mode="collect")["items"]
            check(pending["id"] == rid and pending["handle"] == handle and pending["next"] == "wait"
                  and pending["has_result"] and not pending["can_compute"], pending)
            check_calls(state, 2, handle, collected=False)
            # Feed only the fixture's next terminal screen. Station must read it through the CLI.
            result = state / f"result-{handle}.json"
            with result.open("x", encoding="utf-8") as f:
                json.dump(dict(count=2, text=job["result"]), f, ensure_ascii=False)
            offer = take_reply(step, rid, handle, job["result"], automatic=True)
            check(not result.exists(), "临时终端没有消费本轮的结果")
            print("2. 原终端收到第二个请求，算力站执行一次 ZIP 打包。主循环从子进程读回结果。")
            size = claim_zip(step, offer)
            step("assistant", "error", id=rid, assistant={})
            step("dispatch-peek", "error")
            check(not step("assistant-status")["items"], "还有助手回合未完成")
            final = step("status")
            check(not final["pending"] and not final["notices"], final)
            live = step("runtime-status")
            check(not live["files"]["results"] and live["stations"][0]["process"], live)
            calls = check_calls(state, 2, handle, collected=True)
            count = step.count
        check(set(folder.iterdir()) == {fixture, state}, "站端留下了临时文件")
        check({p.name for p in state.iterdir()} == {"state.json", "trace.jsonl"}, "测试程序留下了额外文件")
        print(f"3. {calls} 次独立 CLI 调用，原私聊领取 {size} 字节 ZIP，解包内容一致。拒绝旧请求和错误回执。")
    check(not folder.exists(), "临时程序目录未清理")
    return count, 1


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-orca-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        events, sessions = exercise(station, root)
    print(f"通过 {events} 次交互，启动 {sessions} 个站端会话，已清理临时目录。")
