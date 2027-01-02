"""Exercise offline Windows and macOS owner pages over child-only IPv4 loopback."""

import argparse
from collections import Counter
from contextlib import contextmanager
import http.client
import json
import os
from pathlib import Path
import re
import signal
import subprocess
import tempfile
import threading


ROOT = Path(__file__).resolve().parents[1]
ADDRESS = "127.0.0.1"
API = frozenset("""
    api/connection api/install-update api/pair api/settings api/state api/update/check
    api/vm/clear api/vm/config api/vm/import-package api/vm/prepare-desktop api/vm/reset-system
    api/vm/restart api/vm/start api/vm/stop api/vm/tools api/vm/tools/remove api/vm/verify api/vm/viewer
""".split())
ASSETS = {"": "text/html", "index.html": "text/html", "owner.css": "text/css", "owner.js": "text/javascript"}
TIERS = ["task", "native"]
TOOLS = [("apt", "jq"), ("fixed", "go@1.26")]
CSP = {"default-src 'none'", "script-src 'self'", "style-src 'self'", "connect-src 'self'",
       "frame-ancestors 'none'", "base-uri 'none'", "form-action 'none'"}


def check(condition, detail):
    if not condition:
        raise RuntimeError(detail)


def build(binary):
    env = dict(os.environ, GOENV="off", GOWORK="off", GOFLAGS="-buildvcs=false -trimpath -mod=readonly",
               GOTOOLCHAIN="local", GOPROXY="off", GONOPROXY="none", GOVCS="*:off", GOSUMDB="off",
               GOTELEMETRY="off", CGO_ENABLED="0")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    subprocess.run(["go", "build", "-o", binary, "./cmd/station"], cwd=ROOT, env=env, check=True)


@contextmanager
def serve(binary, args):
    # Do not inherit account, proxy or configuration variables. Use the same
    # disposable location for the process cwd, its home and all temporary disks.
    with tempfile.TemporaryDirectory(prefix="owner-http-") as tmp:
        root = Path(tmp).resolve()
        env = {k: os.environ[k] for k in ("SystemRoot", "WINDIR") if k in os.environ}
        for k in ("TEMP", "TMP", "TMPDIR", "HOME", "USERPROFILE", "APPDATA", "LOCALAPPDATA",
                  "XDG_CONFIG_HOME", "XDG_CACHE_HOME", "XDG_DATA_HOME"):
            env[k] = str(root)
        env.update(NO_PROXY="*", TZ="UTC")
        flags = subprocess.CREATE_NEW_PROCESS_GROUP if os.name == "nt" else 0
        with subprocess.Popen([binary, *args], cwd=root, env=env, stdin=subprocess.DEVNULL,
                              stdout=subprocess.PIPE, stderr=subprocess.PIPE, creationflags=flags) as proc:
            guard = threading.Timer(20, proc.kill)
            guard.start()
            try:
                line = proc.stdout.readline(96)
                guard.cancel()
                match = re.fullmatch(rb"http://127\.0\.0\.1:([1-9][0-9]{0,4})/\r?\n", line)
                check(match and 1024 <= int(match[1]) <= 65535, "进程未给出有效的本机临时地址")
                yield proc, int(match[1]), root
                check(proc.poll() is None, "测试期间会话异常退出")
            finally:
                guard.cancel()
                guard.join()
                try:
                    if proc.poll() is None:
                        # CTRL_BREAK only targets our newly created child process group.
                        proc.send_signal(signal.CTRL_BREAK_EVENT if os.name == "nt" else signal.SIGTERM)
                    extra, errors = proc.communicate(timeout=15)
                finally:
                    if proc.poll() is None:
                        proc.kill()
                        proc.wait()
            check(proc.returncode == 0 and not errors and not extra, "会话未正常关闭")
            # Inspect before TemporaryDirectory can clean up for the program.
            check(not any(root.iterdir()), "进程退出后仍有临时数据")


def disks(root):
    return {p.name for p in root.iterdir() if p.name.startswith("wscompute-panel-") and p.is_dir()}


class Page:
    def __init__(self, proc, port, base, platform):
        self.proc, self.port, self.base, self.platform = proc, port, base, platform
        self.codes, self.requests = Counter(), Counter()
        self.paths, self.succeeded = set(), set()

    def call(self, path, body=None, code=200, *, omit_marker=False, media="application/json; charset=utf-8"):
        check(path in API or path in ASSETS or path in ("demo/paired", "demo/reconnect"), "未知测试路径")
        check(self.proc.poll() is None, "子进程已退出")
        method = "GET" if body is None else "POST"
        headers = {}
        data = None
        if body is not None:
            headers.update({"Origin": f"http://{ADDRESS}:{self.port}", "Content-Type": media})
            if not omit_marker:
                headers["X-Study-Owner"] = "1"
            # The method, marker and media checks finish before the handler
            # reads a body. Do not race its early response with a second send.
            data = b"" if body == b"" else json.dumps(body, ensure_ascii=False).encode("utf-8")
        # HTTPConnection talks directly to a numeric address. It has no
        # proxy discovery, redirect processing, cookie jar or URL handoff.
        client = http.client.HTTPConnection(ADDRESS, self.port, timeout=10)
        try:
            client.request(method, self.base + path, body=data, headers=headers)
            response = client.getresponse()
            status, head = response.status, response.headers
            raw = response.read()
        finally:
            client.close()
        where = f"{self.platform} {method} {self.base}{path}"
        check(status == code and "Location" not in head, f"{where} 返回 {status}，预期 {code}")
        policy = head.get("Content-Security-Policy", "")
        check(head.get("Cache-Control") == "no-store" and head.get("X-Frame-Options") == "DENY"
              and head.get("Referrer-Policy") == "no-referrer" and head.get("X-Content-Type-Options") == "nosniff"
              and CSP <= {part.strip() for part in policy.split(";")} and "unsafe-" not in policy
              and "Access-Control-Allow-Origin" not in head, where)
        if status == 405:
            check(head.get("Allow") == ("GET" if path == "api/state" else "POST"), where)
        self.codes[status] += 1
        self.requests["api" if path in API else "assets" if path in ASSETS else "demo"] += 1
        if path in API:
            self.paths.add(path)
            if status in (200, 204):
                self.succeeded.add(path)
        media = head.get("Content-Type")
        if status == 204:
            check(not raw and not media, where)
        elif status != 200:
            check(400 <= status < 500 and media == "text/plain; charset=utf-8" and raw.decode("utf-8").strip(), where)
        elif path in ASSETS:
            check(media == ASSETS[path] + "; charset=utf-8", where)
        else:
            check(media == "application/json", where)
            doc = json.loads(raw)
            check(isinstance(doc, dict) and not {"body", "headers", "nonce", "epoch"}.intersection(doc), where)
            if "settings" in doc or path == "api/state":
                check(b'"disk_token"' not in raw and doc["platform"] == self.platform
                      and doc["version"] == "1.6.7" and doc["can_switch"] is True, where)
            return doc

    def initial(self):
        state = self.call("api/state")
        check(state["vm_state"] == "off" and state["vm_desktop"] == "missing"
              and state["status"]["online"] and state["status"]["paired"]
              and state["status"]["effective"] == TIERS and state["settings"]["max_jobs"] == 4
              and "update_ready" not in state and "pair" not in state, "初始状态不符")
        cfg = self.call("api/vm/config")
        check(cfg["state"] == "off" and cfg["memory_mb"] == 2048 and cfg["can_clear"]
              and cfg["has_disk"] and cfg["disk_token"], "初始配置不符")
        return cfg["disk_token"]

    def tools(self, expected):
        rows = self.call("api/vm/tools")["tools"]
        check(sorted((t["kind"], t["name"]) for t in rows) == expected, "临时工具记录不符")


def check_inputs(page):
    # All of these must fail at the HTTP boundary, before opening a disk.
    call = page.call
    for name in ASSETS:
        call(name)
    call("api/state", b"", 405)
    call("api/vm/start", code=405)
    call("api/vm/start", b"", 403, omit_marker=True)
    call("api/vm/start", b"", 415, media="text/plain")
    call("api/pair", {"apply": "yes"}, 400)
    call("api/vm/import-package", {"name": "qa-guest.zip"}, 400)
    call("demo/reconnect", {"allowed": ["task"]}, 400)


def check_events(page):
    call = page.call
    call("demo/reconnect", {}, 409)
    call("demo/paired", {}, 409)
    offline = call("api/connection", {"disconnected": True})
    check(not offline["status"]["online"], "断开后仍在线")
    call("demo/reconnect", {}, 409)
    call("api/connection", {"disconnected": False})
    call("api/vm/start", {}, 409)
    status = call("demo/reconnect", {})["status"]
    check(status["online"] and status["effective"] == TIERS, "重连权限不符")
    call("demo/reconnect", {}, 409)

    preview = call("api/pair", {"apply": False})
    sample = dict(pairId="qa-owner", zone="qa_demo", forever=True, label="演示隔离区",
                  expires="9999-12-31T23:59:59Z")
    check(sample.items() <= preview.items(), "固定配对样例不符")
    call("demo/paired", {}, 409)
    call("api/pair", {"apply": True})
    call("api/pair", {"apply": True}, 409)
    check(call("api/state")["pair"]["pending"], "配对申请未进入待确认状态")
    call("api/connection", {"disconnected": True})
    # The HTTP event was handled, but its business result must be a rejection.
    stale = call("demo/paired", {})["pair"]
    check(stale["code"] == "stale" and stale["ok"] is False, "过期配对结果被接受")
    call("api/connection", {"disconnected": False})
    call("api/pair", {"apply": True})
    home = call("demo/paired", {})
    check(home["pair"]["ok"] and home["label"] == sample["label"]
          and not home["status"]["online"] and home["status"]["effective"] == [],
          "配对完成后不应自动在线或获权")
    call("demo/paired", {}, 409)
    call("demo/reconnect", {}, 409)
    call("api/vm/start", {}, 409)


def exercise_page(page, root, token, peer=None):
    call = page.call
    mac = page.platform == "darwin"
    call("api/vm/tools", code=409)
    call("api/vm/viewer", {}, 409)
    settings = dict(tiers=TIERS, paused=False, update_disabled=False, max_jobs=3 if mac else 2,
                    cpu_percent=50, memory_mb=4096, folder_gb=100)
    task = call("api/settings", dict(settings, tiers=["task"]))
    check(task["status"]["effective"] == ["task"], "未切换为仅任务")
    call("api/vm/start", {}, 409)
    call("api/settings", settings)
    call("api/settings", {"paused": True}, 400)
    saved = call("api/state")
    # Settings.UpdateDisabled is omitted when false.
    persisted = {"update_disabled": False, **saved["settings"]}
    check(settings.items() <= persisted.items() and saved["status"]["effective"] == TIERS,
          "设置未保存或无效参数改变了设置")
    update = {"version": "1.6.8"}
    if mac:
        call("api/install-update", update, 409)
    check(call("api/update/check", {})["ok"] and call("api/state")["update_ready"] == update["version"],
          "更新检查状态不符")
    call("api/install-update", update, 204 if mac else 404)
    check(call("api/vm/verify", {"local_only": True})["ok"], "初始组件校验失败")
    check(call("api/vm/import-package", {})["ok"], "内置虚拟机样例导入失败")
    check(call("api/vm/verify", {"local_only": True})["ok"], "导入后组件校验失败")
    check(call("api/vm/start", {})["vm_state"] == "running", "未开机")
    page.tools(TOOLS)
    call("api/vm/tools/remove", {"kind": "apt", "name": "jq"})
    page.tools(TOOLS[1:])
    if peer:
        peer.initial()  # Windows is running, the macOS page must still be off.
    call("api/vm/prepare-desktop", {})
    cfg = call("api/vm/config", {"memory_mb": 3072})
    check(cfg["memory_mb"] == 3072 and cfg["running_memory_mb"] == 2048, "运行中配置未区分已保存和在用内存")
    call("api/vm/config", {"memory_mb": 1}, 400)
    call("api/vm/restart", {"confirm": True})
    home = call("api/state")
    check(home["vm_desktop"] == "attached" and home["vm_memory_mb"] == 3072, "重启未应用配置")
    check(call("api/vm/viewer", {})["url"].startswith("about:blank#"), "显示目标应为空白页")
    call("api/vm/viewer", {}, 409)
    check(call("api/vm/stop", {"confirm": True})["vm_state"] == "off", "未关机")

    before = disks(root)
    old = {"confirm": True, "disk_token": token}
    call("api/vm/reset-system", old)
    check(call("api/state")["vm_state"] == "running", "重置后未开机")
    page.tools(TOOLS[1:])  # A reset preserves the sample data disk.
    call("api/vm/stop", {"confirm": True})
    fresh = {"confirm": True, "disk_token": call("api/vm/config")["disk_token"]}
    check(fresh != old and disks(root) == before, "重置未更新确认值或改变了数据盘")
    call("api/vm/clear", old, 409)
    cleared = call("api/vm/clear", fresh)
    check(not cleared["has_disk"] and "disk_token" not in cleared, "清空后仍呈现旧盘")
    call("api/vm/clear", fresh, 409)
    after = disks(root)
    check(len(before - after) == len(after - before) == 1, "清空应只替换当前临时盘")
    call("api/vm/start", {})
    page.tools([])
    call("api/vm/stop", {"confirm": True})
    check_events(page)
    check(page.paths == API and page.succeeded == (API if mac else API - {"api/install-update"}),
          "原始请求路径覆盖不完整")


def exercise(binary):
    launches = [
        (("-offline-owner",), [("/", "windows")]),
        (("-offline-owner", "mac"), [("/", "darwin")]),
        (("-offline-panel", "demo"), [("/owner/windows/", "windows"), ("/owner/mac/", "darwin")]),
    ]
    codes, categories = Counter(), Counter()
    requests = {}
    for args, routes in launches:
        with serve(binary, args) as (proc, port, root):
            pages = [Page(proc, port, *route) for route in routes]
            for page in pages:
                check_inputs(page)
            check(not any(root.iterdir()), "静态页面或已拒绝的请求创建了数据")
            tokens = []
            for page in pages:
                tokens.append(page.initial())
                check(len(disks(root)) == len(tokens) == len(set(tokens)), "各页面未独立创建临时盘")
            if len(pages) == 2:
                win, mac = pages
                mac.call("api/vm/clear", {"confirm": True, "disk_token": tokens[0]}, 409)
                exercise_page(win, root, tokens[0], peer=mac)
                check(mac.initial() == tokens[1], "Windows 操作影响了 macOS")
                finished = win.call("api/state")
                exercise_page(mac, root, tokens[1])
                check(win.call("api/state") == finished, "macOS 操作影响了 Windows")
            else:
                exercise_page(pages[0], root, tokens[0])
            check(len(disks(root)) == len(routes), "退出前临时盘数不符")
            for page in pages:
                codes.update(page.codes)
                categories.update(page.requests)
                name = " ".join(args) + " " + page.base
                requests[name] = sum(page.codes.values())
    return dict(ok=True, processes=len(launches), cleaned=len(launches), pages=len(requests),
                original_paths=len(API), requests=sum(codes.values()), per_page=requests, by_kind=dict(categories),
                http=dict(sorted(codes.items())), expected_4xx=sum(n for status, n in codes.items() if status >= 400))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--station", type=Path, help="本项目已编译的本机 station 可执行文件，省略时禁网构建")
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()
    if args.station:
        if str(args.station).startswith(("//", "\\\\")) or not args.station.is_file():
            parser.error("--station 应指向本地已编译的 station")
        result = exercise(args.station.resolve(strict=True))
    else:
        with tempfile.TemporaryDirectory(prefix="owner-build-") as tmp:
            binary = Path(tmp).resolve() / ("station.exe" if os.name == "nt" else "station")
            build(binary)
            result = exercise(binary)
    if args.json:
        print(json.dumps(result, ensure_ascii=False))
    else:
        print("通过：{processes} 个本机进程，{pages} 个页面会话，各覆盖 {original_paths} 条原请求路径，"
              "共 {requests} 次请求（含 {expected_4xx} 次预期 4xx），退出后临时目录均为空。".format(**result))


if __name__ == "__main__":
    main()
