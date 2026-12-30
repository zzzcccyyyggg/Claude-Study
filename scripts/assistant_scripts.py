"""Exercise the station's literal-output verifier with two synthetic private ZIPs."""

import io
import os
from pathlib import Path
import re
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND, deny, listing, usage
from assistant_pc import pc, submit_message, unpacked_path
from assistant_policy import compute
from assistant_put import put
from bootstrap import check
from chunks import PEER, station
from demo import build
from vm_files import vm_session


# Bytes are data for the existing single-string verifier, never interpreter input.
SINGLE = {"solo/one.py": ('print("单项核对完成")\n', "单项核对完成")}
BATCH = {
    "alpha/one.py": ('print("甲组已核对")\n', "甲组已核对"),
    "beta/two.js": ('console.log("乙组已核对");\n', "乙组已核对"),
    "gamma/note.py": ("仅供识别的普通文字。\n", None),
}
UNSUPPORTED = "离线样例仅支持输出单个字符串，未执行程序"
TASK = "受控程序"


def permissions(step, tiers):
    policy = compute(step, "set", tiers=tiers)
    check(policy["tiers"] == tiers and policy["server"] == ["task", "script", "native"], policy)


def unpack(step, agent, name, samples, question):
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w") as archive:
        for source, (literal, _) in samples.items():
            archive.writestr(zipfile.ZipInfo(source), literal.encode())
    data = buf.getvalue()
    key, inputs = submit_message(step, agent, {name: data}, question)
    src = "素材/示例/" + name
    put(step, key, inputs, "素材/示例/", [src], [len(data)])
    item = pc(step, key, [*SECOND, "run", "ZIP解包", src], "completed")
    trace = item["requests"]
    check(item["slot"] == 2 and item["task"] == "ZIP解包" and trace[0] == "run"
          and set(trace[1:]) <= {"wait"}, item)
    sizes = {path: len(text.encode()) for path, (text, _) in samples.items()}
    base = unpacked_path(item, len(sizes), sum(sizes.values()))
    usage(step, key, base, len(samples), len(samples), sum(sizes.values()))
    for path, size in sizes.items():
        folder, leaf = path.split("/")
        check(listing(step, key, base + folder) == {leaf: size}, "解包样本的名称或长度不符")
    return key, item["job"], [base + path for path in samples]


def history(step, key, archive, ids=(), *, finished=True):
    result = pc(step, key, [*SECOND, "jobs"], "jobs")
    rows = result["jobs"]
    expected = {archive: "ZIP解包", **{job: TASK for job in ids}}
    check(result["slot"] == 2 and len(rows) == len(expected)
          and {r["id"]: r["task"] for r in rows} == expected, result)
    for r in rows:
        if finished or r["id"] == archive:
            check(r["state"] == "done", r)


def summary(job, text, expected):
    # Processing time varies. Check the complete terminal lines, including
    # the distinction between a finished job and a non-zero verifier exit.
    header = f"{job}  {TASK}  已完成\n"
    detail = (f"—— 程序的标准输出 ——\n{expected}\n退出码 0" if expected is not None
              else f"退出码 1（{UNSUPPORTED}）")
    match = re.search(re.escape(header + detail) + r"，用时 [0-9]+\.[0-9] 秒\Z", text)
    check(match, text)
    return match.group()


def submit(step, key, argv, sources, background):
    row = pc(step, key, argv, "submitted" if background else "completed")
    jobs = row["jobs"]
    ids = [v["job"] for v in jobs]
    trace = row["requests"]
    check(row["fixture"] is True and row["slot"] == 2 and row["task"] == TASK and row["parallel"] == (2 if background else 1)
          and row["exit_code"] == 0 and row["remaining"] == (len(sources) if background else 0)
          and [v["source"] for v in jobs] == sources and all(ids) and len(set(ids)) == len(sources)
          and trace[0] == "script" and set(trace[1:]) <= {"wait"}, row)
    if background:
        check(trace == ["script"] and "result" not in row, row)
        for job, source in zip(ids, sources):
            check(f"「{source}」 → {job}  {TASK}" in row["stdout"], row)
    else:
        single, = jobs
        expected = SINGLE["solo/one.py"][1]
        check(single["state"] == "done" and single["exit_code"] == 0 and row["job"] == single["job"]
              and single["stdout"] == expected + "\n" and not single["truncated"]
              and row["result"] == summary(single["job"], row["stdout"], expected), row)
    return ids, row.get("result")


def deliver(step, key, expected):
    done = step("assistant", id=key["id"], assistant=dict(use_result=True))
    check(done["next"] == "completed" and done["steps"] == ["wait", "after"]
          and all(done[k] == v for k, v in key.items()), done)
    step("advance", "flushed", seconds=3)
    item = step("dispatch-peek", "outbox")
    agent = key["thread"].removeprefix("ext-")
    check(item["to"] == PEER and item["request"] == key["id"] and not item["truncated"]
          and item["parts"] == [f"[{agent}] {expected}"] and "file" not in item and "attachment" not in item, item)
    step("ack", id=item["id"])
    step("ack", "error", id=item["id"])
    step("dispatch-peek", "error")
    deny(step, key, ["jobs"])


def collect(step, key, other, sources, jobs):
    # Receive the unsupported case first. The two accepted samples must
    # remain collectible and the final answer must follow submission order.
    outputs = [text for _, text in BATCH.values()]
    parts = [""] * len(jobs)
    for index in reversed(range(len(jobs))):
        tasks = step("assistant-status")["items"]
        pending, = (item for item in tasks if item["id"] == key["id"])
        check(pending["next"] == "wait-station" and pending["task"] == TASK and not pending["has_result"]
              and pending["slot"] == 2 and pending["jobs"] == jobs[:index + 1], pending)
        job, expected = jobs[index], outputs[index]
        code = int(expected is None)
        argv = [*SECOND, "wait", job]
        deny(step, other, ["wait", job])
        row = pc(step, key, argv, "failed" if code else "completed")
        check(row["slot"] == 2 and row["job"] == job and row["source"] == sources[index] and row["fixture"] is True
              and row["remaining"] == index and row["exit_code"] == code and row["state"] == "done"
              and set(row["requests"]) == {"wait"} and ("result" in row) == (index == 0), row)
        parts[index] = f"「{sources[index]}」 → " + summary(job, row["stdout"], expected)
        pc(step, key, argv)
        if index:
            step("assistant", "error", id=key["id"], assistant=dict(use_result=True))
    check(row["result"] == "\n".join(parts), row)
    return row["result"]


def exercise_turns(step):
    check(step("station-mode", mode="multi")["slot"] == 1, "初始站点有误")
    check(step("bridge-tick", tick={})["state"] == "running", "微信通信区未就绪")
    permissions(step, ["task"])
    first, one, single = unpack(step, "codex", "单项.zip", SINGLE, "请核对单个字符串样本")
    batch, two, paths = unpack(step, "claude", "批次.zip", BATCH, "请分别核对三份样本并说明结果")
    check(one != two and all(first[k] != batch[k] for k in first), "两个回合没有分开")
    args = [*SECOND, "script", *single]
    a, b, c = paths
    group = [*SECOND, "script", "--并行", "2", "--bg", a, ":::", b, ":::", c]
    pc(step, first, args)
    pc(step, batch, group)
    permissions(step, ["task", "script"])
    pc(step, dict(first, handle=batch["handle"]), args)
    pc(step, first, ["pc", "script", *single])
    deny(step, batch, ["script", *single])
    deny(step, first, ["script", a])
    deny(step, batch, ["script", "--并行", "2", a, ":::", a])
    deny(step, batch, ["script", "--并行", "17", a, ":::", b])
    deny(step, batch, ["script", "--并行", "2", a, ":::"])
    step("file-unlink")
    pc(step, first, args)
    step("file-link")
    history(step, first, one)
    history(step, batch, two)
    print("1. 两个私聊回合分别上传 ZIP，二号站解包。缺少授权、终端不符和跨回合引用均被拒绝。")

    front, single_text = submit(step, first, args, single, False)
    history(step, first, one, front)
    pc(step, first, args)
    back, _ = submit(step, batch, group, paths, True)
    check(len(set([one, two, *front, *back])) == 6, "任务编号冲突")
    history(step, batch, two, back, finished=False)
    history(step, first, one, front)
    deny(step, batch, ["wait", front[0]])
    step("wait", "error", id=back[-1])
    step("file-unlink")
    deny(step, batch, ["wait", back[-1]])
    step("file-link")
    batch_text = collect(step, batch, first, paths, back)
    history(step, batch, two, back)
    pc(step, batch, group)
    print("2. 单项前台核对成功。后台批次逆序收取，一项普通文字不符合格式，另两项均匹配。")

    deliver(step, first, single_text)
    deliver(step, batch, batch_text)
    live, route = step("runtime-status"), step("status")
    worker, = live["stations"]
    check(worker["slot"] == 2 and worker["process"] and not worker["outstanding"]
          and not live["files"]["results"] and not route["pending"] and not route["notices"], (live, route))
    print("3. 原私聊按各自回合收到纯文本摘要。未产生附件，没有重复投递。")


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="assistant-scripts-", dir=root) as tmp:
        folder = Path(tmp)
        with station(binary, folder) as step:
            denied = step("admin", admin=dict(argv=["compute", "set", "ws01"], payload=dict(tiers=["task", "script"])))
            check(not denied["ok"] and denied["code"] == 3 and not step("runtime-status")["stations"], denied)
            count = step.count
        with vm_session(binary, folder) as step:
            exercise_turns(step)
            count += step.count
    return count, 2


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-scripts-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
