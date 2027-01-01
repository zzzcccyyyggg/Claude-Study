"""微信桥 D0 诊断（设计 24 第五节）：在真微信上把发送、通知、右键复制、本地 OCR、内存各跑一次，量出版式，只留结论和数字。

用法：wxbridge diag run        一条龙，按提示做（桌面图标「微信桥诊断」就是这个）
      wxbridge diag report     只重新汇总
      wxbridge diag <某一步>   单独跑一步，见 wxbridge diag --help
结果都在 ~/.wxbridge/diag/（0700），截图、通知内容、聊天文字只留在这里；report.md 里只有结论和数字，可以发出去。
"""
import argparse
import contextlib
import os
import re
import shutil
import subprocess
import sys
import threading
import time
import unicodedata

from . import bubbles, chat, filediag, groupdiag, layout, mem, ocr, probe, samples, x11
from .common import (HOME, PYLIB, Fail, char_accuracy, config, load_json, name_matches, norm, out_path, save_config,
                     save_json, setup_env, similarity, squash)

LOGIN_WORDS = ["scantologin", "扫码登录", "进入微信", "enterweixin", "enterwechat", "切换账号", "switchaccount",
               "transferfilesonly", "仅传输文件", "login", "登录"]
MAIN_WORDS = ["search", "搜索"]
CONTROL_DIRS = ("/tmp/.wxbridge-control", "/run/wxbridge-control")  # 组件开关的控制目录（见 wxbridge 入口）


# ---------- 终端：窄窗口里的输出和提问 ----------

def display_width(text):
    return sum(2 if unicodedata.east_asian_width(ch) in "WF" else 1 for ch in text)


def wrap_cjk(text, width):
    """按显示宽度折行（汉字占两格）。保留原有换行，行首的缩进和「→」之类的前导保持在每行。"""
    out = []
    for para in text.split("\n"):
        line, w = "", 0
        for ch in para:
            cw = display_width(ch)
            if w + cw > width and line:
                out.append(line)
                line, w = "  ", 2
            line += ch
            w += cw
        out.append(line)
    return "\n".join(out)


class UI:
    """输出和提问。ask 之前先把键盘焦点还给诊断窗口，不然回车会按进微信。测试里换成假的。"""

    def __init__(self, input_fn=input, print_fn=print, focus=None, width=None):
        self.input_fn, self.print_fn = input_fn, print_fn
        self.focus = x11.focus_terminal if focus is None else focus
        self.width = width or max(40, shutil.get_terminal_size((70, 40)).columns - 2)

    def say(self, msg):
        self.print_fn(wrap_cjk("%s %s" % (time.strftime("%H:%M:%S"), msg), self.width))

    def show(self, text):
        self.print_fn(wrap_cjk(text, self.width))

    def ask(self, prompt):
        self.focus()
        try:
            return self.input_fn(wrap_cjk(prompt, self.width) + " ").strip()
        except EOFError:
            return ""


# ---------- 内存采样：一条龙跑的时候每几秒看一眼，留下峰值 ----------

class MemSampler(threading.Thread):
    def __init__(self, every=4.0, read=mem.cgroup):
        super().__init__(daemon=True)
        self.every, self.read = every, read
        self.peak_current = self.peak_anon = 0
        self.samples = 0
        self._halt = threading.Event()

    def sample(self):
        cg = self.read()
        self.peak_current = max(self.peak_current, cg.get("current") or 0)
        self.peak_anon = max(self.peak_anon, cg.get("anon") or 0)
        self.samples += 1

    def run(self):
        while not self._halt.wait(self.every):
            try:
                self.sample()
            except Exception:  # 采样失败不能影响诊断本身
                pass

    def stop(self):
        self._halt.set()


# ---------- 检查和各步 ----------

def off_switch():
    for d in CONTROL_DIRS:
        if os.path.exists(os.path.join(d, "off")):
            return True
    return False


def classify(lines, geo):
    words = squash(" ".join(l["text"] for l in lines))
    if any(w in words for w in LOGIN_WORDS) and geo["w"] < 600:
        return "登录界面"
    if any(w in words for w in MAIN_WORDS) and geo["w"] >= 600:
        return "主界面"
    if any(w in words for w in LOGIN_WORDS):
        return "登录界面"
    return "未知"


def window_state():
    """识别微信现在是哪个界面。返回 (状态, 几何或 None, 识别行数, OCR 秒数)。"""
    pids = x11.wechat_pids()
    wid, geo = x11.find_window()
    if not pids and not wid:
        return "未运行", None, 0, 0.0
    if not wid:
        return "在运行但没有可见窗口", None, 0, 0.0
    box = (geo["x"], geo["y"], geo["x"] + geo["w"], geo["y"] + geo["h"])
    lines, secs = ocr.read(x11.grab(box), offset=box[:2])
    return classify(lines, geo), geo, len(lines), secs


def step_env(ui, args):
    """工具、桌面、OCR、微信是否都在。"""
    problems, notes = [], {}
    if off_switch():
        raise Fail("微信桥已被管理员在页面上关闭（组件开关），诊断不会点鼠标、不会发消息。先把开关打开")
    for tool in ("xdotool", "xclip"):
        if not shutil.which(tool):
            problems.append("没有 %s" % tool)
    try:
        img = x11.grab((0, 0, 64, 64))
        notes["screenshot"] = "%dx%d" % img.size
    except Exception as exc:
        problems.append("截图失败：%s" % exc)
    sw, sh = x11.screen_size()
    notes["screen"] = [sw, sh]
    try:
        import dbus  # noqa: F401
        from gi.repository import GLib  # noqa: F401
    except ImportError as exc:
        problems.append("缺少 dbus-python 或 gi：%s" % exc)
    try:
        ocr.engine()
        notes["ocr"] = "已装"
    except Fail as exc:
        problems.append(str(exc))
    notes["wechatProcesses"] = len(x11.wechat_pids())
    save_json("env.json", dict(notes, problems=problems, pylib=PYLIB, t=time.time()))
    if problems:
        raise Fail("；".join(problems))
    if (sw, sh) != (1600, 900):
        ui.say("注意：屏幕是 %dx%d，不是预期的 1600x900，诊断窗口可能压在微信上" % (sw, sh))
    ui.say("工具、截图、通知总线、OCR 都在；微信进程 %d 个" % notes["wechatProcesses"])
    return "屏幕 %dx%d；微信进程 %d 个" % (sw, sh, notes["wechatProcesses"])


def _cjk_font():
    from PIL import ImageFont
    code = subprocess.run(["fc-match", "-f", "%{file}|%{index}", "Noto Sans CJK SC"],
                          stdout=subprocess.PIPE, stderr=subprocess.DEVNULL).stdout.decode()
    path, _, index = code.partition("|")
    try:
        return ImageFont.truetype(path, 16, index=int(index or 0))
    except OSError:
        raise Fail("找不到中文字体（Noto Sans CJK），自检没法画样本图")


def step_ocrtest(ui, args):
    """不需要微信：把样本画成一张聊天截图（左右两边），识别、切气泡。"""
    from PIL import Image, ImageDraw
    font = _cjk_font()
    items = samples.all_samples()
    width, y = 900, 20
    img = Image.new("RGB", (width, 60 * len(items) + 40 * sum(s["text"].count("\n") for s in items)), (245, 245, 245))
    d = ImageDraw.Draw(img)
    truth = []
    for i, s in enumerate(items):
        side = "L" if i % 2 == 0 else "R"
        lines = s["text"].split("\n")
        w = max(d.textlength(l, font=font) for l in lines)
        x = 70 if side == "L" else int(width - 70 - w)
        h = 24 * len(lines)
        d.rectangle([x - 10, y - 6, x + w + 10, y + h + 2], fill=(255, 255, 255) if side == "L" else (149, 236, 105))
        for j, l in enumerate(lines):
            d.text((x, y + 24 * j), l, font=font, fill=(0, 0, 0))
        truth.append((s, side))
        y += h + 34
    lines, secs = ocr.read(img)
    found = bubbles.segment(lines, (0, 0, width, img.height))
    acc, side_ok = [], 0
    for s, side in truth:
        best = max(found, key=lambda b: similarity(b["text"], s["text"]), default=None)
        if best:
            acc.append(char_accuracy(best["text"], s["text"]))
            side_ok += best["side"] == side
    result = {"samples": len(items), "bubbles": len(found), "sideCorrect": side_ok,
              "charAccuracy": round(sum(acc) / max(1, len(acc)), 3), "minAccuracy": round(min(acc or [0]), 3),
              "ocrSeconds": round(secs, 2), "t": time.time()}
    save_json("ocrtest.json", result)
    msg = "%d 条样本切出 %d 个气泡，左右对 %d；逐字准确率平均 %.1f%%（最低 %.1f%%）；一次 %.2f 秒" % (
        len(items), len(found), side_ok, 100 * result["charAccuracy"], 100 * result["minAccuracy"], secs)
    ui.say("OCR 自检：" + msg)
    return msg


def _launch_wechat(ui):
    launcher = os.path.join(HOME, ".local", "bin", "wechat-start")
    if not os.access(launcher, os.X_OK):
        raise Fail("找不到启动脚本 %s" % launcher)
    subprocess.Popen([launcher], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                     start_new_session=True)
    ui.say("已启动微信，等窗口出现（最多 60 秒）")
    for _ in range(60):
        time.sleep(1)
        if x11.find_window()[0]:
            time.sleep(3)
            return
    raise Fail("60 秒内没有出现微信窗口")


def step_state(ui, args):
    """微信要在登录好的主界面上。没登录就等管理员登录，最多三次。"""
    for attempt in range(3):
        state, geo, nlines, secs = window_state()
        if state in ("未运行", "在运行但没有可见窗口"):
            _launch_wechat(ui)
            continue
        if state == "主界面":
            result = {"state": state, "window": geo, "ocrLines": nlines, "ocrSeconds": round(secs, 2), "t": time.time()}
            save_json("state.json", result)
            ui.say("微信在主界面，窗口 %dx%d" % (geo["w"], geo["h"]))
            return "主界面，窗口 %dx%d" % (geo["w"], geo["h"])
        ui.say("微信现在是「%s」。" % state)
        ui.ask("请在桌面上完成登录（扫码、手机上点确认），进到能看到会话列表的主界面，然后在这里按回车。")
    raise Fail("三次都没有进到主界面")


def step_calibrate(ui, args):
    contact = config()["contact"]
    ui.ask("请先在微信里点开和大号的对话（备注名「%s」）：右边要能看到聊天记录和顶上的名字；如果右边只有一个灰色的微信图标，说明还没点开。\n"
           "点开后在这里按回车。接下来要移鼠标指 5 个位置，这期间别点击。" % contact)
    for attempt in range(3):
        try:
            lay = layout.calibrate(say=ui.say)
            got = chat.title_text(lay)
            if not name_matches(contact, got):
                raise Fail("标题那里识别成了「%s」，和「%s」对不上。可能指错了位置，也可能对话没点开" % (got, contact))
            break
        except Fail as exc:
            ui.say("这次没记对：%s" % exc)
            if attempt == 2:
                raise
            ui.ask("回车 = 重新指一遍（先确认右边已经点开了和大号的对话）。")
    ui.say("标题识别为「%s」，认作主控对话" % got)
    found, secs = chat.read_bubbles(lay)
    msg = "5 个位置已记下；消息区识别出 %d 个气泡（左 %d / 右 %d），一次 %.2f 秒" % (
        len(found), sum(b["side"] == "L" for b in found), sum(b["side"] == "R" for b in found), secs)
    ui.say(msg)
    return msg


def step_probe(ui, args):
    """量版式：分隔线、界面词位置、字数，不留文字内容。"""
    lay = layout.prepare()
    g = lay.geo
    box = (g["x"], g["y"], g["x"] + g["w"], g["y"] + g["h"])
    img = x11.grab(box)
    lines, secs = ocr.read(img, offset=box[:2])
    title = chat.title_text(lay)
    contact = config()["contact"]
    result = probe.build(img, g, lines, contact_seen=name_matches(contact, title))
    result["calibration"] = layout.numbers(load_json("layout.json"))
    result["t"] = time.time()
    save_json("probe.json", result)
    probe.mosaic(img).save(out_path("probe-mosaic.png"))
    msg = "OCR %d 行（认出界面词 %d 个）；竖直分隔线 %s；水平分隔线 %s" % (
        len(lines), len(result["anchors"]),
        [e["x"] for e in result["verticalEdges"][:3]], [e["y"] for e in result["horizontalEdges"][:4]])
    ui.say(msg)
    return msg


def step_send(ui, args):
    lay = layout.prepare()
    contact = config()["contact"]
    chat.ensure_chat(lay, contact)
    items = samples.all_samples(getattr(args, "samples", None))
    ui.say("开始给「%s」发 %d 条样本，不要动鼠标键盘" % (contact, len(items)))
    rows = []
    for s in items:
        t0 = time.time()
        # 每条发之前都再看一眼标题：诊断只许发给主控对话。中途被人碰了鼠标、切到别的对话，就停下，不往别处发
        if not name_matches(contact, chat.title_text(lay)):
            raise Fail("发到第 %s 条之前，对话被切走了（标题已经不是「%s」）。已停下，没有往别的对话发。请别在诊断时碰鼠标键盘" % (s["id"], contact))
        changed, last = chat.send_text(lay, s["text"])
        sim = similarity(last, s["text"])
        ok = changed and sim >= 0.6
        row = {"id": s["id"], "appeared": changed, "ocrSimilarity": round(sim, 3), "ok": ok,
               "seconds": round(time.time() - t0, 2)}
        if not ok:
            # 没确认到时把消息区下半部分 OCR 出的每一块（位置、字数、置信度；是样本碎片的才留原文）记下来：
            # 看是不是被拆成了几块、哪一块被当成了最后一个气泡。别人的聊天内容不会留。
            try:
                box = lay.msg_bbox()
                frag_lines, _ = ocr.read(x11.grab(box), offset=box[:2])
                tail = [l for l in frag_lines if l["y0"] >= box[3] - 160]
                row["fragments"] = probe.describe_lines(tail, {"x": box[0], "y": box[1]}, known_texts=[s["text"]])
            except Exception:  # 记不下来不影响诊断
                row["fragments"] = None
        rows.append(row)
        ui.say("%s %s" % (s["id"], "已发出" if ok else "没确认到"))
        time.sleep(args.interval)
    result = {"contact": contact, "total": len(rows), "confirmed": sum(r["ok"] for r in rows), "rows": rows, "t": time.time()}
    save_json("send.json", result)
    ui.say("画面上确认到 %d / %d 条。" % (result["confirmed"], result["total"]))
    answer = ui.ask("请看大号的手机，这 %d 条是不是都和原文一模一样（代码、引号、换行、符号都没变）？\n输入 y = 都一样；n = 有不一样（写在备注里）；直接回车 = 没核对。" % len(rows))
    result["phoneCheck"] = {"y": "都一样", "n": "有不一样"}.get(answer.lower()[:1], "没核对")
    save_json("send.json", result)
    if result["confirmed"] != result["total"]:
        raise Fail("画面上只确认到 %d / %d 条" % (result["confirmed"], result["total"]))
    return "画面确认 %d / %d；手机核对：%s" % (result["confirmed"], result["total"], result["phoneCheck"])


def _notify_round(ui, tag, expect, ids, background, seconds=180):
    from . import notify
    items = samples.all_samples()
    if background:
        ui.focus()  # 诊断窗口在前，微信在后：和平时「微信桥不在操作」时一样
    else:
        wid, _ = x11.find_window()
        if wid:
            x11.activate(wid)
    ui.show("现在请用大号的手机给小号发 %d 条消息：\n"
            "· 大号手机上有小号发来的样本 %s，就把这 %d 条「逐条转发」给小号（多选 → 逐条转发 → 选小号）；\n"
            "· 没有样本，就随便一条一条发 %d 条短消息（别合并成一条）。\n"
            "%s不要动桌面。最多等 %d 秒，收齐就自动往下。"
            % (expect, ids, expect, expect, "微信窗口在前台，" if not background else "微信窗口在后面，", seconds))
    got_box = []

    def show(item):
        got_box.append(item)
        ui.say("收到通知 %d：标题 %d 字、正文 %d 字" % (len(got_box), len(item["summary"]), len(item["body"])))

    got = notify.serve(seconds, show, until=lambda: len(got_box) >= expect)
    complete = 0
    for item in got:
        best, score = bubbles.best_match(item["body"], items)
        complete += bool(best and norm(item["body"]) == norm(best["text"]))
    all_runs = load_json("notify.json", {}) or {}
    all_runs[tag] = {"expected": expect, "received": len(got), "complete": complete,
                     "merged": sum("条]" in i["body"] or "messages]" in i["body"].lower() for i in got), "t": time.time()}
    save_json("notify.json", all_runs)
    msg = "[%s] 收到 %d / %d 条通知，正文和样本逐字一致 %d 条" % (tag, len(got), expect, complete)
    ui.say(msg)
    if not got:
        ui.say("一条通知也没收到：微信可能在前台、对话开着时不发通知，也可能根本没走桌面通知。这本身就是结果，不算失败。")
    return msg


def step_notify_front(ui, args):
    return _notify_round(ui, "前台", 6, "T01～T06", background=False)


def step_notify_back(ui, args):
    return _notify_round(ui, "后台", 6, "T07～T12", background=True)


def step_read(ui, args):
    """大号转发回来的样本：逐条右键复制、和原文逐字比对，并算 OCR 准确率。"""
    lay = layout.prepare()
    chat.ensure_chat(lay, config()["contact"])
    items = samples.all_samples(getattr(args, "samples", None))
    done, ocr_secs = {}, []
    mx0, my0, mx1, my1 = lay.msg_bbox()
    cx, cy = (mx0 + mx1) // 2, (my0 + my1) // 2
    for page in range(args.pages):
        found, secs = chat.read_bubbles(lay)
        ocr_secs.append(secs)
        for b in reversed([b for b in found if b["side"] == "L"]):
            best, score = bubbles.best_match(b["text"], [s for s in items if s["id"] not in done])
            if not best or score < 0.5:
                continue
            copied = chat.copy_bubble(lay, b)
            done[best["id"]] = {
                "id": best["id"], "ocrAccuracy": round(char_accuracy(b["text"], best["text"]), 3),
                "copied": copied is not None,
                "copyExact": copied is not None and norm(copied) == norm(best["text"]),
                "copySimilarity": round(similarity(copied, best["text"]), 3) if copied is not None else None,
            }
            r = done[best["id"]]
            ui.say("%s OCR %.0f%%；右键复制%s" % (best["id"], 100 * r["ocrAccuracy"],
                   ("逐字一致" if r["copyExact"] else "拿到了但不一致") if r["copied"] else "失败"))
            time.sleep(0.5)
        if len(done) == len(items):
            break
        x11.scroll_up(cx, cy)
        time.sleep(0.8)
    rows = [done[s["id"]] for s in items if s["id"] in done]
    accs = [r["ocrAccuracy"] for r in rows]
    result = {"total": len(items), "found": len(rows), "copyExact": sum(r["copyExact"] for r in rows),
              "ocrAccuracyAvg": round(sum(accs) / max(1, len(accs)), 3), "ocrAccuracyMin": round(min(accs or [0]), 3),
              "ocrSecondsAvg": round(sum(ocr_secs) / max(1, len(ocr_secs)), 2),
              "missing": [s["id"] for s in items if s["id"] not in done], "rows": rows, "t": time.time()}
    save_json("read.json", result)
    msg = "找到 %d / %d 条；右键复制逐字一致 %d 条；OCR 逐字准确率平均 %.1f%%、最低 %.1f%%；一屏 %.2f 秒%s" % (
        result["found"], result["total"], result["copyExact"], 100 * result["ocrAccuracyAvg"],
        100 * result["ocrAccuracyMin"], result["ocrSecondsAvg"],
        "；没找到：" + ",".join(result["missing"]) if result["missing"] else "")
    ui.say(msg)
    if result["found"] < result["total"]:
        raise Fail(msg)
    return msg


def step_mem(ui, args, sampler=None):
    groups, cg = mem.by_group(), mem.cgroup()
    if sampler:
        sampler.sample()
    anon = max(cg.get("anon") or 0, sampler.peak_anon if sampler else 0) or sum(groups.values())
    suggest = ((anon + 400 + 255) // 256) * 256
    result = {"groupsMB": groups, "cgroupMB": cg, "peakCurrentMB": sampler.peak_current if sampler else None,
              "peakAnonMB": sampler.peak_anon if sampler else None, "suggestMaxMB": suggest, "t": time.time()}
    save_json("mem.json", result)
    ui.say("按组件（MB）：" + "，".join("%s %d" % kv for kv in groups.items()))
    if cg:
        ui.say("%s 现在 %s MB（程序 %s、缓存 %s），上限 %s MB" % (cg.get("slice"), cg.get("current"), cg.get("anon"),
                                                      cg.get("file"), cg.get("max") or "不限"))
    if sampler:
        ui.say("这一轮里的峰值：占用 %d MB、其中程序 %d MB" % (sampler.peak_current, sampler.peak_anon))
    msg = "建议内存上限 %d MB（程序峰值 + 400 MB 余量，按 256 取整）" % suggest
    ui.say(msg)
    return msg


def step_report(ui, args):
    rows = build_report(load_all())
    text = render_markdown(rows)
    path = out_path("report.md")
    with open(path + ".tmp", "w", encoding="utf-8") as f:
        f.write(text)
    os.replace(path + ".tmp", path)
    ui.show("\n" + "\n".join("· %s：%s（%s）" % row for row in rows))
    ui.say("汇总已存到 %s（只有结论和数字，可以发出去）" % path)
    return "已写 report.md"


# ---------- 汇总（纯函数，好测）----------

RESULT_FILES = ("env", "ocrtest", "state", "layout", "probe", "send", "notify", "read", "files_send", "files_read", "group_read", "group_at", "group_card", "group_send", "mem", "run")


def load_all():
    return {name: load_json(name + ".json") for name in RESULT_FILES}


def build_report(data):
    """返回 [(验证什么, 结果, 是否通过)]。只有结论和数字。"""
    rows = []
    t = data.get("ocrtest")
    if t:
        rows.append(("OCR 自检（合成图）", "%d 条样本切出 %d 个气泡，左右对 %d；准确率平均 %.1f%%；%.2f 秒"
                     % (t["samples"], t["bubbles"], t["sideCorrect"], 100 * t["charAccuracy"], t["ocrSeconds"]),
                     "通过" if t["sideCorrect"] == t["samples"] else "看数字"))
    s = data.get("state")
    if s:
        rows.append(("微信界面", "%s，窗口 %dx%d" % (s["state"], s["window"]["w"], s["window"]["h"]),
                     "通过" if s["state"] == "主界面" else "不通过"))
    p = data.get("probe")
    if p:
        rows.append(("版式", "OCR %d 行；界面词 %s；竖直分隔线 %s；水平分隔线 %s；标题是主控：%s"
                     % (len(p["ocrLines"]), sorted(p["anchors"]) or "无",
                        [e["x"] for e in p["verticalEdges"][:3]], [e["y"] for e in p["horizontalEdges"][:4]],
                        {True: "是", False: "否", None: "未查"}[p.get("titleIsContact")]), "记录"))
        cal = p.get("calibration") or {}
        for name in ("title", "msg_tl", "msg_br", "input", "search"):
            if name in cal:
                c = cal[name]
                rows.append(("校准点 " + name, "窗口 %dx%d 里的 (%d,%d)，离右边 %d、离下边 %d"
                             % (cal["window"]["w"], cal["window"]["h"], c["x"], c["y"], c["fromRight"], c["fromBottom"]), "记录"))
    sd = data.get("send")
    if sd:
        rows.append(("发送", "%d / %d 条在画面上确认；手机上核对：%s" % (sd["confirmed"], sd["total"], sd.get("phoneCheck", "没核对")),
                     "通过" if sd["confirmed"] == sd["total"] and sd.get("phoneCheck") == "都一样" else "不通过或没核对"))
    for tag, v in (data.get("notify") or {}).items():
        rows.append(("通知（%s）" % tag, "收到 %d / %d 条，正文逐字完整 %d 条，合并通知 %d 条"
                     % (v["received"], v["expected"], v["complete"], v["merged"]), "记录"))
    r = data.get("read")
    if r:
        rows.append(("右键复制", "找到 %d / %d 条，逐字一致 %d 条" % (r["found"], r["total"], r["copyExact"]),
                     "通过" if r["copyExact"] == r["total"] else "不通过"))
        rows.append(("本地 OCR（真微信）", "逐字准确率平均 %.1f%%、最低 %.1f%%；一屏 %.2f 秒"
                     % (100 * r["ocrAccuracyAvg"], 100 * r["ocrAccuracyMin"], r["ocrSecondsAvg"]), "记录"))
    rows += filediag.build_rows(data.get("files_send"), data.get("files_read"))
    rows += groupdiag.build_rows(data.get("group_read"), data.get("group_at"), data.get("group_card"), data.get("group_send"))
    m = data.get("mem")
    if m:
        cg = m["cgroupMB"]
        rows.append(("内存", "组件 %s；占用 %s / 上限 %s；这一轮峰值 %s（程序 %s）；建议上限 %d MB"
                     % ("，".join("%s %d" % kv for kv in m["groupsMB"].items()), cg.get("current"), cg.get("max"),
                        m.get("peakCurrentMB"), m.get("peakAnonMB"), m["suggestMaxMB"]), "记录"))
    run = data.get("run") or {}
    skipped = [k for k, v in run.items() if v.get("status") != "ok"]
    if skipped:
        rows.append(("没做完的步骤", "、".join("%s（%s）" % (k, run[k].get("status")) for k in skipped), "补做"))
    return rows


def render_markdown(rows):
    out = ["# 微信桥 D0 诊断汇总", "", "| 验证什么 | 结果 | 是否通过 |", "|---|---|---|"]
    out += ["| %s | %s | %s |" % row for row in rows]
    out += ["", "（只有结论和数字，可以直接发出去；截图、聊天文字、通知内容都只留在本机的 ~/.wxbridge/diag/。）", ""]
    return "\n".join(out)


# ---------- 一条龙 ----------

STEPS = [
    ("env", "检查工具和 OCR", step_env),
    ("ocrtest", "OCR 自检（不用微信）", step_ocrtest),
    ("state", "确认微信在主界面", step_state),
    ("calibrate", "校准：指 5 个位置", step_calibrate),
    ("probe", "量版式（只存数字）", step_probe),
    ("send", "给大号发 12 条样本", step_send),
    ("notify_front", "通知（微信在前台）", step_notify_front),
    ("notify_back", "通知（微信在后台）", step_notify_back),
    ("read", "右键复制和 OCR 核对", step_read),
    ("files_send", "发图片和文件（设计 26 探测）", filediag.step_files_send),
    ("files_read", "收图片和文件（设计 26 探测）", filediag.step_files_read),
    ("mem", "量内存", step_mem),  # 多一个采样器参数，cmd_run 里单独传
    ("report", "汇总", step_report),
]
STEP_IDS = [s[0] for s in STEPS]
# 群聊探测（设计 27 D6-0）：要一个测试群和手机上的人配合，不放进默认的一条龙；`wxbridge diag group` 依次做这四步，也可以一步一步单做
GROUP_STEPS = [
    ("group_read", "认群、认谁在说话", groupdiag.step_group_read),
    ("group_at", "认出有人 @ 小号", groupdiag.step_group_at),
    ("group_card", "点头像看微信号", groupdiag.step_group_card),
    ("group_send", "小号在群里 @ 别人", groupdiag.step_group_send),
]
# 这几步靠校准的位置，校准没通过就不要往下做（拿着错的位置点鼠标、发消息）。通知不依赖校准、也不依赖发样本：随便什么消息都能测。
DEPENDS = {"probe": ("calibrate",), "send": ("calibrate",), "read": ("calibrate",),
           "files_send": ("calibrate",), "files_read": ("calibrate", "files_send"),}


def step_numbers(answer):
    """「4,5,9」「4 5 9」→ {"calibrate", "probe", "read"}（按窗口里显示的「第 n 步」编号）。不是编号、或者编号超出范围，返回 None。"""
    parts = [x for x in re.split(r"[,\s，、]+", answer.strip()) if x]
    if not parts or not all(x.isdigit() for x in parts):
        return None
    nums = []
    for x in parts:
        if 1 <= int(x) <= len(STEPS):
            nums.append(int(x))
        elif all(ch in "123456789" for ch in x):
            # 逗号没输进去（输入法、粘贴都可能吞掉）：「459」按一位一个编号读成 4、5、9
            nums.extend(int(ch) for ch in x)
        else:
            return None
    if any(n < 1 or n > len(STEPS) for n in nums):
        return None
    return {STEP_IDS[n - 1] for n in nums}


def _ask_choice(ui, prompt):
    """问一次；输入既不是回车、a、q，也不是步骤编号，就明说「没看懂」再问（最多三次），不要悄悄当成别的。
    （2026-11-16 真机：输入 459 被悄悄当成默认，重新发了一遍 12 条样本。）"""
    for _ in range(3):
        answer = ui.ask(prompt)
        low = answer.strip().lower()
        if low == "" or low[0] in "aq" or step_numbers(answer):
            return answer
        ui.say("没看懂「%s」：只能输入回车、a、q，或者步骤编号（如 4,5,9 或 4 5 9）。" % answer)
    return ""


def pick_steps(run, ui):
    """图标启动时没有命令行参数，补做要靠问：上次跑过的话，问是只补做没做完的、全部重做、还是只做挑出来的几步（按编号）。
    返回要做的步骤集合；None = 全部。env 每次都做（很快，而且环境不对往下没意义），report 每次都重新汇总。"""
    real = [sid for sid in STEP_IDS if sid != "report"]
    done = [sid for sid in real if (run.get(sid) or {}).get("status") == "ok"]
    todo = [sid for sid in real if sid not in done]
    # 要重做的步骤，靠它们的那些步骤（量版式、发样本、读样本）上次的结果也作废：它们是按旧的校准做的
    again = set(todo)
    while True:
        more = {sid for sid, deps in DEPENDS.items() if sid not in again and any(d in again for d in deps)}
        if not more:
            break
        again |= more
    todo = [sid for sid in real if sid in again]
    done = [sid for sid in real if sid not in again and sid in done]
    if not (set(real) & {sid for sid in done}):
        return None  # 没跑过，或者一步都没成：从头做
    titles = {sid: title for sid, title, _ in STEPS}
    marks = "\n".join("  %s %2d %s" % ("✓" if sid in done else "✗", n, titles[sid])
                      for n, sid in enumerate(STEP_IDS, 1) if sid != "report")
    if not todo:
        ui.show("上次已经全部做完了：\n" + marks)
        answer = _ask_choice(ui, "回车 = 全部重新做一遍；输入 q = 不重做，只重新汇总；输入编号（如 4,5,9）= 只做那几步。")
        chosen = step_numbers(answer)
        if chosen:
            return chosen | {"env", "report"}
        return {"report"} if answer.lower().startswith("q") else None
    ui.show("上次已经做完 %d 步，这些没做完或没通过：\n%s\n全部步骤（✓ 做完了，✗ 没做完）：\n%s"
            % (len(done), "\n".join("  · " + titles[sid] for sid in todo), marks))
    answer = _ask_choice(ui, "回车 = 只补做没做完的；输入 a = 全部重做；输入编号（如 4,5,9）= 只做那几步。")
    chosen = step_numbers(answer)
    if chosen:
        return chosen | {"env", "report"}
    return None if answer.lower().startswith("a") else set(todo) | {"env", "report"}


def cmd_run(args, ui, hold=contextlib.nullcontext):
    """hold()：让微信桥退出的那把锁（yieldlock.hold）。只在真正跑步骤时拿着：开头问「补做哪几步」、最后「按回车关闭窗口」
    都在锁外面问。2026-11-19 真机：以前整个窗口开着锁就一直拿着，点开图标还没答话、或者做完了窗口没关，微信桥就一直停着。"""
    only = set(x.strip() for x in args.only.split(",")) if args.only else None
    if only and not only <= set(STEP_IDS):
        raise Fail("没有这些步骤：%s。可用：%s" % (",".join(sorted(only - set(STEP_IDS))), ",".join(STEP_IDS)))
    run = load_json("run.json", {}) or {}
    if only is None:
        only = pick_steps(run, ui)
    ui.show("微信桥诊断：在真微信上把发送、通知、右键复制、OCR、图片和文件收发、内存各跑一次，约 30～40 分钟。\n"
            "过程中鼠标键盘会自己动，除非提示你，不要碰桌面。要停就关掉这个窗口。\n"
            "每一步结果都存好了，中途停了可以再点一次图标，它会问你是不是只补做没做完的。")
    with hold():
        _run_steps(args, ui, run, only)
    ui.say("微信桥几秒后自己回来")
    ui.ask("做完了。看一眼上面的汇总，按回车关闭窗口。")
    return 0 if all(v.get("status") == "ok" for v in run.values()) else 1


def _run_steps(args, ui, run, only):
    sampler = MemSampler()
    sampler.start()
    quit_now = False
    try:
        for n, (sid, title, fn) in enumerate(STEPS, 1):
            if only and sid not in only:
                continue
            ui.show("\n=== 第 %d/%d 步：%s ===" % (n, len(STEPS), title))
            blocked = [d for d in DEPENDS.get(sid, ()) if (run.get(d) or {}).get("status") != "ok"]
            if blocked:
                names = "、".join(dict((s, ttl) for s, ttl, _ in STEPS)[d] for d in blocked)
                ui.say("先跳过：它要用到「%s」的结果，那一步还没通过。补做那一步之后再点一次图标。" % names)
                run[sid] = {"status": "跳过", "note": "要先通过：" + ",".join(blocked), "t": time.time()}
                save_json("run.json", run)
                continue
            try:
                note = fn(ui, args, sampler) if sid == "mem" else fn(ui, args)
                run[sid] = {"status": "ok", "note": note, "t": time.time()}
            except Fail as exc:
                ui.say("这一步没通过：%s" % exc)
                run[sid] = {"status": "失败", "note": str(exc), "t": time.time()}
                save_json("run.json", run)
                if sid in ("env",):  # 环境都不对，往下没意义
                    break
                if ui.ask("回车 = 继续下一步；输入 q = 结束。").lower().startswith("q"):
                    quit_now = True
            except Exception as exc:  # 代码自己的错，也不能把窗口一关了之
                ui.say("这一步出错了：%s: %s" % (type(exc).__name__, exc))
                run[sid] = {"status": "出错", "note": "%s: %s" % (type(exc).__name__, exc), "t": time.time()}
            save_json("run.json", run)
            if quit_now:
                break
    finally:
        sampler.stop()


# ---------- 单独的子命令 ----------

def cmd_contact(args, ui):
    cfg = config()
    if args.name:
        cfg["contact"] = args.name
        save_config(cfg)
    ui.say("主控名（小号里给大号设的备注）：%s" % cfg["contact"])
    return 0


def cmd_snap(args, ui):
    wid, geo = x11.find_window()
    box = (geo["x"], geo["y"], geo["x"] + geo["w"], geo["y"] + geo["h"]) if wid else None
    path = out_path("snap-%s.png" % time.strftime("%H%M%S"))
    x11.grab(box).save(path)
    ui.say("截图已存到 %s（只在本机；要发出去先打码）" % path)
    return 0


def cmd_group(args, ui, hold=contextlib.nullcontext):
    """群聊探测四步：每步失败了问要不要继续。做完在汇总里（wxbridge diag report）看结论。
    hold()：让微信桥退出的锁，只在跑这四步时拿着；汇总不用认字，放开锁以后再做。"""
    ui.show("群聊测试：看脚本能不能认出群、认出谁在说话、认出有人 @ 小号。\n"
            "开始前：① 微信桥切到人工模式（管理页面的「微信桥工作模式」），免得它在群里乱回；\n"
            "        ② 在测试机的微信里点开要测的群。\n"
            "过程中鼠标会自己动，提示你做什么再做。")
    code = 0
    with hold():
        for n, (sid, title, fn) in enumerate(GROUP_STEPS, 1):
            ui.show("\n=== 第 %d 步（共 %d 步）：%s ===" % (n, len(GROUP_STEPS), title))
            try:
                fn(ui, args)
            except Fail as exc:
                ui.say("这一步没通过：%s" % exc)
                code = 1
                if ui.ask("回车 = 继续下一步；输入 q = 结束。").lower().startswith("q"):
                    break
    try:
        step_report(ui, args)
    except Exception as exc:  # noqa: BLE001  汇总出错不影响已经存好的结果
        ui.say("汇总没做成：%s: %s" % (type(exc).__name__, exc))
    return code


def _single(step):
    def run(args, ui):
        try:
            step(ui, args)
        except Fail as exc:
            ui.say("失败：%s" % exc)
            return 1
        return 0
    return run


def main(argv=None, ui=None):
    p = argparse.ArgumentParser(prog="wxbridge diag", description="微信桥 D0 诊断")
    sub = p.add_subparsers(dest="cmd", required=True)
    r = sub.add_parser("run", help="一条龙（桌面图标用这个）")
    r.add_argument("--only", help="只做这些步骤，逗号分隔：" + ",".join(STEP_IDS))
    r.add_argument("--samples", help="发样本和核对样本时只用这几条，例如 T01,T05")
    r.add_argument("--interval", type=float, default=1.5, help="发样本的间隔秒数")
    r.add_argument("--pages", type=int, default=4, help="读样本时最多往上翻几屏")
    sub.add_parser("report", help="汇总（只有结论和数字）")
    c = sub.add_parser("contact", help="查看或设置主控名")
    c.add_argument("name", nargs="?")
    sub.add_parser("snap", help="截一张微信窗口的图存在本机")
    sub.add_parser("group", help="群聊探测（设计 27 D6-0）：要一个测试群，依次做 " + "、".join(sid for sid, _, _ in GROUP_STEPS))
    for sid, title, fn in GROUP_STEPS:
        sub.add_parser(sid, help=title + "（设计 27 D6-0，要测试群）")
    for sid, title, fn in STEPS:
        if sid in ("mem", "report"):
            continue
        s = sub.add_parser(sid, help=title)
        s.add_argument("--samples", help="只发/只核对这几条样本，例如 T01,T05")
        s.add_argument("--interval", type=float, default=1.5)
        s.add_argument("--pages", type=int, default=4)
    sub.add_parser("mem", help="量内存（单独跑不含 OCR 加载后的峰值，要看峰值用 run）")
    args = p.parse_args(argv)
    setup_env()
    ui = ui or UI()
    try:
        if args.cmd in ("report", "contact", "snap", "mem"):
            return _no_ocr(args, ui)
        # 别的都要加载认字程序、动鼠标：先让微信桥退出（yieldlock.py），做完它自己回来。
        # 2026-11-17 真机：两套认字程序同时在内存里，把 2 GB 的通讯区挤卡死了
        # 一条龙和群聊探测开头、结尾要问人：只在真正跑步骤时拿锁（见 cmd_run），等人回答的时候微信桥照常工作
        from . import yieldlock
        hold = lambda: yieldlock.hold(say=ui.say)   # noqa: E731
        if args.cmd == "run" and not args.only:
            # 桌面图标点开的：先问。诊断要 30～40 分钟，期间微信桥停着（图标被误运行、窗口里被误按回车，就把现场的微信桥停了）
            from .run import confirmed
            if not confirmed(ui.ask("微信桥诊断要 30～40 分钟，期间微信桥停下、鼠标键盘会自己动。只有开发让你做时才做。\n"
                                    "要开始吗？输入 y 再回车开始；直接关掉这个窗口就是不做：")):
                ui.say("没有做诊断，微信桥照常工作。这个窗口可以关掉了")
                return 0
        if args.cmd == "run":
            return cmd_run(args, ui, hold=hold)
        if args.cmd == "group":
            return cmd_group(args, ui, hold=hold)
        with hold():
            return _single(dict((sid, fn) for sid, _, fn in STEPS + GROUP_STEPS)[args.cmd])(args, ui)
    except Fail as exc:
        ui.say("失败：%s" % exc)
        return 1
    except KeyboardInterrupt:
        ui.say("已中断")
        return 130


def _no_ocr(args, ui):
    """不用认字程序的几个命令（汇总、主控名、截图、量内存）：不用让微信桥退出。出错由 main 接住"""
    if args.cmd == "report":
        return _single(step_report)(args, ui)
    if args.cmd == "contact":
        return cmd_contact(args, ui)
    if args.cmd == "snap":
        return cmd_snap(args, ui)
    return _single(step_mem)(args, ui)
