"""Optional end-to-end check of the owner's web page with a local Chromium install.

No browser downloads. A temporary profile and station are created for this run.
The context rejects every page request outside the station's loopback origin.
"""

import argparse
from collections import Counter
import json
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from owner_http_smoke import ADDRESS, API, build, check, serve


class View:
    def __init__(self, ctx, url, base, expect):
        self.page = ctx.new_page()
        self.page.set_default_timeout(7500)
        self.errors = []
        self.base = url + base
        self.expect = expect
        self.paths = Counter()
        self.settings = []
        self.page.on("pageerror", lambda error: self.errors.append(str(error)))
        self.page.on("console", lambda message: self.errors.append(message.text)
                     if message.type == "error" else None)
        self.page.on("response", self.record)
        self.page.goto(self.base, wait_until="domcontentloaded")
        self.expect(self.el("statusTitle")).to_have_text("在线，等待任务")

    def el(self, name):
        return self.page.locator("#" + name)

    def record(self, response):
        if not response.url.startswith(self.base):
            self.errors.append("unexpected origin or platform")
            return
        path = response.url[len(self.base):]
        if response.status >= 400:
            self.errors.append((path, response.status))
        if path in API or path in ("demo/paired", "demo/reconnect"):
            self.paths[path] += 1
        if path == "api/settings":
            self.settings.append(response.request.post_data_json)

    def settled(self):
        self.page.locator("body:not(.saving)").wait_for()
        self.expect(self.el("fault")).to_be_hidden()
        check(not self.errors, self.errors)

    def click(self, name, dialog=None):
        self.el(name).click()
        if dialog is not None:
            self.el("yes" if dialog else "no").click()
        self.settled()

    def field(self, name, value, submit="Enter"):
        box = self.el(name)
        box.fill(str(value))
        box.press(submit)
        self.settled()

    def choose(self, group, label):
        self.el(group).get_by_role("radio", name=label, exact=True).click()
        self.settled()
        self.expect(self.el(group).get_by_role("radio", name=label, exact=True)).to_be_checked()

    def toggle(self, name):
        self.el(name).locator("xpath=..").click()
        self.settled()

    def text(self, name, fragment):
        self.expect(self.el(name)).to_contain_text(fragment)

    def value(self, name, value):
        self.expect(self.el(name)).to_have_value(str(value))

    def widths(self, *sizes):
        for w in sizes:
            self.page.set_viewport_size({"width": w, "height": 820})
            for box in ("html", "dialog[open]"):
                widths = self.page.locator(box).evaluate_all(
                    "(nodes) => nodes.map(el => [el.clientWidth, el.scrollWidth])")
                check(all(a + 1 >= b for a, b in widths), ("horizontal overflow", w, box, widths))

    def initial(self):
        self.expect(self.el("task")).to_be_checked()
        self.expect(self.el("script")).to_be_disabled()
        self.expect(self.el("native")).to_be_checked()
        self.expect(self.el("awake")).to_be_checked()
        self.expect(self.el("auto")).to_be_checked()
        self.text("effective", "2 项生效")
        self.text("usage", "用量未知")
        self.text("vmState", "已关机")
        for key, value in (("jobs", 4), ("cpu", 4), ("memory", 4), ("folder", 100)):
            self.value(key + "Limit", value)

    def preferences(self):
        self.click("pauseStation")
        self.text("statusTitle", "暂停")
        self.text("effective", "0 项生效")
        self.expect(self.el("task")).to_be_checked()
        self.click("pauseStation")
        self.text("effective", "2 项生效")
        self.toggle("awake")
        self.toggle("web")
        self.toggle("auto")
        self.click("checkUpdate")
        self.text("updateText", "自动更新已关闭")
        self.toggle("auto")
        self.click("checkUpdate")
        self.text("updateText", "1.6.8")
        self.expect(self.el("installUpdate")).to_be_hidden()
        self.click("dismissUpdate")
        self.field("jobsLimit", 7, "Escape")
        self.value("jobsLimit", 4)
        self.field("jobsLimit", 3)
        self.field("cpuLimit", 3)
        self.field("memoryLimit", 5.25)
        self.value("memoryLimit", 5.25)
        self.field("memoryLimit", 5.5)
        self.el("folderLimit").fill("145")
        # A refresh must preserve a manually entered but unsaved limit.
        with self.page.expect_response(self.base + "api/state"):
            self.el("folderLimit").focus()
        self.value("folderLimit", 145)
        self.click("folderCancel")
        self.value("folderLimit", 100)
        self.field("folderLimit", 125)
        self.page.reload()
        self.expect(self.el("cards")).to_be_visible()
        self.expect(self.el("awake")).not_to_be_checked()
        self.expect(self.el("web")).to_be_checked()
        self.value("jobsLimit", 3)
        self.value("cpuLimit", 3)
        self.value("memoryLimit", 5.5)
        self.value("folderLimit", 125)
        fields = {"tiers", "paused", "update_disabled", "max_jobs", "cpu_percent", "memory_mb", "folder_gb"}
        check(all(fields <= p.keys() and len(p.keys() - fields) <= 1 for p in self.settings), "settings fields")
        check(self.settings[-1]["cpu_percent"] == 38 and self.settings[-1]["memory_mb"] == 5632,
              "rounding or stale resources")
        check(any(p.get("allow_task_sleep") is True for p in self.settings) and
              any(p.get("vm_web_sharing") is True for p in self.settings), "switch polarity")

    def stale_poll(self):
        # Hold one actual GET. Its body is the pre-save state even when it
        # finishes after the POST. There is no synthetic application response.
        held = []
        address = self.base + "api/state"

        def pause(route):
            held.append((route, route.fetch()))

        self.page.route(address, pause, times=1)
        with self.page.expect_request(address):
            self.el("jobsLimit").focus()
        for _ in range(100):
            if held:
                break
            self.page.wait_for_timeout(25)
        check(len(held) == 1, "missing original poll")
        route, old = held.pop()
        self.field("jobsLimit", 7)
        with self.page.expect_response(address):
            route.fulfill(response=old)
        self.page.wait_for_function("() => document.readyState === 'complete'")
        self.value("jobsLimit", 7)
        self.field("jobsLimit", 4)

    def stale_disk(self, context):
        # Two tabs are looking at the same disposable disk. The second tab
        # must not be able to apply its old confirmation to a newer disk.
        other = context.new_page()
        other.set_default_timeout(7500)
        faults = []
        changes = []
        endpoint = self.base + "api/vm/clear"
        other.on("pageerror", lambda error: faults.append(str(error)))
        other.on("response", lambda r: changes.append(r.status) if r.url == endpoint else None)
        try:
            other.goto(self.base)
            for name in ("configure", "tabCare", "clear"):
                other.locator("#" + name).click()
            self.expect(other.locator("#confirm")).to_be_visible()
            self.page.bring_to_front()
            self.click("configure")
            self.click("tabCare")
            self.click("clear", True)
            self.click("configPower")
            self.text("configState", "运行中")
            self.click("configPower")
            self.text("configState", "已关机")
            self.click("closeConfig")
            other.bring_to_front()
            with other.expect_response(endpoint) as reply:
                other.locator("#yes").click()
            check(reply.value.status == 409 and "工作盘已变更" in reply.value.text(), "stale disk accepted")
            self.expect(other.locator("#toast")).to_contain_text("工作盘已变更")
            other.locator("body:not(.saving)").wait_for()
            check(changes == [409] and not faults, ("unexpected retries", changes, faults))
        finally:
            other.close()

    def power(self):
        self.click("powerVM")
        self.text("vmState", "运行中")
        self.click("pauseStation", False)
        self.text("statusTitle", "在线")
        self.click("native", False)
        self.expect(self.el("native")).to_be_checked()
        self.click("configure")
        self.value("guestLimit", 2.75)
        self.field("guestLimit", 3.125)
        self.value("guestLimit", 3.125)
        self.field("guestLimit", 3.123)
        self.value("guestLimit", 3.125)
        self.widths(320, 390, 520, 720, 1280)
        self.el("disk").fill("49")
        self.el("guestLimit").fill("3.25")
        with self.page.expect_response(self.base + "api/vm/config"):
            self.el("guestLimit").focus()
        self.value("disk", 49)
        self.value("guestLimit", 3.25)
        self.el("guestLimit").press("Escape")
        self.value("guestLimit", 3.125)
        self.field("disk", 44, "Escape")
        self.value("disk", 30)
        self.el("disk").fill("46")
        self.click("diskSave")
        self.choose("idle", "30 分钟")
        self.field("guestLimit", 3)
        self.text("configNote", "重启")
        self.el("tabPerformance").focus()
        self.page.keyboard.press("ArrowRight")
        self.expect(self.el("screen")).to_be_visible()
        self.choose("geometry", "1920 × 1080")
        self.choose("dpi", "150%")
        self.click("prepare", True)
        self.text("layerTitle", "已准备")
        self.click("restart", False)
        self.text("layerTitle", "已准备")
        self.click("restart", True)
        self.text("layerTitle", "已启用")
        self.expect(self.el("prepare")).to_be_hidden()
        self.click("tabTools")
        self.text("toolList", "go@1.26")
        self.text("toolList", "jq")
        self.el("toolList").get_by_role("button", name="移除 jq").click()
        self.click("yes")
        self.expect(self.el("toolList")).not_to_contain_text("jq")
        self.text("toolList", "go@1.26")
        self.click("tabCare")
        self.expect(self.el("clear")).to_be_disabled()
        self.click("closeConfig")
        self.field("memoryLimit", 3.5)
        self.text("vmState", "运行中")
        self.el("memoryLimit").fill("3")
        self.el("memoryLimit").press("Enter")
        self.click("no")
        self.value("memoryLimit", 3.5)
        self.el("memoryLimit").fill("3")
        self.el("memoryLimit").press("Enter")
        self.click("yes")
        self.text("vmState", "已关机")
        self.field("memoryLimit", 4)

    def maintenance(self):
        self.click("configure")
        self.value("disk", 46)
        self.expect(self.el("idle").get_by_role("radio", name="30 分钟", exact=True)).to_be_checked()
        self.click("tabCare")
        self.click("verify")
        self.text("verifyText", "通过")
        self.click("import", True)
        self.text("verifyText", "通过")
        self.click("reset", True)
        self.text("configState", "运行中")
        self.click("closeConfig")
        self.click("powerVM")
        self.text("vmState", "已关机")
        self.click("configure")
        self.click("tabCare")
        self.expect(self.el("clear")).to_be_enabled()
        self.click("clear", False)
        self.expect(self.el("clear")).to_be_enabled()
        self.click("clear", True)
        self.text("configState", "已关机")
        self.click("closeConfig")

    def connection(self):
        self.click("connection", False)
        self.text("statusTitle", "在线")
        self.click("connection", True)
        self.text("statusTitle", "断开")
        self.expect(self.el("task")).to_be_checked()
        self.click("connection")
        self.text("statusTitle", "暂未上线")
        self.text("reply", "重连")
        self.click("reply")
        self.text("statusTitle", "在线")
        self.click("pair", False)
        self.text("statusTitle", "在线")
        self.click("pair", True)
        self.text("statusTitle", "切换")
        self.text("reply", "配对")
        self.click("reply")
        self.text("statusTitle", "暂未上线")
        self.text("receiptText", "已配对")
        self.expect(self.el("reply")).to_be_hidden()
        self.expect(self.el("powerVM")).to_be_disabled()

    def apple(self):
        self.click("checkUpdate")
        self.expect(self.el("installUpdate")).to_be_enabled()
        self.click("installUpdate", True)
        self.text("installUpdate", "已提交安装")
        self.click("native")
        self.expect(self.el("sharing")).to_be_hidden()
        self.text("powerVM", "启用原生运行")
        self.click("powerVM")
        self.expect(self.el("sharing")).to_be_visible()
        self.click("configure")
        self.field("guestLimit", 3)
        self.click("tabDesktop")
        self.click("prepare", True)
        self.text("layerTitle", "已准备")
        self.click("configPower")
        self.text("configState", "运行中")
        self.click("closeConfig")
        self.click("desktop")
        self.text("prepare", "打开桌面")
        self.click("prepare")
        self.text("toast", "回执")
        self.click("closeConfig")
        self.click("powerVM")
        self.text("vmState", "已关机")


def exercise(binary, browser):
    from playwright.sync_api import sync_playwright, expect
    expect.set_options(timeout=7000)
    widths = (320, 360, 390, 412, 480, 520, 640, 660, 661, 720, 810, 960, 970, 1080, 1440, 1280)
    blocked = []
    with sync_playwright() as lib:
        client = lib.chromium.launch(executable_path=browser, headless=True,
                                     args=["--disable-background-networking", "--disable-sync", "--no-first-run"])
        try:
            with serve(binary, ["-offline-panel", "demo"]) as (_, port, _):
                url = f"http://{ADDRESS}:{port}/"
                ctx = client.new_context(viewport={"width": 1280, "height": 860}, locale="zh-CN",
                                         reduced_motion="reduce", service_workers="block")

                def route(request):
                    if request.request.url.startswith(url):
                        request.continue_()
                    else:
                        blocked.append(request.request.resource_type)
                        request.abort()

                try:
                    ctx.route("**/*", route)
                    panel = ctx.new_page()
                    panel.goto(url)
                    expect(panel.locator(".owner-links a")).to_have_count(2)
                    for platform in ("windows", "mac"):
                        link = panel.locator(f".owner-links a[href='/owner/{platform}/']")
                        expect(link).to_be_visible()
                        expect(link).to_have_attribute("rel", "noopener noreferrer")
                    panel.close()
                    win = View(ctx, url, "owner/windows/", expect)
                    win.initial()
                    win.widths(*widths)
                    win.stale_poll()
                    win.preferences()
                    win.power()
                    win.maintenance()
                    win.connection()
                    apple = View(ctx, url, "owner/mac/", expect)
                    apple.initial()
                    apple.apple()
                    apple.stale_disk(ctx)
                    win.page.bring_to_front()
                    win.page.reload()
                    win.text("statusTitle", "暂未上线")
                    win.value("cpuLimit", 3)
                    paths = set(win.paths) | set(apple.paths)
                    check(paths == API | {"demo/paired", "demo/reconnect"}, sorted(paths ^ API))
                    check(len(ctx.pages) == 2, "unexpected viewer popup")
                    check(not win.errors and not apple.errors and not blocked, (win.errors, apple.errors, blocked))
                    return dict(platforms=2, api=len(paths & API), demo=len(paths - API), widths=len(widths),
                                browser=client.version, outside_requests=len(blocked), errors=0,
                                held_poll=True, independent_drafts=True, stale_disk=409)
                finally:
                    ctx.close()
        finally:
            client.close()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", type=Path, required=True, help="path to a local Chromium browser")
    parser.add_argument("--station", type=Path, help="path to this project's offline station")
    args = parser.parse_args()
    for program in (args.browser, args.station):
        if program and (str(program).startswith(("//", "\\\\")) or not program.is_file()):
            parser.error("Please choose a local executable")
    with tempfile.TemporaryDirectory(prefix="owner-browser-") as root:
        browser = args.browser.resolve(strict=True)
        if args.station:
            binary = args.station.resolve(strict=True)
        else:
            binary = Path(root) / ("station.exe" if sys.platform == "win32" else "station")
            build(binary)
        print(json.dumps(exercise(binary, browser), sort_keys=True))


if __name__ == "__main__":
    main()
