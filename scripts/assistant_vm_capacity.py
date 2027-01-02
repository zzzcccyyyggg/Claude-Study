"""Drive guest reservation and desktop task scheduling through two private turns."""

import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_desktop import setting
from assistant_folder import SECOND
from assistant_pc import answer, pc
from assistant_stations import output
from assistant_vm_ports import answer as finish_owner, private_turn
from bootstrap import check
from demo import build
from vm_files import policy, vm_session


def configure(step, memory):
    current = setting(step, tiers=["task", "native"], memory_mb=memory, max_jobs=3)
    check(current["status"]["effective"] == ["task", "native"]
          and current["settings"]["memory_mb"] == memory, current)


def capacity(step, key, memory, state, count):
    status = output(step, key, "pc-status", 2, "--站", "2", "status", "--json")
    check(status["online"] and status["vm_state"] == state and status.get("queue", 0) == count
          and status["workload"] == dict(max_jobs=3, cpu_percent=35, memory_mb=memory, running=[]), status)


def exercise_case(step, mode):
    check(step("station-mode", mode="multi")["slot"] == 1, "默认站点有误")
    check(step("bridge-tick", tick={})["state"] == "running", "工作区未就绪")
    owner = private_turn(step, "codex", "核对二号站客机的工具清单")
    worker = private_turn(step, "claude", "请在二号站排队自检")
    policy(step, ["task", "native"])
    configure(step, 1536)
    boot = pc(step, owner, [*SECOND, "toolchain", "list"], "pc-toolchain")
    check(boot["state"] == "done" and boot["slot"] == 2 and boot["exit_code"] == 0
          and boot["requests"] == ["status", "vm.ensure", "toolchain", "exec.read"], boot)

    foreground = pc(step, worker, [*SECOND, "run", "自检"])
    check("--bg" in foreground["error"] and "尚未提交" in foreground["error"], foreground)
    check(not pc(step, worker, [*SECOND, "jobs"], "jobs")["jobs"], "拒绝前台等待却留下了任务")
    queued = pc(step, worker, [*SECOND, "run", "自检", "--bg"], "submitted")
    job = queued["job"]
    check(queued["state"] == "queued" and queued["slot"] == 2 and queued["requests"] == ["run"]
          and queued["stdout"] == f"{job}  自检  排队中", queued)
    early = pc(step, worker, [*SECOND, "wait", job])
    check("仍在排队" in early["error"], early)
    listing = pc(step, worker, [*SECOND, "jobs"], "jobs")
    check(listing["jobs"] == [dict(id=job, state="queued", task="自检")]
          and listing["stdout"] == queued["stdout"], listing)
    check(not pc(step, worker, ["pc", "jobs"], "jobs")["jobs"], "一号站出现二号站任务")
    pc(step, owner, [*SECOND, "cancel", job])
    pc(step, owner, [*SECOND, "wait", job])
    capacity(step, owner, 1536, "running", 1)
    memory, state = 1536, "running"
    if mode == "raise":
        configure(step, 2045)
        capacity(step, owner, 2045, state, 1)
        memory = 2046
        configure(step, memory)
    elif mode == "stop":
        stop = pc(step, owner, [*SECOND, "vm", "stop"], "pc-vm-stop")
        check(stop["requests"] == ["vm.stop"] and stop["state"] == "off", stop)
        state = "off"
    elif mode == "overcommit":
        memory, state = 1024, "off"
        configure(step, memory)
    elif mode in ("withdraw", "disable"):
        policy(step, ["task"] if mode == "withdraw" else [])
        pc(step, owner, [*SECOND, "vm", "stop"])
        if mode == "disable":
            pc(step, worker, [*SECOND, "wait", job])
        policy(step, ["task", "native"])
        state = "off"
    else:
        cancelled = pc(step, worker, [*SECOND, "cancel", job], "cancel")
        check(cancelled["state"] == "cancelled" and cancelled["requests"] == ["cancel"]
              and cancelled["job"] == job, cancelled)
    wait = [*SECOND, "wait", job]
    cancel = mode in ("cancel", "disable")
    result = pc(step, worker, wait, "cancelled" if cancel else "completed")
    check(result["job"] == job and result["slot"] == 2 and set(result["requests"]) == {"wait"}
          and result["state"] == ("cancelled" if cancel else "done")
          and result["exit_code"] == int(cancel) and result["result"], result)
    rows = pc(step, worker, [*SECOND, "jobs"], "jobs")["jobs"]
    check(rows == [dict(id=job, state=result["state"], task="自检")], rows)
    capacity(step, owner, memory, state, 0)
    check(step("status")["slot"] == 1, "单次指定二号站改变了默认站")
    answer(step, (worker, result, wait))
    finish_owner(step, owner, "已核对二号站客机工具清单。")
    check(step("status")["pending"] == 0, "私聊回执没有清空")


def exercise(binary, work):
    counts = []
    for i, (case, description) in enumerate((
        ("stop", "二号站客机占满内存，关机后原编号的自检完成。"),
        ("raise", "3 个并发槽剩余 509 MB 时仍排队，剩余 510 MB 时开始运行。"),
        ("overcommit", "下调至 1024 MB，客机退出后原任务继续。"),
        ("cancel", "另一会话不能代取消，原会话取消并领取唯一回执。"),
        ("withdraw", "管理员撤回客机权限，保留的自检完成，恢复权限不自动开机。"),
        ("disable", "管理员一并取消任务权限，恢复后只取到取消回执。"),
    ), 1):
        with tempfile.TemporaryDirectory(prefix="vm-capacity-", dir=work) as tmp:
            with vm_session(binary, Path(tmp)) as step:
                exercise_case(step, case)
                counts.append(step.count)
        print(f"{i}. {description}")
    return sum(counts), len(counts)


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-vm-capacity-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        count, sessions = exercise(station, root)
    print(f"通过 {count} 次请求，{sessions} 个独立会话。")
