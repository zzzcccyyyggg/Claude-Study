"""Carry a collected ZIP to a new manager before the assistant answers."""

import base64
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_components import unavailable
from assistant_folder import SECOND
from assistant_multi_get import OTHER, denied, idle
from assistant_pc import pc, submit_message
from bootstrap import check, reply_notice
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, INDEX, Lab, NORMAL, message
from native_targets import FILES, collect
from results import delivery
from turns import transfer


BRIDGE = "home/ws02/.wxbridge/"
OUT = "data/transfer/out/"
HOME = "home/ws01/"


def pending(step, key):
    item, = step("assistant-status", mode="collect")["items"]
    check(all(item[k] == v for k, v in key.items()) and item["agent"] == "codex"
          and item["next"] == "wait" and item["position"] == 1 and item["has_result"]
          and not item["can_compute"], item)
    return item.get("origin")


def prepare(step):
    step("roster", roster=dict(contacts=[dict(name=PEER, agent="codex"), dict(name=OTHER, agent="claude")]))
    check(step("bridge-tick", tick={})["state"] == "running", "微信桥未就绪")
    check(step("station-mode", mode="multi")["slot"] == 1, "默认站点错误")
    key, paths = submit_message(step, "codex", FILES, "请由二号站打包两份附件")
    argv = [*SECOND, "run", "ZIP打包", *paths, "--bg"]
    start = pc(step, key, argv, "submitted")
    check(start["slot"] == 2 and start["requests"] == ["put", "put", "run"], start)
    job = pc(step, key, ["pc", "wait", start["job"]], "completed")
    check(job["job"] == start["job"] and job["slot"] == 2 and job["task"] == "ZIP打包"
          and job["state"] == "done" and job["requests"][-1] == "get"
          and set(job["requests"][:-1]) == {"wait"}, job)
    check(not pending(step, key), "源会话意外带有导入标记")
    live = step("runtime-status")
    worker, = live["stations"]
    check(worker["slot"] == 2 and worker["connected"] and worker["process"] and not worker["outstanding"]
          and live["assistant"]["stats"]["submissions"] == 1 and live["files"]["results"] == 1, live)
    step("dispatch-peek", "error")
    return key, argv, job


def inspect(files, key, job, name):
    index = json.loads(files[INDEX])
    check(HISTORY not in files and not index.get("with_history") and not index.get("replay_only"),
          "普通目录依赖完整历史")
    sent, = json.loads(files[BRIDGE + "queue/codex.json"])
    check(sent["id"] == key["id"] and sent["state"] == "sent" and sent["acked"]
          and sent["before"]["handle"] == key["handle"] and sent["before"]["text"] == sent["text"],
          "原队列、请求或终端句柄不符")
    meta = json.loads(files["study/bridges/ws02.json"])
    check(not any(meta.get(k) for k in ("outputs", "stages", "claims"))
          and not json.loads(files[BRIDGE + "sendq.json"])
          and name.encode() not in files.get(BRIDGE + "sent.json", b""),
          "待答复的成果被提前登记为出件")
    task = meta["tasks"][key["id"]]
    result = task["result"]
    check(task["thread"] == key["thread"] and task["slot"] == "1" and not task.get("can_compute")
          and result["answer"] == job["result"] and result["task"] == job["task"]
          and result["slot"] == job["slot"] and result["binding"], "任务结果或受理站不符")
    record, = result["files"]
    path = OUT + name
    check([k for k in files if k.startswith(HOME + OUT)] == [HOME + path], "成果路径不唯一")
    data = files[HOME + path]
    digest = hashlib.sha256(data).hexdigest()
    check(record["name"] == name and record["size"] == len(data) and str(len(data)) in job["result"]
          and type(record["mtime_ns"]) is int and record["mtime_ns"] > 0
          and digest == record["sha256"] == meta["sha256"][path] == index["sha256"][HOME + path],
          "主机、通信区或任务的 ZIP 摘要不符")
    with zipfile.ZipFile(io.BytesIO(data)) as archive:
        check(sorted(archive.namelist()) == sorted(FILES) and all(archive.read(k) == v for k, v in FILES.items()),
              "二号站归档内容不符")
    return data


def check_access(step, key, name):
    origin = pending(step, key)
    check(origin, "新管理进程缺少导入标记")
    step("unlink", "unlinked")
    step("assistant-status", "error", mode="collect")
    step("assistant", "error", id=key["id"], assistant=dict(use_result=True))
    unavailable(step, "unpaired", name)
    step("link", "linked")
    step("file-unlink")
    check(not step("assistant-status", mode="collect")["items"], "文件通道撤权后仍能收取")
    step("assistant", "error", id=key["id"], assistant=dict(use_result=True))
    denied_file = message(step, "no-files", PEER, "reply", text="/取 " + name)
    expected = "没法取文件：文件通道没打开（管理页面里这个通讯区的「文件通道」开关）"
    check(denied_file["reason"] == "not-configured" and denied_file["text"] == expected
          and denied_file["to"] == PEER and "attachment" not in denied_file and "receipt" not in denied_file
          and name not in json.dumps(denied_file, ensure_ascii=False), "文件通道未授权时暴露文件信息")
    reply_notice(step, PEER, expected, wrong=OTHER)
    step("dispatch-peek", "error")
    step("file-link")
    check(pending(step, key) == origin, "恢复授权改变了待答复回合")
    return origin


def restore(lab, root, final):
    folder = root / "host"
    with tempfile.TemporaryDirectory(prefix="source-", dir=root) as source:
        store = Path(source) / "state"
        with lab.session(NORMAL, store) as step:
            key, argv, job = prepare(step)
        name = f"packed-{job['job']}.zip"
        before = tree(store)
        count = transfer(lab, "host-export", store, folder)
        files = tree(folder)
        check(tree(store) == before and len(files) == count, "导出修改原会话或遗漏文件")
        data = inspect(files, key, job, name)
    check(not Path(source).exists(), "源会话未清理")
    print("1. 二号站已交回 ZIP，助手仍等待答复。核对普通主机目录中的任务、队列和 ZIP，清理源会话。")

    damaged = root / "damaged"
    shutil.copytree(folder, damaged)
    (damaged / HOME / OUT / name).write_bytes(data[:-1])
    lab.transfer("host-import", damaged, root / "rejected", False, reject=True)
    check(not (root / "rejected").exists(), "损坏的 ZIP 创建了目标仓")
    # The first import only observes the waiting request. Reusing its
    # observation in another import must fail even with the same ID and handle.
    with tempfile.TemporaryDirectory(prefix="probe-", dir=root) as probe:
        observed = Path(probe) / "state"
        check(transfer(lab, "host-import", folder, observed) == count, "首次导入文件数不符")
        with lab.session(NORMAL, observed) as step:
            old = check_access(step, key, name)
    check(transfer(lab, "host-import", folder, final) == count and tree(folder) == files, "导入修改了中转目录")
    return key, argv, job, name, data, old


def finish(step, key, argv, job, name, data, old):
    current = pending(step, key)
    check(current and current != old, "独立导入复用了旧的收取标记")
    live = step("runtime-status")
    check(not live["stations"] and live["files"]["results"] == 1 and not live["files"]["workspace"], live)
    check(not step("workspace-output", output=dict(action="list"))["items"], "私人结果进入公共出件列表")
    denied(step, "early", PEER, name)
    call = dict(handle=key["handle"], thread=key["thread"], argv=argv, origin=current)
    step("assistant-pc", "error", id=key["id"], pc=call)
    check(not step("jobs", slot=2)["jobs"], "导入后重新创建了站端任务")
    offer = collect(step, key, job, old, current)
    check(offer["downloaded"] and offer["file"]["status"] == "offered" and offer["file"]["name"] == name
          and offer["file"]["size"] == len(data) and offer["parts"][-1].endswith("/取 " + name), offer)
    live = step("runtime-status")
    stats = live["assistant"]["stats"]
    check(not live["stations"] and stats["submissions"] == 0 and stats["recovered"] == 1, live)
    denied(step, "other", OTHER, name)
    got = message(step, "take", PEER, "reply", text="/取 " + name)
    check(got["to"] == PEER and got["file"]["status"] == "queued" and got["attachment"]["name"] == name
          and base64.b64decode(got["attachment"]["data"], validate=True) == data,
          "私聊领取的 ZIP 与交接文件不一致")
    rid = got["receipt"]
    check(delivery(step, rid, OTHER, "unconfirmed")["state"]["reason"] == "wrong-chat", "其他联系人确认了交付")
    check(delivery(step, rid, PEER, "ack")["id"] == rid, "原私聊文件确认失败")
    return rid


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="handoff-", dir=work) as tmp:
        root = Path(tmp)
        lab, final = Lab(binary, root), root / "final"
        with tempfile.TemporaryDirectory(prefix="transfer-", dir=root) as transfer_dir:
            key, argv, job, name, data, old = restore(lab, Path(transfer_dir), final)
        check(not Path(transfer_dir).exists(), "普通主机目录未清理")
        print("2. 损坏的 ZIP 被拒绝。独立导入核验配对与文件授权，随后清理全部中转目录。")
        with lab.session(NORMAL, final) as step:
            rid = finish(step, key, argv, job, name, data, old)
        with lab.session(NORMAL, final) as step:
            idle(step)
            delivery(step, rid, PEER, "error")
            denied(step, "repeat", PEER, name)
        print("3. 新管理进程恢复原请求和句柄，没有重新打包。原联系人领取并确认一次，冷启动未重复交付。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-handoff-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
