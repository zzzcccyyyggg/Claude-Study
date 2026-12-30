"""Provision from two inventory snapshots, then exercise a local owner's controls."""
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND
from assistant_multi_get import OTHER, denied
from assistant_pc import answer, pc, submit_message
from assistant_stations import output
from assistant_tables import take
from bootstrap import check
from chunks import PEER
from demo import build
from host_files import EMPTY, Lab, panel
from workspace_resources import admin


PATH = "/ws01/stations/2/"
OWNER = dict(tiers=["task"], paused=False, update_disabled=False, cpu_percent=35,
             memory_mb=1024, max_jobs=2, folder_gb=12)
ROWS = [dict(slot=i, label=name, online=True) for i, name in enumerate(["一号", "二号"], 1)]
FILES = {"清单.txt": "需要归档的合成清单。\n".encode(), "项目.csv": b"item,n\npen,3\n"}


def provision(step):
    source = dict(cpuCores=4, meminfo="MemTotal: 8388608 kB\nMemAvailable: 6291456 kB",
                  limits="HOST_RESERVE_MB=1024\nRESERVED_PORTS=6770", netns="ws03 (id: 1)",
                  listeners="LISTEN 0 8 *:6768\nLISTEN 0 8 *:6769",
                  nsListeners={"ws03": "LISTEN 0 8 *:6771"},
                  declarations=[dict(kind="unit", name="demo.service", text="--port=6772")])
    capacity = admin(step, "host-status", dict(inventory=source))["capacity"]
    check(capacity["memAllocatableMB"] == 7168 and capacity["memAvailableMB"] == 6144, capacity)

    def reserve(second, *failure):
        scans = dict(scans=[source, second], userLookup=[2, 2])
        payload = dict(request=dict(user="workdemo", memoryMB=2048), inventory=scans)
        return admin(step, "allocate", payload, *failure)

    reserve(dict(source, exitCodes={"ns:ws03": 124}), 6, "清点资源")
    reserve(dict(source, links="2: veth-ws01@if8:"), 4, "分配")
    check(not panel(step, ""), "失败的预留留下分区")
    rec = reserve(source)
    check(rec["id"] == "ws01" and rec["port"] == 6773 and rec["state"] == "allocating", rec)
    for cmd in ("provision", "setup", "start"):
        admin(step, cmd + " ws01")
    comm = panel(step, "", dict(role="comm", name="消息站", user="chatdemo",
                               contact=PEER, target="ws01"), 202)
    check(comm["id"] == "ws02" and comm["link"]["paired"], comm)
    step("stations", id="ws01", mode="multi", stations=ROWS)
    panel(step, "/ws02/filelink", dict(on=True))
    check(step("status")["files"], "未授权附件交接")


def setting(step, **changes):
    return panel(step, PATH + "settings", dict(OWNER, **changes))


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="desktop-", dir=work) as tmp:
        root = Path(tmp)
        lab, store = Lab(binary, root), root / "state"
        with lab.session(EMPTY, store) as step:
            provision(step)
            check(setting(step, paused=True)["status"]["paused"], "电脑暂停未生效")
            panel(step, PATH + "settings", dict(OWNER, max_jobs=0), 400)
            check(not panel(step, "/ws01/stations/1/state")["configured"], "改动影响了一号站")
            step("roster", roster=dict(contacts=[dict(name=PEER, agent="codex"),
                                               dict(name=OTHER, agent="claude")]))
            step("bridge-tick", tick={})
            key, paths = submit_message(step, "codex", FILES, "请用二号站打包")
            args = [*SECOND, "run", "ZIP打包", *paths]
            pc(step, key, args)
            check(step("status")["slot"] == 1 and not step("runtime-status")["stations"],
                  "暂停时发生了替代派单")
        print("1. 两次清点不一致时保留空主机。确认后分配 6773，绑定通信区。二号站暂停时不切换到一号站。")

        with lab.session(EMPTY, store) as step:
            paused = output(step, key, "pc-status", 2, "--站", "2", "status", "--json")
            check(paused["paused"] and paused["workload"]["max_jobs"] == 2, paused)
            local = setting(step, tiers=[])
            check(local["status"]["allowed"] == ["task"] and not local["status"]["effective"], local)
            pc(step, key, args)
            panel(step, "/ws01/compute/tiers", dict(tiers=[]))
            check(not setting(step)["status"]["effective"], "本机设置扩大了服务器授权")
            pc(step, key, args)
            panel(step, "/ws01/compute/tiers", dict(tiers=["task"]))
            done = pc(step, key, args, "completed")
            trace = done["requests"]
            check(done["slot"] == 2 and trace[:3] == ["put", "put", "run"]
                  and trace[-1] == "get" and set(trace[3:-1]) <= {"wait"}
                  and done["exit_code"] == 0 and done["path"] in done["stdout"], done)
            status = output(step, key, "pc-status", 2, "--站", "2", "status", "--json")
            limits = status["workload"]
            check(status["effective"] == ["task"] and status["limit_mb"] == 12288
                  and (limits["max_jobs"], limits["cpu_percent"], limits["memory_mb"]) == (2, 35, 1024), status)
            setting(step, paused=True)
            setting(step)
            worker, = step("runtime-status")["stations"]
            check(worker["process"] and worker["connected"] and worker["slot"] == 2, worker)
            for off in (True, False):
                view = panel(step, PATH + "connection", dict(disconnected=off))
                check(view["settings"].get("disconnected", False) == off
                      and not view["status"]["online"] and not view["status"]["allowed"], view)
                if off:
                    step("stations", id="ws01", mode="multi", stations=ROWS)
                    check(not panel(step, PATH + "state")["status"]["online"], "离线期间接收了迟到的确认")
        print("2. 电脑与服务器分别撤销许可都能阻止提交。双向允许后，原请求在二号站完成。关闭连接再请求重连仍需确认。")

        with lab.session(EMPTY, store) as step:
            check(not panel(step, PATH + "state")["status"]["online"], "重启自动代替了上线确认")
            step("stations", id="ws01", mode="multi", stations=ROWS)
            confirmed = panel(step, PATH + "state")
            check(confirmed["status"]["effective"] == ["task"] and confirmed["settings"]["folder_gb"] == 12,
                  confirmed)
            item = answer(step, (key, done, args))
            name, raw = take(step, item, "desktop")
            check(len(raw) == done["size"], "领取的字节数与站端报告不符")
            with zipfile.ZipFile(io.BytesIO(raw)) as archive:
                check(sorted(archive.namelist()) == sorted(FILES) and
                      all(archive.read(k) == v for k, v in FILES.items()), "附件与清单不符")
        with lab.session(EMPTY, store) as step:
            denied(step, "again-desktop", PEER, name)
            check(step("status")["pending"] == 0 and not step("runtime-status")["stations"], "重启重复了任务")
        print("3. 重启后显式确认电脑上线。原私聊取回的 ZIP 包含两份原件，其他人不能领取，重复领取被拒绝。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-owner-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        count, sessions = exercise(station, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
