"""Wait for a station path, fetch the ZIP explicitly, then migrate the private turn."""

import hashlib
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND
from assistant_handoff import OUT, finish, inspect, pending, prepare
from assistant_multi_get import OTHER, denied, idle
from assistant_pc import pc, submit_message
from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL
from native_targets import FILES
from results import delivery
from turns import transfer


def wait_for_path(step):
    step("roster", roster=dict(contacts=[dict(name=PEER, agent="codex"), dict(name=OTHER, agent="claude")]))
    check(step("bridge-tick", tick={})["state"] == "running", "微信桥未就绪")
    check(step("station-mode", mode="multi")["slot"] == 1, "默认站点错误")
    key, paths = submit_message(step, "codex", FILES, "请在二号站打包，核对成果路径后再取回")
    argv = [*SECOND, "run", "ZIP打包", *paths, "--bg"]
    start = pc(step, key, argv, "submitted")
    check(start["slot"] == 2 and start["requests"] == ["put", "put", "run"], start)
    job = start["job"]
    name = f"packed-{job}.zip"
    pc(step, key, [*SECOND, "get", "成果/" + name, OUT])
    call = dict(handle=key["handle"], thread=key["thread"], argv=["pc", "wait", job], defer_get=True)
    done = step("assistant-pc", "completed", id=key["id"], pc=call)
    check(done["id"] == key["id"] and done["job"] == job and done["work"] == "ws01"
          and done["slot"] == 2 and done["state"] == "done" and done["task"] == "ZIP打包"
          and done["result"] == done["path"] == "成果/" + name
          and set(done["requests"]) == {"wait"} and "attachment" not in done, done)
    item, = step("assistant-status", mode="collect")["items"]
    check(all(item[k] == v for k, v in key.items()) and item["next"] == "wait"
          and not item["has_result"] and not item["can_compute"] and item["pending_get"] == done["path"]
          and item["slot"] == 2 and item["task"] == "ZIP打包", item)
    step("assistant", "error", id=key["id"], assistant=dict(use_result=True))
    live = step("runtime-status")
    worker, = live["stations"]
    check(worker["slot"] == 2 and worker["connected"] and worker["process"]
          and not live["files"]["results"] and not live["files"]["workspace"], live)
    step("dispatch-peek", "error")
    return key, argv, done, name


def reject_early_export(lab, store):
    # Copy a settled synthetic checkpoint so the original station remains
    # available for get. Requiring the migration diagnostic rules out a lock error.
    with tempfile.TemporaryDirectory(prefix="before-get-", dir=lab.cwd) as tmp:
        source, target = Path(tmp) / "copy", Path(tmp) / "export"
        shutil.copytree(store, source)
        before = tree(source)
        lab.count += 1
        reply = subprocess.run([lab.binary, "-offline-host-export", source, target],
                               cwd=lab.cwd, env=lab.env, stdin=subprocess.DEVNULL,
                               capture_output=True, timeout=45)
        check(reply.returncode == 1 and not reply.stdout and b"-offline-host-backup" in reply.stderr,
              "尚未取件时未按预期拒绝普通迁移")
        check(not target.exists() and tree(source) == before == tree(store), "拒绝导出改变了会话或留下残件")


def fetch(step, key, done, name, checkpoint):
    path = done["path"]
    argv = [*SECOND, "get", path, OUT]
    before = checkpoint.read_bytes()
    for rejected in (["pc", "get", path, OUT], [*SECOND, "get"], [*SECOND, "get", path],
                     [*SECOND, "get", path, "data/transfer/in/"], [*SECOND, "get", "成果/其他.zip", OUT]):
        pc(step, key, rejected)
    check(checkpoint.read_bytes() == before, "错误站点或路径改写了回合")
    step("file-unlink")
    pc(step, key, argv)
    check(not step("assistant-status", mode="collect")["items"], "撤权后仍能查看待取件路径")
    step("file-link")
    got = pc(step, key, argv, "pc-get")
    check(got["job"] == done["job"] and got["task"] == done["task"] and got["slot"] == 2 and got["path"] == path
          and got["name"] == name and got["size"] > 0 and got["requests"] == ["get"]
          and got["exit_code"] == 0 and OUT + name in got["stdout"]
          and got["result"] == f"ZIP打包已完成，生成 {got['size']} 字节的文件。", got)
    pc(step, key, argv)
    check(not pending(step, key), "原会话不应带有导入标记")
    live = step("runtime-status")
    check(live["files"]["results"] == 1 and not live["files"]["workspace"]
          and live["assistant"]["stats"]["submissions"] == 1, live)
    return got


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="deferred-", dir=work) as tmp:
        root = Path(tmp)
        lab, final = Lab(binary, root), root / "final"
        with lab.session(NORMAL, root / "automatic") as step:
            prepare(step)
        print("1. 对照会话省略 defer_get，仍在等待结束后自动取回 ZIP。")

        with tempfile.TemporaryDirectory(prefix="explicit-", dir=root) as source:
            store, folder = Path(source) / "state", Path(source) / "host"
            with lab.session(NORMAL, store) as step:
                key, argv, done, name = wait_for_path(step)
                reject_early_export(lab, store)
                got = fetch(step, key, done, name, store / "session.json")
            print("2. 指定分步取件后只收到二号站路径。取件前拒绝普通导出，原回合显式取件一次。")
            before = tree(store)
            count = transfer(lab, "host-export", store, folder)
            files = tree(folder)
            check(count == len(files) and tree(store) == before, "导出修改了原会话或遗漏文件")
            job = dict(done, result=got["result"])
            data = inspect(files, key, job, name)
            check(len(data) == got["size"] and hashlib.sha256(data).hexdigest() == got["sha256"],
                  "交接文件与取件回执不符")
            check(transfer(lab, "host-import", folder, final) == count and tree(folder) == files,
                  "导入修改了普通目录")
        check(not Path(source).exists(), "原会话或中转目录仍存在")
        with lab.session(NORMAL, final) as step:
            rid = finish(step, key, argv, job, name, data, "")
        with lab.session(NORMAL, final) as step:
            idle(step)
            delivery(step, rid, PEER, "error")
            denied(step, "repeat", PEER, name)
        print("3. 普通目录迁移后由原私聊领取同一份 ZIP。逐项核对附件，冷启动拒绝再次确认和领取。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-deferred-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
