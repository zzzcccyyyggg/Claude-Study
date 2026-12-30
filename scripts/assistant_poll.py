"""Track one synthetic private ZIP through station polling and a host migration."""

from datetime import datetime
import hashlib
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_components import admin
from assistant_folder import SECOND
from assistant_handoff import OUT, finish, inspect
from assistant_multi_get import OTHER, denied, idle
from assistant_pc import pc, submit_message
from assistant_put import DEST, put
from assistant_stations import history, output
from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import Lab, NORMAL, panel
from native_targets import FILES
from results import delivery
from turns import transfer


SEEN = "var/lib/workspace-compute/ws01/seen-2.json"


def reading(step):
    report = admin(step, "compute", "status", "ws01")
    first, second, third = report["stations"]
    check([r["slot"] for r in report["stations"]] == [1, 2, 3] and second["paired"]
          and not any(r.get("last_xfer") for r in (report, first, third)), report)
    # The legacy panel's top-level transfer field belongs to station 1.
    check(panel(step, "/ws01/compute")["lastXfer"] is None, "二号站的传输出现在一号站")
    return second


def measure(step, key, kind, size):
    row = reading(step)
    x = row["last_xfer"]
    check(row["online"] and set(x) == {"kind", "bytes", "ms", "at"}
          and x["kind"] == kind and x["bytes"] == size and type(x["ms"]) is int and x["ms"] > 0, row)
    datetime.strptime(x["at"], "%Y-%m-%dT%H:%M:%SZ")
    live = output(step, key, "pc-status", 2, "--站", "2", "status", "--json")
    check(live["online"] and live["slot"] == 2 and live["last_xfer"] == x, "二号站与管理端读数不一致")
    return x


def poll(step, checkpoint, previous, upload):
    report = admin(step, "fw-compat")
    current = history(checkpoint)
    check(current[:-1] == previous and current[-1]["admin"]["argv"] == ["fw-compat"]
          and current[-1]["admin"]["payload"]["computeSeen"] == [
              dict(id="ws01", slot=2, body=dict(online=True, last_xfer=upload))],
          "巡检未单独记录二号站的实际上传")
    return report


def prepare(step, checkpoint):
    step("roster", roster=dict(contacts=[dict(name=PEER, agent="codex"), dict(name=OTHER, agent="claude")]))
    check(step("bridge-tick", tick={})["state"] == "running", "微信桥未就绪")
    check(step("station-mode", mode="multi")["slot"] == 1, "默认站点错误")
    key, sources = submit_message(step, "codex", FILES, "用二号站打包这两份资料")
    staged = [DEST + name for name in FILES]
    sizes = list(map(len, FILES.values()))
    before = checkpoint.read_bytes()
    put(step, key, sources, DEST, staged, sizes)
    upload = measure(step, key, "put", sizes[-1])
    check(checkpoint.read_bytes() == before, "临时上传或状态查询改写了历史")
    report = poll(step, checkpoint, history(checkpoint), upload)
    step("advance", "flushed", seconds=59)
    before = checkpoint.read_bytes()
    check(admin(step, "fw-compat") == report and checkpoint.read_bytes() == before, "同一传输在一分钟内重复写入")
    step("advance", "flushed", seconds=1)
    poll(step, checkpoint, history(checkpoint), upload)
    print("1. 两份私聊附件上传至二号站。巡检在第 59 秒跳过重复记录，第 60 秒刷新，未改写一号站。")

    argv = [*SECOND, "run", "ZIP打包", *staged, "--bg"]
    start = pc(step, key, argv, "submitted")
    check(start["slot"] == 2 and start["requests"] == ["run"], start)
    call = dict(handle=key["handle"], thread=key["thread"], argv=["pc", "wait", start["job"]], defer_get=True)
    done = step("assistant-pc", "completed", id=key["id"], pc=call)
    name = f"packed-{start['job']}.zip"
    check(done["slot"] == 2 and done["job"] == start["job"] and done["task"] == "ZIP打包"
          and done["state"] == "done" and done["path"] == done["result"] == "成果/" + name
          and set(done["requests"]) == {"wait"}, done)
    pc(step, key, ["pc", "get", done["path"], OUT])
    check(measure(step, key, "put", sizes[-1]) == upload, "等待或错站领取改变了传输记录")
    get = [*SECOND, "get", done["path"], OUT]
    got = pc(step, key, get, "pc-get")
    check(got["job"] == start["job"] and got["slot"] == 2 and got["path"] == done["path"]
          and got["name"] == name and got["size"] > 0 and got["requests"] == ["get"], got)
    pc(step, key, get)
    download = measure(step, key, "get", got["size"])
    # A changed transfer has already updated seen, even within a minute.
    before = checkpoint.read_bytes()
    admin(step, "fw-compat")
    check(checkpoint.read_bytes() == before, "下载后的巡检重复记录同一传输")
    return key, argv, dict(done, result=got["result"]), got, download


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="station-poll-", dir=work) as tmp:
        root = Path(tmp)
        lab, final = Lab(binary, root), root / "imported"
        with tempfile.TemporaryDirectory(prefix="original-", dir=root) as source:
            store, folder = Path(source) / "source", Path(source) / "host"
            with lab.session(NORMAL, store) as step:
                key, argv, job, got, download = prepare(step, store / "session.json")
            before = tree(store)
            count = transfer(lab, "host-export", store, folder)
            files = tree(folder)
            check(len(files) == count and tree(store) == before, "导出修改了原记录或遗漏文件")
            data = inspect(files, key, job, got["name"])
            check(len(data) == got["size"] and hashlib.sha256(data).hexdigest() == got["sha256"],
                  "导出的 ZIP 与领取回执不符")
            check([path for path in files if path.startswith("var/lib/workspace-compute/ws01/seen")] == [SEEN],
                  "站点历史文件错位")
            seen = json.loads(files[SEEN])
            check(set(seen) == {"lastOnline", "lastXfer"} and seen["lastXfer"] == download, seen)
            check(transfer(lab, "host-import", folder, final) == count and tree(folder) == files, "导入改写了普通目录")
        check(not Path(source).exists(), "原会话或中转目录未清理")
        print("2. 暂存文件直接打包，等待只返回路径。显式取件后，普通整机目录里的二号站记录与 ZIP 下载回执一致。")
        with lab.session(NORMAL, final) as step:
            restored = reading(step)
            check(restored["lastOnline"] == seen["lastOnline"] and restored["last_xfer"] == download, restored)
            rid = finish(step, key, argv, job, got["name"], data, "")
        with lab.session(NORMAL, final) as step:
            idle(step)
            delivery(step, rid, PEER, "error")
            denied(step, "repeat", PEER, got["name"])
            check(reading(step)["last_xfer"] == download, "微信领取替换了站端下载记录")
        print("3. 导入后原私聊领取并确认同一份 ZIP。冷启动后传输摘要保留，重复确认和领取均被拒绝。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-station-poll-") as tmp:
        root = Path(tmp).resolve()
        exe = root / ("station.exe" if os.name == "nt" else "station")
        build(exe)
        count, sessions = exercise(exe, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
