"""Check fixed guest receipts on two assistant-owned, synthetic projects."""

import hashlib
import os
from pathlib import Path
import re
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND, deny
from assistant_pc import pc
from assistant_sync import DISTINCT, EDITED, FILES, ORIGINAL, OTHER, PROJECT, prepare, sync
from bootstrap import check
from chunks import PEER
from demo import build
from vm_files import policy, vm_session


TASK = "虚拟机命令"
DIRECTORY = ["exec", "--在", "in", "--", "pwd"]
DIGEST = ["exec", "--在", "in", "--", "sha256sum", "b.txt"]
COUNT = ["exec", "--在", "in", "--bg", "--", "wc", "-c", "c.txt"]
TIMER = ["exec", "--bg", "--", "sleep", "30"]


def projects(step):
    first, _, other, _ = prepare(step)
    deny(step, first, DIGEST)
    sync(step, first, FILES, [ORIGINAL, EDITED], cold=True, dry=True)
    deny(step, first, DIGEST)
    deny(step, first, DIRECTORY)
    sync(step, first, FILES, [ORIGINAL, EDITED])
    deny(step, other, DIGEST)
    sync(step, other, OTHER, [DISTINCT, ORIGINAL])
    # Both logical project names are "in", but their file sets differ.
    deny(step, other, DIGEST)
    deny(step, first, COUNT)
    deny(step, dict(first, handle=other["handle"]), DIGEST)
    deny(step, dict(other, thread=first["thread"]), COUNT)
    pc(step, first, ["pc", *DIGEST])
    pc(step, first, ["pc", "--站", "3", *DIGEST])
    deny(step, first, ["exec", "--在", "other", "--", "sha256sum", "b.txt"])
    deny(step, first, ["exec", "--在", "in", "--", "sha256sum", "../b.txt"])
    deny(step, first, ["exec", "--在", "in", "--", "wc", "-c", "b.txt", "copy.txt"])
    step("file-unlink")
    deny(step, first, DIGEST)
    step("file-link")
    policy(step, ["task"])
    deny(step, other, COUNT)
    policy(step, ["task", "native"])
    for key in first, other:
        history(step, key, [])
    check([s["slot"] for s in step("runtime-status")["stations"]] == [2], "拒绝操作启动了另一站")
    return first, other


def history(step, key, jobs):
    mine = pc(step, key, [*SECOND, "jobs"], "jobs")
    expected = [dict(id=r["job"], task=TASK, state=r["state"]) for r in jobs]
    lines = []
    for r in jobs:
        # A cancelled worker's exit may differ from the PC client's code 1.
        match = re.search(r" 退出码 (-?\d+)", r["stderr"].splitlines()[-1])
        check(match is not None and type(r["duration_ms"]) is int and r["duration_ms"] >= 0, r)
        state = "已取消  已取消，" if r["state"] == "cancelled" else "已完成  "
        lines.append(f"{r['job']}  {TASK}  {state}退出码 {match[1]}，用时 {r['duration_ms']} 毫秒")
    check(mine["slot"] == 2 and mine["jobs"] == expected and mine["exit_code"] == 0
          and mine["stdout"] == ("\n".join(lines) if lines else "还没有任务"), mine)
    default = pc(step, key, ["pc", "jobs"], "jobs")
    check(default["slot"] == 1 and not default["jobs"], default)


def submitted(step, key, args, *, cold=False):
    row = pc(step, key, [*SECOND, *args], "submitted")
    job = row["job"]
    expected = (["status", "vm.ensure"] if cold else []) + ["status", "exec"]
    check(re.fullmatch(r"vm-[A-Za-z0-9_-]{1,61}", job) and row["slot"] == 2 and row["exit_code"] == 0
          and row["fixture"] is True and row["task"] == TASK and row["state"] == "running"
          and row["stdout"] == f"{job}  {TASK}  运行中" and row["requests"] == expected
          and "result" not in row, row)
    return job


def completed(step, key, expected, *, args=None, job=None, cancelled=False, cold=False):
    # Leave out the station on wait. Only this turn's receipt may be found.
    argv = ["pc", "wait", job] if job else [*SECOND, *args]
    row = pc(step, key, argv, "completed")
    # The output and its final exit status can arrive in separate reads.
    prefix = [] if job else (["status", "vm.ensure"] if cold else []) + ["status", "exec"]
    trace = row["requests"]
    check(row["slot"] == 2 and row["fixture"] is True and row["task"] == TASK
          and re.fullmatch(r"vm-[A-Za-z0-9_-]{1,61}", row["job"]) and (not job or job == row["job"])
          and row["state"] == ("cancelled" if cancelled else "done")
          and row["exit_code"] == int(cancelled) and row["stdout"] == expected
          and trace[:len(prefix)] == prefix and set(trace[len(prefix):]) == {"exec.read"}
          and "attachment" not in row, row)
    reason = r"-?\d+（已取消）" if cancelled else "0"
    footer = re.escape("任务 " + row["job"]) + rf" 退出码 {reason}，用时 \d+\.\d{{2}} 秒"
    check(re.fullmatch(footer, row["stderr"].splitlines()[-1]), row)
    return row


def cancel_timer(step, first, other):
    timer = submitted(step, first, TIMER, cold=True)
    deny(step, other, ["cancel", timer])
    deny(step, other, ["wait", timer])
    stopped = pc(step, first, ["pc", "cancel", timer], "pc-exec-cancel")
    check(stopped["slot"] == 2 and stopped["job"] == timer and stopped["state"] in ("cancelling", "cancelled")
          and stopped["requests"] == ["cancel"], stopped)
    return completed(step, first, "", job=timer, cancelled=True)


def deliver(step, key, text):
    done = step("assistant", id=key["id"], assistant=dict(answer=text))
    check(done["next"] == "completed" and done["steps"] == ["wait", "after"]
          and all(done[k] == v for k, v in key.items()), done)
    step("advance", "flushed", seconds=3)
    item = step("dispatch-peek", "outbox")
    agent = key["thread"].removeprefix("ext-")
    check(item["to"] == PEER and item["request"] == key["id"] and not item["truncated"]
          and item["parts"] == [f"[{agent}] {text}"] and "file" not in item and "attachment" not in item, item)
    step("ack", id=item["id"])
    step("ack", "error", id=item["id"])
    step("dispatch-peek", "error")
    deny(step, key, ["jobs"])


def turns(step):
    first, other = projects(step)
    print("1. 两个回合同步到二号站各自的项目。试运行、错站、串用文件和授权不足均不能提交核验。")
    one = completed(step, first, PROJECT, args=DIRECTORY, cold=True)
    two = completed(step, other, PROJECT, args=DIRECTORY)
    digest = completed(step, first, hashlib.sha256(FILES["b.txt"]).hexdigest() + "  b.txt", args=DIGEST)
    history(step, first, [digest, one])
    history(step, other, [two])
    job = submitted(step, other, COUNT)
    deny(step, first, ["wait", job])
    deny(step, first, ["cancel", job])
    deny(step, other, ["wait", digest["job"]])
    deny(step, dict(other, handle=first["handle"]), ["wait", job])
    check(not step("jobs", slot=2)["jobs"], "助手的客机回执出现在普通任务清单")
    step("wait", "error", id=job)
    size = f"{len(OTHER['c.txt'])} c.txt"
    counted = completed(step, other, size, job=job)
    # Revoking permissions can stop a live task. Use its finalized receipt
    # to exercise read authorization without depending on process timing.
    step("file-unlink")
    deny(step, other, ["wait", job])
    step("file-link")
    policy(step, ["task"])
    deny(step, other, ["wait", job])
    policy(step, ["task", "native"])
    # The grant alone cannot start a stopped guest. The next explicit check
    # boots the same private disk and leaves the previous receipt intact.
    deny(step, other, ["wait", job])
    timer = cancel_timer(step, first, other)
    check(completed(step, other, size, job=job)["stderr"] == counted["stderr"], counted)
    history(step, other, [counted, two])
    print("2. 校验摘要和字节数。撤权关机，重新授权并显式开机后，原回合取回同一份计数回执。")
    check(len({timer["job"], job, digest["job"], one["job"], two["job"]}) == 5, "任务编号冲突")
    history(step, first, [timer, digest, one])
    history(step, other, [counted, two])
    deliver(step, first, digest["stdout"])
    deny(step, first, ["wait", digest["job"]])
    deliver(step, other, counted["stdout"])
    live, route = step("runtime-status"), step("status")
    worker, = live["stations"]
    check(worker["slot"] == 2 and not worker["outstanding"] and not live["files"]["results"]
          and not route["pending"] and not route["notices"], (live, route))
    print("3. 本轮计时任务已取消。原私聊分别收到两条核验结果，没有重复投递或额外附件。")


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="assistant-exec-", dir=root) as tmp:
        with vm_session(binary, Path(tmp)) as step:
            turns(step)
            count = step.count
    return count, 1


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-exec-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
