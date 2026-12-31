"""Apply offline host limits and recover the original private ZIP delivery."""

import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_components import admin
from assistant_filelink import collect
from assistant_messages import text_turn
from assistant_multi_get import OTHER
from assistant_pc import pc, submit_message
from assistant_policy import compute, permission
from assistant_register import link, offer
from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, Lab, NORMAL, message
from integrated_route import GROUP
from native_targets import FILES
from reattach import supervised
from turns import transfer


CONTACTS = [dict(name=PEER, agent="codex"), dict(name=OTHER, agent="claude")]
GROUPS = [dict(name="项目组", agent="codex", self="助手", members=["张三"])]
FULL = "COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=3\n"
LOW = "COMM=group\nCOMPUTE=task\nCOMPUTE_STATIONS=1\n"
OFF = "COMM=private,group\nCOMPUTE=off\nCOMPUTE_STATIONS=3\n"


def refresh(step, limits, *, comm=0, compute_limits=0, **faults):
    # Empty observations keep telemetry independent of the policy counters.
    payload = dict(computeSeen=[], **faults)
    if limits is not None:
        payload["hostLimits"] = limits
    reply = step("admin", admin=dict(argv=["fw-compat"], payload=payload))
    check(reply["ok"], reply)
    data = reply["data"]
    expected = dict(commControl=comm, computeLimits=compute_limits)
    for field, count in expected.items():
        check(data.get(field) == (count or None) and (field in data) == bool(count), data)


def unchanged(step, store, limits):
    checkpoint = store / "session.json"
    before = checkpoint.read_bytes()
    refresh(step, limits)
    check(checkpoint.read_bytes() == before, "重复刷新改写了会话")


def pending(step, package, limit):
    status = admin(step, "compute", "status", "ws01")
    first, second, third = status["stations"]
    check(status["maxStations"] == limit and status["mode"] == "multi"
          and [row["slot"] for row in status["stations"]] == [1, 2, 3], status)
    check(all(row["paired"] and row["online"] and row["effective"] == ["task"]
              for row in (first, second)), status)
    check(not third["paired"] and not third["online"] and third["waiting"]
          and third["pending"] == {k: package[k] for k in ("pairId", "stationDays", "expires")}, third)


def register(step, request, error=None):
    receipt = compute(step, "register-key", **request)
    result = receipt["result"]
    check(receipt["handled"] and result["v"] == 1 and result["nonce"] == request["nonce"]
          and receipt["paired"] == result["ok"] == (error is None), receipt)
    if error:
        check(result["code"] == receipt["code"] == error and "fingerprint" not in result, receipt)
    else:
        check(result["fingerprint"] == receipt["fingerprint"] and result["fingerprint"], receipt)


def private_blocked(step, mid):
    row = message(step, mid, PEER, "drop", text="@codex 私聊测试")
    check(row["reason"] == "unknown-peer" and "id" not in row and "to" not in row, row)


def reduce_limit(step, store):
    step("roster", roster=dict(contacts=CONTACTS, groups=GROUPS))
    check(step("bridge-tick", tick={})["state"] == "running", "通信区未就绪")
    step("station-mode", mode="multi")
    package = offer(step)
    request = dict(v=1, pairId=package["pairId"], nonce="12" * 16, pub="qa-device-3")
    pending(step, package, 3)
    refresh(step, LOW, commWriteFailed=["ws02"], computeWriteFailed=["ws01"])
    # Retry from the saved host configuration, without resending it.
    refresh(step, None, comm=1, compute_limits=1)
    unchanged(step, store, LOW)
    register(step, request, "unavailable")
    pending(step, package, 1)
    private_blocked(step, "private-off")
    group = message(step, "group-only", GROUP, "forward", sender="张三", text="@助手 核对登记状态")
    text_turn(step, group, "张三：核对登记状态", "ext-codex-g1")
    check(not step("status")["pending"], "群聊结束后仍有待处理回合")
    return package, request


def migrate(lab, store, target, package=None):
    # Round-trip ordinary files only. No command history is available at the destination.
    folder = store.parent / "directory"
    count = transfer(lab, "host-export", store, folder)
    files = tree(folder)
    check(len(files) == count and HISTORY not in files, "导出数量错或含完整会话")
    check(files["etc/workspace-mgr/limits.conf"].decode() == (LOW if package else FULL), "主机选项不一致")
    control = json.loads(files["etc/workspace-mgr/wxbridge/ws02/contacts.json"])
    expected = dict(contacts=CONTACTS, groups=GROUPS) if not package else dict(private=False, contacts=[], groups=GROUPS)
    check(control == expected, control)
    policy = json.loads(files["var/lib/workspace-compute/ws01/policy.json"])
    check(policy == dict(server=["task"], set=["task"]), policy)
    public = json.loads(files["run/workspace-compute/ws01/stations.json"])
    slots = [r["slot"] for r in public["stations"]]
    check(public["mode"] == "multi" and public["max"] == (1 if package else 3)
          and slots == ([1, 2] if package else [1, 2, 3]), public)
    if package:
        waiting, = json.loads(files["study/stations/ws01.json"])["pending"]["slots"]
        check(waiting == {k: package[k] for k in ("slot", "pairId", "stationDays", "expires")}, waiting)
    check(transfer(lab, "host-import", folder, target) == count and tree(folder) == files, "导入遗漏或改写文件")


def permissions(step, server, granted):
    state = admin(step, "compute", "status", "ws01")
    third = state["stations"][2]
    effective = ["task"] if granted else []
    check(state["enabled"] == server and state["server"] == (["task"] if server else [])
          and state["set"] == state["effective"] == third["effective"] == effective
          and third["slot"] == 3 and third["paired"] and third["online"] and not third["waiting"], state)


def restore(step, store, package, request):
    pending(step, package, 1)
    private_blocked(step, "still-private-off")
    refresh(step, FULL, comm=1, compute_limits=1)
    pending(step, package, 3)
    register(step, request)
    register(step, request, "used")
    link(step, package)
    permissions(step, True, True)
    key, paths = submit_message(step, "codex", FILES, "请用三号站打包两份附件")
    argv = ["pc", "--站", "3", "run", "ZIP打包", *paths, "--bg"]
    item, = step("assistant-status", mode="collect")["items"]
    check(item["origin"] and item["can_compute"] and all(item[k] == v for k, v in key.items()), item)
    binding = {k: item[k] for k in ("thread", "handle", "origin")}

    def command(args, action):
        reply = step("assistant-pc", action, id=key["id"], pc=dict(binding, argv=args))
        if action == "error":
            check(not {"job", "result", "requests", "attachment"}.intersection(reply), reply)
        else:
            check(reply["slot"] == 3 and reply["id"] == key["id"] and reply["work"] == "ws01", reply)
        return reply

    refresh(step, OFF, compute_limits=1)
    permissions(step, False, False)
    command(argv, "error")
    refresh(step, FULL, compute_limits=1)
    unchanged(step, store, FULL)
    permissions(step, True, False)
    command(argv, "error")
    permission(step, True)
    permissions(step, True, True)
    pc(step, key, argv)  # Omit the imported origin, even though task permission is back.
    check(not step("runtime-status")["stations"], "缺少授权或来源标记时仍启动了算力站")
    job = command(argv, "submitted")
    check(job["requests"] == ["put", "put", "run"], job)
    restarted = step("restart-workspace", "restarted")
    check(restarted["jobs"] == restarted["stations"] == step.runs == 1 and not restarted["uploads"], restarted)
    done = command(["pc", "wait", job["job"]], "completed")
    check(done["job"] == job["job"] and done["state"] == "done" and step.runs == 1
          and done["requests"][-1] == "get" and set(done["requests"][:-1]) == {"wait"}, done)
    return key, done, argv


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="host-refresh-", dir=root) as tmp:
        folder = Path(tmp)
        lab = Lab(binary, folder)
        target = folder / "imported"
        with tempfile.TemporaryDirectory(dir=folder) as middle:
            store = Path(middle) / "store"
            with tempfile.TemporaryDirectory(dir=folder) as source:
                first = Path(source) / "store"
                with lab.session(NORMAL, first) as step:
                    package, request = reduce_limit(step, first)
                migrate(lab, first, store, package)
            print("1. 刷新失败后重试，降为一站并关闭私聊。已配二号保留，三号申请未消费，群聊仍能回复。")
            with supervised(binary, folder, store) as step:
                delivery = restore(step, store, package, request)
                count = step.count
            migrate(lab, store, target)
        print("2. 恢复三站后原申请登记成功。关闭再开启算力后，重新授权才可打包，工作区重启后取回原任务。")
        with lab.session(NORMAL, target) as step:
            permissions(step, True, True)
            collect(step, delivery)
        print("3. 再次迁移后由原私聊领回 ZIP，核对两份附件，拒绝他人领取、代确认和重复领取。")
    return count + lab.count, 1 + lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-host-refresh-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
