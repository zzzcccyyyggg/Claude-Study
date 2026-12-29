"""Replay incomplete starts and stops across real restarts of a local station."""

import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from bootstrap import check
from chunks import station
from demo import build


def exercise(binary, root):
    state = root / "session"
    counts = []

    def admin(*args, code=0, **payload):
        request = dict(argv=list(args))
        if payload:
            request["payload"] = payload
        result = step("admin", admin=request)
        check(result["ok"] == (code == 0) and (not code or result["code"] == code), result)
        if code:
            check(bool(result.get("changed")) == (code == 6), result)
            return result
        return result["data"]

    def panel(unit, action="", status=200):
        method = "POST" if action else "GET"
        path = "/api/workspaces/" + unit + ("/" + action if action else "")
        result = step("panel-api", api=dict(method=method, path=path))
        check(result["status"] == status and result["ok"] == (status == 200), result)
        return result.get("data") if status == 200 else result

    def health(unit, stored, derived, live, failed=None):
        view = admin("status", unit)
        check((view["state"], view["derivedState"], view["serviceLive"], view["failedStep"])
              == (stored, derived, live, failed), view)
        display = panel(unit)
        for key in ("state", "derivedState", "serviceLive", "failedStep", "lifecycle"):
            check(view[key] == display[key], (key, display))
        return view["lifecycle"]

    def capacity(work, comm, memory):
        v = admin("host-status")["capacity"]
        check((v["running"], v["sharedRunning"], v["memCommittedMB"]) == (work, comm, memory), v)

    with station(binary, root, state) as step:
        health("ws01", "running", "running", True)
        other = admin("allocate", memoryMB=12800)["id"]
        admin("provision", other)
        panel("ws01", "stop")
        capacity(0, 1, 0)
        admin("start", "ws01", code=3, firewallFailed=True)
        health("ws01", "stopped", "stopped", False)
        err = admin("start", "ws01", code=6, failAt="desktop")
        check(err["step"] == "桌面服务", err)
        failed = health("ws01", "failed", "failed", True, "桌面服务")
        check(failed["forward"] and not failed["desktop"] and failed["trace"][-1] == "desktop", failed)
        capacity(1, 1, 3072)
        check(panel(other, "start", 409)["code"] == "NO_RESOURCE", "残留主服务未占用内存")
        counts.append(step.count)
    print("1. 准入失败保留原状态。桌面启动失败后，主服务仍占用 3072 MiB。")

    with station(binary, root, state) as step:
        check(health("ws01", "failed", "failed", True, "桌面服务") == failed, "重启丢失失败现场")
        admin("start", "ws01", code=2, failAt="invalid")
        panel("ws01", "start")
        good = health("ws01", "running", "running", True)
        check(good["desktopOK"] and good["enabled"], good)
        capacity(1, 1, 3072)
        admin("stop", "ws01", code=6, failAt="service")
        partial = health("ws01", "failed", "failed", True, "停止服务")
        check(not partial["forward"] and not partial["desktop"] and partial["network"], partial)
        admin("start", other, code=4)
        counts.append(step.count)
    print("2. 重启后恢复同一现场，重试不重复占位。停止中断后，已停止的组件保持关闭。")

    with station(binary, root, state) as step:
        check(health("ws01", "failed", "failed", True, "停止服务") == partial, "停止记录丢失")
        admin("stop", "ws01", code=6, failAt="disable")
        stopped = health("ws01", "failed", "stopped", False, "停用单元")
        check(stopped["enabled"] and stopped["network"], stopped)
        capacity(0, 1, 0)
        admin("start", other)
        capacity(1, 1, 12800)
        admin("stop", other)
        admin("stop", "ws01", failAt="browser", exitCode=5)
        health("ws01", "stopped", "stopped", False)
        admin("start", "ws01", code=6, browserReady=True, failAt="enable")
        health("ws01", "failed", "running", True, "启用单元")
        counts.append(step.count)
    print("3. 停用阶段失败时，主服务已停，容量可复用。启用阶段失败时，服务可以已在运行。")

    with station(binary, root, state) as step:
        health("ws01", "failed", "running", True, "启用单元")
        admin("start", "ws01")
        panel("ws02", "stop")
        admin("start", "ws02", code=6, controlChanged=True, failAt="reload")
        health("ws02", "failed", "stopped", False, "重载 systemd")
        capacity(1, 0, 3072)
        admin("start", "ws02", controlChanged=True)
        ready = health("ws02", "running", "running", True)
        check(ready["trace"][:2] == ["control", "reload"], ready)
        capacity(1, 1, 3072)
        route = step("status")
        check(route["linked"] and route["files"] and not route["pending"], route)
        counts.append(step.count)
    print("4. 通讯区重载失败不挤占工作区名额，重试后恢复原配属。")
    return counts


def main():
    with tempfile.TemporaryDirectory(prefix="offline-lifecycle-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        counts = exercise(binary, root)
    print(f"已通过 {sum(counts)} 次离线交互和 {len(counts)-1} 次进程重启，临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf8")
    main()
