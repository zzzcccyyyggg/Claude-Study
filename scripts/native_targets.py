"""Resume two sent requests with per-assistant directories after native exports."""

import base64
import hashlib
import io
import json
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_pc import submit_message
from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, Lab, NORMAL, message
from orca_targets import GROUP, target
from results import delivery
from turns import transfer


CONFIG = dict(worktree="name:公共资料", quote="inline", outAuto=False, targets={
    "claude": dict(environment="ws01", mode="own", worktree="branch:核对"),
    "codex": dict(environment="ws01", mode="own", agent="codex", worktree="name:打包"),
})
CONTENT = b"One separate request.\n"
DIGEST = hashlib.sha256(CONTENT).hexdigest()
FILES = {"摘要.txt": "仅供离线核对。\n".encode(), "明细.csv": b"name,count\nitem,42\n"}


def directories(step):
    for agent, spec in CONFIG["targets"].items():
        target(step, "ext-" + agent, spec["worktree"], "target")
    target(step, GROUP, CONFIG["worktree"], "worktree")


def prepare(step):
    connection = dict(environments=["ws01"], config=CONFIG)
    ready = step("bridge-tick", tick=dict(connection=connection))
    check(ready["state"] == "running" and not ready["why"], ready)
    directories(step)
    verify, inputs = submit_message(step, "claude", {"核对.txt": CONTENT}, "请核对附件")
    pack, paths = submit_message(step, "codex", FILES, "请打包附件")
    check(verify["handle"] != pack["handle"], (verify, pack))
    return ({"claude": verify, "codex": pack},
            {"claude": ["pc", "run", "文件校验", *inputs, DIGEST], "codex": ["pc", "run", "ZIP打包", *paths]})


def inspect(files, mode, sent):
    base = ("home/ws02/" if mode == "host" else "") + ".wxbridge/"
    check(HISTORY not in files, "导出意外携带会话历史")
    config = json.loads(files[base + "config.json"])
    check(config == dict(CONFIG, contact=PEER), config)
    for agent, key in sent.items():
        entry, = json.loads(files[base + f"queue/{agent}.json"])
        check(entry["state"] == "sent" and entry["id"] == key["id"] and entry["acked"]
              and entry["before"]["handle"] == key["handle"] and entry["before"]["text"] == entry["text"]
              and entry["sentAt"] and "origin" not in entry, entry)


def pending(step, sent, computed=False):
    directories(step)
    items = step("assistant-status", mode="collect")["items"]
    check(len(items) == len(sent) and {item["agent"] for item in items} == set(sent), items)
    origins = {}
    for item in items:
        agent = item["agent"]
        check(all(item[k] == v for k, v in sent[agent].items()) and item["next"] == "wait"
              and item["position"] == 1 and item["has_result"] is computed
              and item["can_compute"] is not computed and item["origin"], item)
        origins[agent] = item["origin"]
    check(len(set(origins.values())) == len(sent), origins)
    return origins


def compute(step, sent, commands, old, current):
    for agent, key in sent.items():
        request = dict(handle=key["handle"], thread=key["thread"], argv=commands[agent])
        for stale in (request, dict(request, origin=old[agent])):
            denied = step("assistant-pc", "error", id=key["id"], pc=stale)
            check("job" not in denied and "result" not in denied, denied)
    check(not step("runtime-status")["stations"], "旧凭据触发了计算")
    jobs = {}
    for agent, key in sent.items():
        argv = commands[agent]
        request = dict(handle=key["handle"], thread=key["thread"], argv=argv, origin=current[agent])
        job = step("assistant-pc", "completed", id=key["id"], pc=request)
        trace = job["requests"]
        uploads = 1 if agent == "claude" else len(FILES)
        check(job["work"] == "ws01" and job["id"] == key["id"] and job["task"] == argv[2]
              and job["slot"] == 1 and trace[:uploads + 1] == ["put"] * uploads + ["run"], job)
        check(DIGEST in job["result"] if agent == "claude" else trace[-1] == "get", job)
        jobs[agent] = job
    records = step("jobs", slot=1)["jobs"]
    check(len(records) == 2 and {r["id"] for r in records} == {j["job"] for j in jobs.values()}, records)
    return jobs


def collect(step, key, job, old, current):
    def tick(origin):
        observation = dict(key, use_result=True, origin=origin)
        return step("bridge-tick", tick=dict(dispatch=True, collect=[observation]))["assistants"]

    check(not tick(old), "旧目录的观察结果被收取")
    answer, = tick(current)
    check(answer["steps"] == ["wait", "after"] and answer["next"] == "completed"
          and all(answer[k] == v for k, v in key.items()), answer)
    step("advance", "flushed", seconds=3)
    item = step("dispatch-peek", "outbox")
    check(item["request"] == key["id"] and item["to"] == PEER
          and job["result"] in "".join(item["parts"]) and "attachment" not in item, item)
    step("ack", id=item["id"])
    return item


def claim_zip(step, offer, job):
    name = f"packed-{job['job']}.zip"
    check(offer["file"]["name"] == name and offer["file"]["status"] == "offered", offer)
    claim = message(step, "claim", PEER, "reply", text="/取 " + name)
    check(claim["to"] == PEER and claim["attachment"]["name"] == name, "领取对象或文件名不符")
    data = base64.b64decode(claim["attachment"]["data"], validate=True)
    with zipfile.ZipFile(io.BytesIO(data)) as package:
        check(sorted(package.namelist()) == sorted(FILES) and all(package.read(k) == v for k, v in FILES.items()),
              "压缩包内容与迁移前不符")
    delivery(step, claim["receipt"], PEER, "ack")


def resume(lab, state, sent, commands, old):
    with lab.session(NORMAL, state) as step:
        current = pending(step, sent)
        check(set(current.values()).isdisjoint(old.values()), "两个目录复用了 origin")
        jobs = compute(step, sent, commands, old, current)
    with lab.session(NORMAL, state) as step:
        check(pending(step, sent, computed=True) == current, "重启改变了 origin")
        for agent, key in sent.items():
            item = collect(step, key, jobs[agent], old[agent], current[agent])
            if agent == "codex":
                claim_zip(step, item, jobs[agent])
            else:
                check("file" not in item, item)
        live = step("runtime-status")
        stats = live["assistant"]["stats"]
        check(stats["submissions"] == 0 and stats["recovered"] == 2 and not live["stations"], live)
    with lab.session(NORMAL, state) as step:
        directories(step)
        check(not step("assistant-status", mode="collect")["items"], "收取后仍有待处理的请求")
        step("dispatch-peek", "error")
        live, status = step("runtime-status"), step("status")
        check(not live["stations"] and "assistant" not in live and not status["pending"]
              and not status["notices"], (live, status))


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="targets-", dir=root) as tmp:
        folder = Path(tmp)
        lab = Lab(binary, folder)
        with tempfile.TemporaryDirectory(dir=folder) as src:
            source = Path(src) / "state"
            with lab.session(NORMAL, source) as step:
                sent, commands = prepare(step)
            for mode in ("bridge", "host"):
                export = folder / mode
                count = transfer(lab, mode + "-export", source, export)
                files = tree(export)
                check(len(files) == count, (len(files), count))
                inspect(files, mode, sent)
        print("1. 两个助手各发送一次，桥目录和无历史主机目录均保留目标配置及已发送队列。")
        # A second cold import has identical IDs and handles but must reject these observations.
        with tempfile.TemporaryDirectory(dir=folder) as previous:
            first = Path(previous) / "state"
            transfer(lab, "bridge-import", folder / "bridge", first)
            with lab.session(NORMAL, first) as step:
                old = pending(step, sent)
        for index, mode in enumerate(("bridge", "host"), 2):
            state = folder / (mode + "-state")
            transfer(lab, mode + "-import", folder / mode, state)
            resume(lab, state, sent, commands, old)
            print(f"{index}. {mode} 导入后拒绝旧 origin，重启后原私聊收到校验值和 ZIP，未重复提交。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-native-targets-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
