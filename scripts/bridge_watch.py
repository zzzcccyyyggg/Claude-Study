"""Replay a supervised desktop across diagnostics and management restarts."""
import base64
import hashlib
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_messages import GROUP, send
from assistant_pc import answer, pc
from bootstrap import check
from chunks import PEER, station
from demo import build
from workspace_resources import admin


def tick(step, ms, phase, gen, *, observed=True, **kwargs):
    result = step("bridge-tick", tick=dict(elapsed_ms=ms, **kwargs))
    w = result["watch"]
    check(result["observed"] is observed and w["generation"] == gen and w["phase"] == phase, result)
    if not observed:
        check(result["result"] == "waiting" and result["items"] == [] and not result["read"], result)
    return result


def diagnose(step):
    status = admin(step, "host-status")
    check(status["prepared"] and len(status["checks"]) == 9 and not status["missing"]
          and all(v["ok"] for v in status["checks"].values())
          and status["capacity"]["running"] == status["capacity"]["sharedRunning"] == 1, status)

    def process(pid, uid, name, mb):
        return dict(pid=str(pid), uid=uid, cmdline=base64.b64encode(name).decode("ascii"),
                    rollup=f"Rss: 12345 kB\nPss: {mb*1024} kB\n")

    def cgroup(used, anon):
        return dict(path="0::/workspace.slice/desktop.service\n", directories={
            "/workspace.slice": dict(current=str(used << 20), max=str(2048 << 20),
                                     stat=f"anon {anon << 20}\nfile {120 << 20}\n")})

    raw = dict(processes=[process(7, 101, b"./wechat\0--example", 350),
                          process(8, 101, b"python\0wxbridge", 210),
                          process(9, 102, b"chrome", 290)],
               current=cgroup(832, 650), samples=[cgroup(890, 690)], final=cgroup(820, 710))
    data = step("diagnose", "diagnostic", diagnostic=dict(memory=dict(uid=101, raw=raw)))["memory"]
    check(data["groupsMB"]["微信"] == 350 and data["groupsMB"]["OCR 和本程序"] == 210
          and sum(data["groupsMB"].values()) == 560 and data["cgroupMB"]["current"] == 832
          and data["peakCurrentMB"] == 890 and data["peakAnonMB"] == 710 and data["lines"], data)


def launch(step):
    check(step("bridge-describe")["status"] is None, "首次轮询前出现了状态记录")
    start = step("bridge-watch", mode="start")
    check(start["result"] == "started" and start["stdout"].endswith("看它的状态\n"), start)
    check(step("bridge-watch", mode="start")["result"] == "already-running", "重复启动")
    tick(step, 0, "running", 1, connection=dict(environments=["ws01"]))
    running = step("bridge-describe")
    check(running["fresh"] and running["started"] and running["status"]["state"] == "running", running)
    tick(step, 999, "running", 1, observed=False, window="no-window")
    tick(step, 2001, "running", 1)
    check(admin(step, "wxbridge-status ws02")["status"]["age"] == 3, "管理端刷新了旧时间戳")
    check(step("bridge-describe")["status"] == running["status"], "心跳提前写入")
    owner = dict(owner="watch-test")
    hold = step("yield", **{"yield": dict(owner, op="hold", running=True)})
    check(hold["state"]["phase"] == "waiting", hold)
    stopped = tick(step, 1000, "restart", 1)
    check(stopped["exit_code"] == 5 and stopped["state"] == "diag", stopped)
    step("yield", **{"yield": dict(owner, op="poll", running=False)})
    tick(step, 5000, "yield", 1, observed=False)
    diagnose(step)
    step("yield", **{"yield": dict(owner, op="release")})
    check(step("bridge-describe")["status"]["state"] == "diag", "锁释放后未保留最后状态")
    print("1. 看守只启动一次。微信桥主动让出，诊断按用户核对进程和内存峰值，等待期间不采集新消息。")


def recover(step):
    tick(step, 4999, "yield", 1, observed=False)
    tick(step, 1, "running", 2)
    first = step("bridge-describe")
    check(first["fresh"] and first["status"]["state"] == "running", first)
    fault = tick(step, 1000, "backoff", 2, fault="loop")
    check(fault["errors"] == 1 and fault["watch"]["wait_ms"] == 2000, fault)
    tick(step, 999, "backoff", 2, observed=False)
    check(step("bridge-describe")["status"] == first["status"], "异常退避时过早写了状态")
    tick(step, 1, "backoff", 2, observed=False)
    check(step("bridge-describe")["status"]["updatedAt"] == first["status"]["updatedAt"] + 2, "退避写入时间错误")
    admin(step, "stop ws01")
    blocked = tick(step, 1000, "running", 2)
    check(blocked["state"] == "not-ready" and blocked["why"] == "no-orca", blocked)
    admin(step, "start ws01")
    reload = tick(step, 30000, "restart", 2)
    check(reload["result"] == "reload" and reload["exit_code"] == 4, reload)
    wake = tick(step, 4999, "restart", 2, observed=False)
    check(wake["wait_ms"] == 1, wake)
    print("2. 重开管理进程后，保留诊断锁等待期限。核对异常退避、工作区停启、重新连接和重载延时。")


def verify(step):
    old = [dict(side="L", text="以前的消息"), dict(side="R", text="已处理")]
    frame = dict(title=PEER, rows=old)
    baseline = tick(step, 1, "running", 3, screen=frame)
    check(baseline["alignment"] == "first" and not baseline["items"], baseline)
    group = dict(title=GROUP, group=True, rows=[dict(side="L", sender="张三", text="@助手 已处理")])
    tick(step, 1000, "running", 3, screen=group)
    switch = tick(step, 1000, "running", 3, unread=[PEER])
    check(switch["selection"] == "switch-unread" and switch["to"] == PEER, switch)
    tick(step, 1000, "running", 3, screen=frame)
    name, payload = "复核.txt", b"observed after restart\n"
    item = dict(name=name, data=base64.b64encode(payload).decode("ascii"))
    caption = "请校验恢复后收到的文件"
    rows = old + [dict(side="L", attachment=item), dict(side="L", text="@claude " + caption)]
    latest = tick(step, 1000, "running", 3, screen=dict(title=PEER, rows=rows))
    check(latest["alignment"] == "overlap" and [v["action"] for v in latest["items"]] == ["buffer", "buffer"], latest)
    task, = step("advance", "flushed", seconds=4)["items"]
    source = "data/transfer/in/" + name
    check(task["attachments"] == task["uploaded"] == 1, task)
    key = send(step, task, caption + " @" + source)
    digest = hashlib.sha256(payload).hexdigest()
    argv = ["pc", "run", "文件校验", source, digest]
    result = pc(step, key, argv, "completed")
    check(result["requests"][:2] == ["put", "run"] and result["slot"] == 1
          and result["result"] == f"{name} 共 {len(payload)} 字节，SHA-256 为 {digest}", result)
    delivered = answer(step, (key, result, argv))
    step("ack", "error", id=delivered["id"])
    step("dispatch-peek", "error")
    check(not step("status")["pending"], "仍有待处理请求")
    print("3. 第三次启动后只收取新增的私聊附件。隔离区提交给一号站校验，原私聊确认一次，待办归零。")


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="watch-", dir=root) as tmp:
        folder = Path(tmp)
        store = folder / "state"
        with station(binary, folder, store) as step:
            launch(step)
            count = step.count
        with station(binary, folder, store) as step:
            recover(step)
            count += step.count
        with station(binary, folder, store) as step:
            verify(step)
            return count + step.count, 3


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory() as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"已通过 {count} 次交互，启动 {sessions} 个会话进程。")
