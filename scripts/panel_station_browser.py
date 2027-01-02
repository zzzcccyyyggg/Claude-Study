"""Exercise two real tabs on a disposable, loopback-only offline panel."""
from __future__ import annotations

import argparse
from collections import Counter
import json
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))

from owner_http_smoke import ADDRESS, build, check, serve


def exercise(binary, browser):
    from playwright.sync_api import expect, sync_playwright

    widths = (320, 360, 390, 412, 520, 610, 768, 1024, 1280)
    posts, blocked, errors, stale = [], [], [], []
    calls = Counter()
    expect.set_options(timeout=7000)
    with sync_playwright() as lib:
        client = lib.chromium.launch(executable_path=browser, headless=True,
                                     args=["--disable-background-networking", "--disable-sync", "--no-first-run"])
        try:
            with serve(binary, ["-offline-panel", "demo"]) as (_, port, _):
                url = f"http://{ADDRESS}:{port}/"
                ctx = client.new_context(locale="zh-CN", reduced_motion="reduce",
                                         viewport={"width": 1280, "height": 860}, service_workers="block")
                ctx.set_default_timeout(8000)

                def limit(route):
                    if route.request.url.startswith(url):
                        return route.continue_()
                    blocked.append(route.request.resource_type)
                    route.abort()

                def record(res):
                    path = res.url[len(url):]
                    req = res.request
                    if res.status >= 400:
                        if res.status == 409 and "/stations/" in path:
                            stale.append(path)
                        else:
                            errors.append((path, res.status))
                    if req.method != "POST":
                        return
                    if "/stations/" in path or path == "lab/event" and req.post_data_json.get("slot"):
                        headers = req.headers
                        if not headers.get("x-local-station-edit") or not headers.get("x-local-station-activity"):
                            errors.append("unguarded station write")
                        body = req.post_data_json
                        if "edit" in body or "activity" in body:
                            errors.append("unexpected metadata")
                        posts.append((path, res.status, body))
                        calls[path.split("/")[-1]] += 1

                def tab():
                    page = ctx.new_page()
                    page.on("pageerror", lambda exc: errors.append(str(exc)))
                    page.on("response", record)
                    page.goto(url)
                    expect(card(page)).to_be_visible()
                    return page

                def card(page):
                    return page.locator("article").filter(has_text="ws01 · 工作区")

                def button(box, label):
                    return box.get_by_role("button", name=label, exact=True)

                def click(page, label):
                    button(page.locator("#dialog"), label).click()

                def launch(page):
                    button(card(page), "本地算力站").click()
                    expect(page.locator("#dlgtitle")).to_have_text("本地算力站")

                def show(page, slot=2):
                    launch(page)
                    click(page, f"{slot} 号电脑设置")
                    expect(page.locator("#dlgtitle")).to_have_text(f"{slot} 号站 · 电脑设置")
                    expect(page.locator(".station-choices")).to_be_visible()

                def read(slot=2):
                    path = f"api/workspaces/ws01/stations/{slot}/state"
                    response = ctx.request.get(url + path, headers={"X-Local-Panel": "1"})
                    check(response.ok and response.headers.get("x-local-station-edit"), "station read")
                    return response.json()

                def complete(page, label):
                    click(page, label)
                    expect(page.locator("#dialog")).not_to_be_visible()
                    expect(page.locator("#notice")).to_be_visible()

                def check_stale(page):
                    expect(page.locator("#content [role=alert]")).to_contain_text("重新读取")
                    expect(button(page, "保存电脑设置")).to_be_disabled()

                def check_widths(page):
                    for width in widths:
                        page.set_viewport_size({"width": width, "height": 750})
                        check(page.locator("dialog").evaluate(
                            "(d) => d.scrollWidth<=d.clientWidth+1 && document.documentElement.scrollWidth<=innerWidth+1"
                        ), f"drawer was wider than {width}")
                    page.set_viewport_size({"width": 1280, "height": 860})

                try:
                    ctx.route("**/*", limit)
                    a, b = tab(), tab()
                    initial, peer = read(), read(1)
                    show(a)
                    show(b)
                    check_widths(a)
                    expect(a.locator(".station-choices")).to_contain_text("暂时没有")
                    cpu = a.locator('input[name="cpu_percent"]')
                    expect(cpu).to_have_value(str(initial["settings"]["cpu_percent"]))
                    cpu.fill("71")
                    expect(button(a, "暂停接单")).to_be_disabled()
                    expect(button(a, "暂时离线")).to_be_disabled()
                    click(a, "放弃修改并重新读取")
                    expect(cpu).to_have_value(str(initial["settings"]["cpu_percent"]))
                    click(a, "暂停接单")
                    expect(a.locator("#dlgtitle")).to_have_text("暂停接单？")
                    click(a, "返回设置")
                    check(not posts and read() == initial, "discard or cancel wrote a setting")
                    cpu.fill("71")
                    a.get_by_label("关闭自动更新").check()
                    complete(a, "保存电脑设置")
                    saved = read()
                    check(saved["settings"]["cpu_percent"] == 71 and saved["settings"]["update_disabled"],
                          "saved form did not reach the paired station")
                    b.locator('input[name="cpu_percent"]').fill("61")
                    click(b, "保存电脑设置")
                    check_stale(b)
                    expect(b.locator('input[name="cpu_percent"]')).to_have_value("61")
                    check(read() == saved, "an old tab overwrote a newer change")
                    click(b, "放弃修改并重新读取")
                    expect(b.locator('input[name="cpu_percent"]')).to_have_value("71")
                    click(b, "暂停接单")
                    complete(b, "确认暂停接单")
                    paused = read()
                    check(paused["settings"] == dict(saved["settings"], paused=True),
                          "pause changed another setting")
                    show(a)
                    complete(a, "恢复接单")
                    check(read()["settings"] == saved["settings"], "resume changed another setting")
                    show(a)
                    show(b)
                    click(a, "暂时离线")
                    click(a, "返回设置")
                    check(read()["status"]["online"], "a cancelled disconnect was sent")
                    click(a, "暂时离线")
                    complete(a, "确认暂时离线")
                    click(b, "暂时离线")
                    click(b, "确认暂时离线")
                    check_stale(b)
                    click(b, "重新读取")
                    expect(button(b, "请求重连")).to_be_enabled()
                    complete(b, "请求重连")
                    waiting = read()
                    check(not waiting["status"]["online"] and waiting["settings"] == saved["settings"],
                          "a reconnect request fabricated online status")
                    show(b)
                    complete(b, "模拟电脑上线")
                    check(read()["status"]["online"] and read(1) == peer, "online update changed another station")
                    show(a)
                    click(a, "暂停接单")
                    show(b)
                    complete(b, "保存电脑设置")
                    click(a, "确认暂停接单")
                    check_stale(a)
                    check(not read()["settings"]["paused"], "a stale confirmation paused the new station")
                    check(len(stale) == 3, "an old edit was retried")
                    check(len(posts) == 10, ("unexpected number of marked requests", len(posts), calls))
                    check(not blocked and not errors, (blocked, errors))
                finally:
                    ctx.close()
        finally:
            client.close()
    return dict(tabs=2, widths=len(widths), requests=len(posts), stale=len(stale), writes=len(posts)-len(stale),
                actions=dict(calls), independent_slots=True, preserved_settings=True,
                errors=len(errors), outside_requests=len(blocked))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--browser", type=Path, required=True)
    parser.add_argument("--station", type=Path)
    args = parser.parse_args()
    for program in (args.browser, args.station):
        if program and (str(program).startswith(("//", "\\\\")) or not program.is_file()):
            parser.error("Please choose a local executable")
    with tempfile.TemporaryDirectory(prefix="station-browser-") as work:
        if args.station:
            binary = args.station.resolve(strict=True)
        else:
            binary = Path(work) / ("station.exe" if sys.platform == "win32" else "station")
            build(binary)
        print(json.dumps(exercise(binary, args.browser.resolve(strict=True)), sort_keys=True))


if __name__ == "__main__":
    main()
