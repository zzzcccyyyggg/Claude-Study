"""Exercise workspace admission and a WeChat file round trip after recovery."""

import hashlib
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_pc import answer, pc, submit_message
from bootstrap import check
from chunks import station
from demo import build


def admin(step, cmd, payload=None, code=0, stage=None):
    request = dict(argv=cmd.split())
    if payload is not None:
        request["payload"] = payload
    out = step("admin", admin=request)
    check(out["ok"] == (code == 0), out)
    if code:
        check(out["code"] == code and out["step"] == stage and not out.get("changed"), out)
        return out["message"]
    return out["data"]


def capacity(step, committed, workers=1):
    info = admin(step, "host-status")["capacity"]
    check(info["memCommittedMB"] == committed and info["memAllocatableMB"] == 15616
          and info["sharedRunning"] == 1 and info["running"] == workers, info)


def sample(step, target, state, high, bad=False):
    pressure = "some avg10=0.03 avg60=0.02 avg300=0.01 total=13\n"
    pressure += "full avg10=7.00 avg60=8.25 avg300=2.50 total=26\n"
    data = dict(current="1073741825\n", high="max" if high is None else str(high << 20),
                pressure=pressure if not bad else pressure.replace("8.25", "100.01"))
    status = admin(step, "status " + target, data)
    expected = dict(usedMB=1024, highMB=high, fullAvg60=8.25, fullAvg300=2.50)
    check(status["state"] == state and status["memoryNow"] == (expected if state == "running" and not bad else None), status)


def exhaust(step):
    capacity(step, 3072)
    sample(step, "ws01", "running", 2560)
    sample(step, "ws02", "running", None)
    sample(step, "ws02", "running", 2560, bad=True)
    admin(step, "set-resources ws01", {}, 3, "状态")
    other = admin(step, "allocate")
    check(other["id"] == "ws03" and other["state"] == "allocating", other)
    admin(step, "provision ws03")
    change = "set-resources ws03"
    admin(step, change, dict(cpus=1), 2, "参数校验")
    admin(step, change, dict(cpus=2, memoryMB=3072), 3, "修改资源")
    admin(step, change, dict(cpus=9, memoryMB=500), 3, "资源检查")
    admin(step, change, dict(cpus=4, memoryMB=15617), 3, "资源检查")
    check(admin(step, "status ws03")["memoryMB"] == 3072, "拒绝调额后原值变化")
    admin(step, change, dict(cpus=3, memoryMB=14000))
    admin(step, "start ws03", code=4, stage="容量检查")
    capacity(step, 3072)
    admin(step, "stop ws01")
    sample(step, "ws01", "stopped", 2560)
    capacity(step, 0, 0)
    admin(step, "start ws03")
    admin(step, "start ws01", code=4, stage="容量检查")
    capacity(step, 14000)
    step("runtime-status", "error")
    poll = step("bridge-tick", tick={})
    check(poll["state"] == "not-ready" and not poll["read"] and not poll["items"], poll)
    print("1. 通信区不占独占额度。两个工作区可以分别配置，合计超过可分配内存时不能同时启动。")


def resume(step):
    capacity(step, 14000)
    check(admin(step, "status ws01")["state"] == "stopped", "重启后工作区意外恢复")
    admin(step, "stop ws03")
    result = admin(step, "set-resources ws01", dict(cpus=3, memoryMB=4096))
    check(result == dict(id="ws01", cpus=3, memoryMB=4096), result)
    admin(step, "start ws01")
    sample(step, "ws01", "running", 3413)
    capacity(step, 4096)
    early = step("bridge-tick", tick=dict(elapsed_ms=29999))
    check(early["state"] == "not-ready" and not early["recheck"], early)
    reload = step("bridge-tick", tick=dict(elapsed_ms=1))
    check(reload["result"] == "reload" and reload["exit_code"] == 4 and reload["recheck"], reload)
    check(step("bridge-tick", tick={})["state"] == "running", "通信区没有恢复")
    print("2. 重开管理进程后释放占用，原工作区调至 3 核、4096 MiB，重新启动并恢复微信通信。")
    name, data = "确认.txt", b"workspace resumed\n"
    digest = hashlib.sha256(data).hexdigest()
    request, paths = submit_message(step, "claude", {name: data}, "请核对恢复后的附件")
    argv = ["pc", "run", "文件校验", paths[0], digest]
    result = pc(step, request, argv, "completed")
    check(result["slot"] == 1 and result["requests"][:2] == ["put", "run"]
          and result["result"] == f"{name} 共 {len(data)} 字节，SHA-256 为 {digest}", result)
    item = answer(step, (request, result, argv))
    step("ack", "error", id=item["id"])
    step("dispatch-peek", "error")
    print("3. 合成私聊发出附件，一号站完成实际校验，结果回到原联系人，重复确认被拒绝。")


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="resources-", dir=root) as tmp:
        folder = Path(tmp)
        store = folder / "state"
        with station(binary, folder, store) as step:
            exhaust(step)
            first = step.count
        with station(binary, folder, store) as step:
            resume(step)
            return first + step.count, 2


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-resources-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
