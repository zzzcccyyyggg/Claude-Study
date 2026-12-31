"""Keep a private attachment turn across offline conversation-link failures."""

import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_components import COMM, WORK, XFER, admin, unavailable
from assistant_filelink import collect, registration
from assistant_folder import SECOND
from assistant_pc import pc, submit_message
from assistant_ports import route
from assistant_tables import setup
from bootstrap import check
from chunks import PEER, station
from demo import build
from host_files import message
from native_targets import FILES
from reattach import supervised


START = 6768
MOVED = 6773
NO_FORWARDER = "通讯区里的转发没有在运行"


def forwarder(report, port, running):
    service = report["forwarder"]
    check(service["installed"] is bool(port) and service["enabled"] is bool(port)
          and service["running"] is running and service["port"] == port
          and service["activePort"] == (port if running else 0) and not service["pairUnit"], service)


def observe(step, action, *, code=0, error="", port=START, running=True, **fields):
    payload = dict(observe=True, **fields)
    report = step("admin", admin=dict(argv=["orcalink", action, COMM], payload=payload))
    check(bool(report.get("reassert")) == (code == 0 and action in ("add", "remove")), report)
    if code:
        check(not report["ok"] and report["code"] == code and report["step"] == "Orca 通道"
              and report["message"] == error and "data" not in report, report)
    else:
        check(report["ok"], report)
        data = report["data"]
        check(data["id"] == COMM, data)
        if action == "remove":
            check(not data["enabled"] and data["removed"] == 3, data)
        elif action == "add":
            check(data["target"] == WORK and data["enabled"] and data["rules"] == 6
                  and data["forwarder"] is running, data)
        else:
            check(data["target"] == WORK and data["paired"], data)
    forwarder(report, port, running)
    return report


def blocked(step, key, command, label, *, enabled=True, paired=False):
    comm = admin(step, "status", COMM)
    check(comm["link"] == dict(enabled=enabled, paired=paired) and comm["xfer"] == XFER, comm)
    current = step("status")
    check(current["files"] and not current["linked"] and current["pending"] == 1, current)
    text = message(step, label, PEER, "drop", text="请回复进度")
    check(text["reason"] == "unavailable" and "id" not in text, text)
    pc(step, key, command)
    step("assistant-status", "error", mode="collect")


def prepare(step):
    setup(step)
    key, paths = submit_message(step, "codex", FILES, "请按顺序打包两份附件")
    command = [*SECOND, "run", "ZIP打包", *paths]
    route(step, START, True, 1)
    removed = observe(step, "remove", port=0, running=False)
    check(removed["reconciled"] == [dict(ok=True, table=True, wanted=3, added=0, removed=3)], removed)
    blocked(step, key, command, "removed", enabled=False)
    registration(step, True)

    failed = observe(step, "add", code=6, error="规则没有加上", rules=dict(missingTable=True),
                     port=0, running=False)
    check(failed["reconciled"] == [dict(ok=False, table=False, wanted=n, added=0, removed=0)
                                    for n in (6, 3)], failed)
    blocked(step, key, command, "rollback", enabled=False)
    opened = observe(step, "add", fault="start", running=False)
    check(opened["reconciled"] == [dict(ok=True, table=True, wanted=6, added=3, removed=0)], opened)
    observe(step, "pair", code=3, error=NO_FORWARDER, running=False)
    blocked(step, key, command, "not-started")
    return key, command


def restart_service(step, port=START):
    for action in ("stop", "start"):
        result = step("admin", admin=dict(argv=[action, COMM], payload=dict(observeLinks=True)))
        check(result["ok"], result)
        link = result["data"]["linkUpdate"]
        forwarder(link, port, action == "start")
        if action == "stop":
            check(link["active"] is None and link["trace"] == ["stop"], link)
        else:
            check(link["active"] and link["trace"][-3:] == ["start", "reconcile", "active"]
                  and link["reconciled"] == dict(ok=True, table=True, wanted=6, added=0, removed=0), link)


def pair_then_interrupt(step, key, command):
    # Reading a saved session must not simulate a successful service restart.
    forwarder(step("pair-status", id=COMM), START, False)
    observe(step, "pair", code=3, error=NO_FORWARDER, running=False)
    restart_service(step)
    failed = observe(step, "pair", code=6, error="配对凭据不对", fault="rejected")
    check(failed["trace"][-3:] == ["pair-status", "pair-delete", "pair-reload"], failed)
    blocked(step, key, command, "rejected")
    observe(step, "pair")
    route(step, START, True, 1)
    check(not step("runtime-status")["stations"], "仅恢复文字通道就触发了计算")
    repeated = observe(step, "add", fault="inactive", running=False)
    check(repeated["reconciled"] == [dict(ok=True, table=True, wanted=6, added=0, removed=0)], repeated)
    blocked(step, key, command, "inactive", paired=True)


def compute(step, key, command):
    blocked(step, key, command, "still-inactive", paired=True)
    forwarder(step("pair-status", id=COMM), START, False)
    restart_service(step)
    route(step, START, True, 1)
    item, = step("assistant-status", mode="collect")["items"]
    check(all(item[k] == v for k, v in key.items()) and item["can_compute"] and not item["has_result"], item)
    job = pc(step, key, command, "completed")
    trace = job["requests"]
    check(job["slot"] == 2 and job["task"] == "ZIP打包" and job["exit_code"] == 0
          and trace[:3] == ["put", "put", "run"] and trace[-1] == "get"
          and set(trace[3:-1]) <= {"wait"} and step.runs == 1, job)
    update = step("admin", admin=dict(argv=["set-port", WORK, str(MOVED)], payload=dict(observeLinks=True)))
    check(update["ok"] and update["data"]["port"] == MOVED, update)
    links = update["data"]["linkUpdate"]
    check(links["touched"] == [COMM] and links["reconciled"] ==
          dict(ok=True, table=True, wanted=6, added=3, removed=3), links)
    route(step, MOVED, False, 1)
    registration(step, True)
    step("assistant", "error", id=key["id"], assistant=dict(use_result=True))
    unavailable(step, "port-change", f"packed-{job['job']}.zip")
    return key, job, command


def finish(step, request):
    route(step, MOVED, False, 1)
    forwarder(step("pair-status", id=COMM), MOVED, True)
    step("dispatch-peek", "error")
    observe(step, "pair", port=MOVED)
    route(step, MOVED, True, 1)
    item, = step("assistant-status", mode="collect")["items"]
    check(all(item[k] == v for k, v in request[0].items()) and item["has_result"]
          and not item["can_compute"], "换端口后待领取结果丢失或回合归属错误")
    collect(step, request)


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="orcalink-", dir=root) as tmp:
        folder = Path(tmp)
        store = folder / "state"
        with station(binary, folder, store) as step:
            pending = prepare(step)
            count = step.count
        print("1. 撤销文字通道后文件授权仍在。首次开通缺表时回滚，转发未启动时拒绝配对和新消息。")
        with station(binary, folder, store) as step:
            pair_then_interrupt(step, *pending)
            count += step.count
        print("2. 重启通信区后配对重试成功。转发再次失效时，已有配对记录仍不能用于收发。")
        with supervised(binary, folder, store) as step:
            request = compute(step, *pending)
            count += step.count
        with station(binary, folder, store) as step:
            finish(step, request)
            count += step.count
        print("3. 二号站只打包一次。工作区换端口后重新配对，原私聊领回 ZIP，错领和重复领取均被拒绝。")
    return count, 4


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-orcalink-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
