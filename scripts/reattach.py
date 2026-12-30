"""Resume one station job across workspace restarts, then replay the closed session."""

from contextlib import contextmanager
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading

sys.dont_write_bytecode = True
from bootstrap import check, reply_notice
from chunks import BLOCK, PEER, station
from demo import build
from host_files import message
from results import INLINE, sample
from upload_resume import handoff, receive


@contextmanager
def supervised(binary, root, store, *, table_tools=None):
    env = dict(os.environ, TEMP=str(root), TMP=str(root), TMPDIR=str(root))
    args = [binary, "-offline-zones-supervised", store]
    if table_tools is not None:
        args.extend(["-table-tools", table_tools])
    with subprocess.Popen(args, cwd=root, env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        timer = threading.Timer(120, proc.kill)
        timer.start()

        def step(op, action=None, **fields):
            step.count += 1
            line = json.dumps(dict(op=op, **fields), separators=(",", ":"))
            proc.stdin.write(line.encode("ascii") + b"\n")
            proc.stdin.flush()
            raw = proc.stdout.readline()
            check(raw, f"第 {step.count} 步没有收到 {op} 的回复")
            reply = json.loads(raw)
            check(reply.get("action") == (action or op),
                  (step.count, op, action or op, reply.get("action"), reply.get("error")))
            step.runs += reply.get("requests", []).count("run")
            return reply

        step.count = step.runs = 0
        try:
            yield step
        finally:
            try:
                proc.stdin.close()
                proc.wait()
            finally:
                timer.cancel()
        check(proc.returncode == 0, f"监督进程退出码 {proc.returncode}")


def pending(step, key, *, job=None, upload=None):
    item, = step("assistant-status", mode="collect")["items"]
    check(item["id"] == key["id"] and item["thread"] == key["thread"] and item["slot"] == 1
          and item["task"] == "ZIP打包" and not item["can_compute"] and not item["has_result"], item)
    if job:
        check(item["next"] == "wait-station" and item["job"] == job, item)
    else:
        check(item["next"] == "resume-upload" and item["station_retained"] and item["upload"] == upload, item)
    live = step("runtime-status")
    worker, = live["stations"]
    check(worker["slot"] == 1 and worker["process"] and worker["connected"]
          and worker["outstanding"] == bool(job) and live["files"]["in"] == 1
          and not live["files"]["results"], live)


def restart(step, key, *, job=None, upload=None):
    row = step("restart-workspace", "restarted")
    check(row["stations"] == 1 and row["jobs"] == int(bool(job))
          and row["uploads"] == int(upload is not None), row)
    check(step.runs == int(bool(job)), "请求轨迹中的任务提交次数不符")
    pending(step, key, job=job, upload=upload)


def interrupt(step, request, content):
    row = step("compute", "interrupted", mode="interrupt-upload", **request)
    saved = row["upload"]
    check(row["id"] == request["id"] and row["requests"] == ["put", "xfer.pc", "chunk"] and not row.get("job")
          and saved["saved_blocks"] == 1 and saved["saved_bytes"] == len(content)
          and saved["reused_blocks"] == 0 and not step("jobs")["jobs"], row)
    return saved


def submit(step, request):
    row = step("compute", "submitted", mode="background", **request)
    jid = row["job"]
    check(jid and jid != request["id"] and row["id"] == request["id"] and row["slot"] == 1
          and row["upload"]["reused_blocks"] == 1 and "result" not in row
          and row["requests"] == ["put", "xfer.pc", "commit", "run"], row)
    return jid


def interrupt_download(step, request, jid):
    step("compute", "error", mode="background", **request)
    step("wait", "error", id=request["id"])
    partial = step("wait", "interrupted", id=jid, mode="interrupt-download")
    trace = partial["requests"]
    check(partial["id"] == request["id"] and partial["job"] == jid and partial["receiver_process"]
          and partial["saved_blocks"] == 1 and INLINE < partial["saved_bytes"] <= BLOCK
          and trace[-3:] == ["get", "xfer.pc", "want"] and trace[:-3]
          and all(op == "wait" for op in trace[:-3]), partial)
    item, = step("jobs")["jobs"]
    check(item["id"] == jid and item["task"] == request["task"] and item["state"] == "done", item)
    return item, partial["saved_bytes"]


def collect(step, key, item, size, content):
    jid = item["id"]
    check(step("jobs")["jobs"] == [item], "重启改变了原任务")
    early = message(step, "early", PEER, "reply", text=f"/取 packed-{jid}.zip")
    reply_notice(step, PEER, early["text"])
    check("attachment" not in early and "receipt" not in early, "尚未校验的 ZIP 可以被领取")
    result = step("wait", "completed", id=jid)
    check(result["id"] == key["id"] and result["job"] == jid and result["slot"] == 1
          and result["state"] == "done" and result["receiver_process"] and result["resumed_blocks"] == 1
          and result["requests"] == ["wait", "get", "xfer.pc", "sum"], result)
    step("wait", "error", id=jid)
    done = step("assistant", id=key["id"], assistant=dict(use_result=True))
    check(all(done[k] == v for k, v in key.items()) and done["next"] == "completed"
          and done["steps"] == ["wait", "after"], done)
    step("advance", "flushed", seconds=3)
    package = receive(step, result, content)
    check(len(package) == size and step("jobs")["jobs"] == [item], "任务记录或成果长度发生变化")


def cold(step, request, jid):
    step("compute", "error", mode="background", **request)
    step("wait", "error", id=jid)
    step("dispatch-peek", "error")
    name = f"packed-{jid}.zip"
    duplicate = message(step, "after-restart", PEER, "reply", text="/取 " + name)
    reply_notice(step, PEER, duplicate["text"])
    check("attachment" not in duplicate and "receipt" not in duplicate, "冷启动后重复发出了 ZIP")
    log = message(step, "journal", PEER, "reply", text="/文件")["text"]
    reply_notice(step, PEER, log)
    check(name in log and "已发出" in log, log)
    live = step("runtime-status")
    status = step("status")
    check(not live["stations"] and "assistant" not in live and not live["files"]["results"]
          and not status["pending"] and not status["notices"], live)


def exercise(binary, root):
    # The persistent history fits one complete non-inline block each way.
    # The interrupted streams still owe a commit and a whole-file checksum.
    content = sample()
    store = root / "session"
    expected = set(root.iterdir()) | {store}
    with supervised(binary, root, store) as step:
        key = handoff(step, content)
        request = dict(id=key["id"], task="ZIP打包")
        saved = interrupt(step, request, content)
        restart(step, key, upload=saved)
        jid = submit(step, request)
        restart(step, key, job=jid)
        item, size = interrupt_download(step, request, jid)
        restart(step, key, job=jid)
        collect(step, key, item, size, content)
        stats = step("runtime-status")["assistant"]["stats"]
        check(stats["submissions"] == 0 and stats["recovered"] == 1 and step.runs == 1, (stats, step.runs))
        count = step.count
    check(set(root.iterdir()) == expected, "监督进程退出后仍有临时文件")
    print(f"工作区重启三次。复用 {len(content)} 字节上传块和 {size} 字节下载块，原任务只提交一次。")
    with station(binary, root, store) as step:
        cold(step, request, jid)
        count += step.count
    check(set(root.iterdir()) == expected, "冷启动验收结束后仍有临时文件")
    print("原私聊领取并确认 ZIP，冷启动后仍保留已发记录，未重新启动算力站或重复投递。")
    return count, 2


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-reattach-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
