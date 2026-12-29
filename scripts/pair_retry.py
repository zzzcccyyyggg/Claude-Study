"""Exercise automatic conversation pairing on the synthetic offline station."""
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from bootstrap import check
from chunks import station
from demo import build


def exercise(binary, root):
    store = root / "session"
    counts = []

    def panel(path, body, status=200, **fields):
        r = step("panel-api", api=dict(method="POST", path="/api/workspaces"+path, body=body), **fields)
        check(r["status"] == status and r["ok"] == (status < 300), r)
        return r

    def observe(**values):
        view = step("pair-status", id="ws02")
        check(all(view[k] == v for k, v in values.items()), (view, values))

    def advance(seconds):
        step("advance", "flushed", seconds=seconds)

    def replace(*results, auto=True, old="演示通讯"):
        panel("/ws02/destroy", dict(name=old, deleteHome=True))
        args = dict(pair=dict(results=list(results))) if results else {}
        data = panel("", dict(name="演示通讯", role="comm", target="ws01", orcalink=auto), 202, **args)["data"]
        check(data["state"] == "running" and data["id"] == "ws02" and not data["xfer"]["enabled"], data)

    with station(binary, root, store) as step:
        replace("retry", "retry", "ok", old="通讯区 1")
        observe(create_attempts=1, retry_ms=10000, busy=True, paired=False)
        blocked = panel("/ws02/stop", {}, 409)
        check(blocked["code"] == "BUSY" and blocked["completed"] == 0, blocked)
        advance(9)
        observe(create_attempts=1, retry_ms=1000)
        advance(11)
        observe(create_attempts=3, paired=True, busy=False)
        status = step("status")
        check(status["linked"] and not status["files"], status)
        replace("retry", "ok")
        observe(busy=True, paired=False)
        counts.append(step.count)
    print("1. 创建后第 3 次尝试成功。文件通道保持关闭。再次创建时在重试中退出。")

    with station(binary, root, store) as step:
        observe(enabled=True, paired=False, busy=False, scan_ms=60000)
        advance(59)
        observe(paired=False, heal_attempts=0)
        advance(1)
        observe(paired=True, heal_attempts=1)
        replace("stopped")
        step("pair-fixture", id="ws02", pair=dict(busy_seconds=61, results=["retry", "ok"]))
        advance(60)
        observe(heal_attempts=0)
        advance(60)
        observe(heal_attempts=1, cooldown_ms=300000, paired=False)
        advance(299)
        observe(heal_attempts=1, cooldown_ms=1000)
        advance(1)
        observe(heal_attempts=2, paired=True)
        counts.append(step.count)
    print("2. 重启后按分钟补配。忙碌时跳过，失败后等满 5 分钟再试。")

    with station(binary, root, store) as step:
        status = step("status")
        check(status["linked"] and not status["files"], status)
        replace("retry", "ok")
        step("unlink", "unlinked")
        advance(600)
        observe(enabled=False, paired=False, busy=False)
        replace(auto=False)
        advance(600)
        observe(enabled=False, paired=False, create_attempts=0, heal_attempts=0)
        counts.append(step.count)
    with station(binary, root, store) as step:
        status = step("status")
        check(not status["linked"] and not status["files"], status)
        observe(enabled=False, paired=False, busy=False)
        counts.append(step.count)
    print("3. 撤权后没有再次开通。复用同一编号并关闭自动配对，重启后仍未授权。")
    return counts


def main():
    with tempfile.TemporaryDirectory(prefix="offline-pair-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        counts = exercise(binary, root)
        print(f"通过 {sum(counts)} 次交互，共 {len(counts)} 个独立进程。")


if __name__ == "__main__":
    main()
