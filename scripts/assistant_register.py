"""Connect a desktop pairing receipt to a single-slot link and a private chat job."""

import base64
from contextlib import contextmanager
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import threading

sys.dont_write_bytecode = True
from assistant_components import admin
from assistant_filelink import collect
from assistant_pc import pc, submit_message
from assistant_policy import compute
from assistant_tables import setup
from bootstrap import check
from chunks import station
from demo import build
from native_targets import FILES
from reattach import supervised


@contextmanager
def desktop(binary, folder):
    env = dict(os.environ, TEMP=str(folder), TMP=str(folder), TMPDIR=str(folder))
    with subprocess.Popen([binary, "-offline-ui"], cwd=folder, env=env,
                          stdin=subprocess.PIPE, stdout=subprocess.PIPE) as proc:
        timer = threading.Timer(120, proc.kill)
        timer.start()

        def call(path, status=200, method="FIXTURE", **fields):
            call.count += 1
            event = json.dumps(dict(path=path, method=method, **fields))
            proc.stdin.write(event.encode("ascii") + b"\n")
            proc.stdin.flush()
            raw = proc.stdout.readline()
            check(raw, f"电脑端未响应 {path}")
            reply = json.loads(raw)
            check(reply["status"] == status, (path, reply))
            return reply["body"]

        call.count = 0
        try:
            yield call
        finally:
            try:
                proc.stdin.close()
                proc.wait()
            finally:
                timer.cancel()
        check(proc.returncode == 0, f"电脑进程退出码 {proc.returncode}")


def offer(step):
    out = compute(step, "pair-file", host="station.example", slot=3, days=7, stationDays=30, label="设计机")
    check(out["offline"] and out["slot"] == 3 and out["user"] == "ws01c" and "pairFile" not in out, out)
    return out


def register(call, step, package, device, used=False):
    # Feed the synthetic offer through the same preview and apply actions as a local .lcs sample.
    tag = "qa-" + package["pairId"]
    data = dict(fixture="offline-v1", pairId=tag, zone=package["user"], expires=package["expires"], label="设计机")
    encoded = base64.b64encode(json.dumps(data).encode()).decode()
    for apply in ("", "&apply=1"):
        preview = call("/api/pair?name=sample.lcs" + apply, method="POST", binary=encoded)
        check(preview["pairId"] == tag and preview["zone"] == package["user"], preview)
    request = call("pair.request", sample=device)
    check(request["pairId"] == package["pairId"] and request["pub"] == device, request)
    if not used:
        rejected = compute(step, "register-key", **dict(request, pub="qa-offer"))
        check(rejected["code"] == "invalid" and not rejected["paired"], rejected)
    response = compute(step, "register-key", **request)
    reply = response["result"]
    check(response["handled"] and response["paired"] == reply["ok"] == (not used)
          and reply["nonce"] == request["nonce"], response)
    if used:
        check(reply["code"] == response["code"] == "used", reply)
    else:
        check(reply["fingerprint"] == response["fingerprint"], reply)
        call("pair.result", 409, body=dict(reply, nonce="late"))
        call("pair.result", 409, body=dict(reply, fingerprint="other"))
        call("pair.complete", 409, body=dict(pairId=tag, ok=True))
        check(call("/api/state", method="GET")["pair"]["pending"], "错误回执结束了登记")
    applied = call("pair.result", body=reply)
    check(applied["pairId"] == tag and applied["ok"] == (not used), applied)
    call("pair.result", 409, body=reply)
    if used:
        check(applied["code"] == "used", applied)
    else:
        check(applied["user"] == package["user"] and call("/api/state", method="GET")["label"] == "设计机", applied)
        repeated = compute(step, "register-key", **request)
        check(not repeated["paired"] and repeated["code"] == "used", repeated)


def verify(step, online, waiting=False):
    one, two, three = admin(step, "compute", "status", "ws01")["stations"]
    check(one["online"] and two["online"] and three["paired"] and three["online"] == online
          and three["waiting"] == waiting and three["label"] == "设计机" and three["expires"], (one, two, three))


def link(step, package, stale=False):
    row = step("station-link", "error" if stale else "station-link", id="ws01", slot=3,
               mode="online", pairId=package["pairId"])
    if not stale:
        check(row["online"] and row["slot"] == 3, row)


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="register-", dir=root) as tmp:
        folder = Path(tmp)
        store = folder / "state"
        with desktop(binary, folder) as call:
            with station(binary, folder, store) as step:
                setup(step)
                stale, current = offer(step), offer(step)
                register(call, step, stale, "qa-device-1", used=True)
                register(call, step, current, "qa-device-2")
                verify(step, False)
                link(step, current)
                replacement = offer(step)
                verify(step, True, waiting=True)
                count = step.count
            print("1. 电脑端核对三号站登记结果。旧申请和不匹配的回执被拒，发起换机时原电脑仍在线。")
            with supervised(binary, folder, store) as step:
                verify(step, True, waiting=True)
                register(call, step, replacement, "qa-device-3")
                link(step, current, stale=True)
                verify(step, False)
                key, paths = submit_message(step, "codex", FILES, "请在三号设计机打包附件")
                argv = ["pc", "--站", "3", "run", "ZIP打包", *paths, "--bg"]
                pc(step, key, argv)
                link(step, replacement)
                verify(step, True)
                job = pc(step, key, argv, "submitted")
                check(job["slot"] == 3 and job["requests"] == ["put", "put", "run"], job)
                restarted = step("restart-workspace", "restarted")
                check(restarted["jobs"] == restarted["stations"] == step.runs == 1, restarted)
                link(step, current, stale=True)
                result = pc(step, key, ["pc", "wait", job["job"]], "completed")
                check(result["slot"] == 3 and result["requests"] == ["wait", "get"] and step.runs == 1, result)
                count += step.count + call.count
            print("2. 新电脑登记后先保持离线。拒绝旧电脑上线，现用电脑上线后打包一次，工作区重启后取回。")
        with station(binary, folder, store) as step:
            verify(step, True)
            link(step, current, stale=True)
            collect(step, (key, result, argv))
            count += step.count
        print("3. 关闭电脑端模拟进程，三区冷启动后原私聊核验 ZIP。其他人无法领取或代确认。")
    return count, 4


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-register-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
