"""桌面操作：截图、窗口、鼠标键盘、剪贴板。全部经 xdotool / xclip / Pillow，参数数组调用。"""
import os
import re
import shutil
import time

from .common import Fail, run

WIN_NAME = os.environ.get("WXBRIDGE_WIN_NAME", "")      # 测试用：按窗口标题找，不按进程找
PROC_NAME = os.environ.get("WXBRIDGE_PROC", "wechat")  # 微信主进程名
TERMINAL_TITLE = "微信桥诊断"  # 桌面图标开的终端窗口标题（ws-setup.sh 里写死的同一个）


def xdo(*args, timeout=5):
    code, out = run(["xdotool"] + [str(a) for a in args], timeout=timeout)
    return code, out.decode(errors="replace")


def grab(bbox=None):
    from PIL import ImageGrab
    img = ImageGrab.grab(bbox=bbox, xdisplay=os.environ.get("DISPLAY", ":1"))
    return img.convert("RGB")


def parse_xwininfo(text):
    """xwininfo -id 的输出里取窗口内容区（不含边框和标题栏）在整个屏幕上的左上角和大小。"""
    vals = {}
    for key, pattern in (("x", r"Absolute upper-left X:\s+(-?\d+)"), ("y", r"Absolute upper-left Y:\s+(-?\d+)"),
                         ("w", r"Width:\s+(\d+)"), ("h", r"Height:\s+(\d+)")):
        m = re.search(pattern, text)
        if not m:
            return None
        vals[key] = int(m.group(1))
    return vals


def _geometry(wid):
    """窗口内容区在屏幕上的位置和大小。

    用 xwininfo，不用 xdotool getwindowgeometry：装了窗口管理器（Xfce 的 xfwm4）以后，xdotool 报出的位置会再多加一份
    边框和标题栏的偏移（2026-11-16 在带 xfwm4 的私有桌面上实测：真实 (15,58)，xdotool 报 (20,87)），
    截图框和点击位置就全偏了。没有 xwininfo（或没有窗口管理器的测试桌面）才退回 xdotool。"""
    code, out = run(["xwininfo", "-id", str(wid)], timeout=5) if shutil.which("xwininfo") else (1, b"")
    if code == 0:
        geo = parse_xwininfo(out.decode(errors="replace"))
        if geo:
            return geo
    code, out = xdo("getwindowgeometry", "--shell", wid)
    if code != 0:
        return None
    vals = dict(line.split("=", 1) for line in out.split() if "=" in line)
    try:
        return {"x": int(vals["X"]), "y": int(vals["Y"]), "w": int(vals["WIDTH"]), "h": int(vals["HEIGHT"])}
    except (KeyError, ValueError):
        return None


def window_name(wid):
    code, out = xdo("getwindowname", wid)
    return out.strip() if code == 0 else ""


def wechat_pids():
    code, out = run(["pgrep", "-u", str(os.getuid()), "-x", PROC_NAME], timeout=5)
    return out.decode().split()


MAIN_NAMES = ("weixin", "微信", "wechat")   # 微信主窗口的标题（英文界面 Weixin，任务栏上看得到）


def find_window():
    """微信主窗口：属于微信主进程、可见。标题是 Weixin / 微信 的优先；没有再取面积最大的。返回 (wid, 几何)；没有返回 (None, None)。
    2026-11-19：以前只取最大的那个，开着搜一搜、看图这类微信自己的大窗口时，取到的是它，调不成 1000×800，就报「需要校准」，
    其实主窗口好好的，校准也没用。"""
    wids = []
    if WIN_NAME:
        code, out = xdo("search", "--onlyvisible", "--name", WIN_NAME)
        wids = out.split()
    else:
        for pid in wechat_pids():
            code, out = xdo("search", "--onlyvisible", "--pid", pid)
            wids += out.split()
    best = (None, None)
    named = (None, None)
    for wid in wids:
        geo = _geometry(wid)
        if geo and geo["w"] > 50 and geo["h"] > 50:
            if best[1] is None or geo["w"] * geo["h"] > best[1]["w"] * best[1]["h"]:
                best = (wid, geo)
            if named[0] is None and window_name(wid).strip().lower() in MAIN_NAMES:
                named = (wid, geo)
    return named if named[0] is not None else best


def focus_terminal():
    """把键盘焦点还给运行本程序的终端窗口。诊断窗口要在微信旁边一直看得见；每次要管理员按回车之前先调一次，
    不然刚才激活微信时焦点跑到了微信里，回车就按进了微信。找不到窗口就算了（不影响结果，最多回车要自己点一下终端）。"""
    wid = os.environ.get("WINDOWID", "").strip()
    if not wid.isdigit():
        code, out = xdo("search", "--onlyvisible", "--name", TERMINAL_TITLE)
        ids = out.split()
        wid = ids[0] if ids else ""
    if not wid:
        return False
    code, _ = xdo("windowactivate", "--sync", wid, timeout=3)
    if code != 0:
        code, _ = xdo("windowfocus", wid, timeout=3)
    return code == 0


def activate(wid):
    code, _ = xdo("windowactivate", "--sync", wid, timeout=3)
    if code != 0:  # 没有窗口管理器或不支持时退回 focus
        xdo("windowfocus", "--sync", wid, timeout=3)
    time.sleep(0.3)


def place(wid, x, y, w, h):
    """把窗口内容区放到 (x,y)、调成 w×h，返回实际几何（窗口可能有最小尺寸）。
    windowmove 管的是带边框的整个窗口，内容区会落在 (x+左边框, y+标题栏)；量一次偏差，补一次，让内容区落在要的位置。
    补不到（比如贴着屏幕边）就算了：用的是读回来的真实位置，位置不一样不要紧，位置读错才要紧。"""
    xdo("windowsize", wid, w, h)
    xdo("windowmove", wid, x, y)
    time.sleep(0.6)
    geo = _geometry(wid)
    if geo and (abs(geo["x"] - x) > 2 or abs(geo["y"] - y) > 2):
        xdo("windowmove", wid, max(0, x - (geo["x"] - x)), max(0, y - (geo["y"] - y)))
        time.sleep(0.6)
        geo = _geometry(wid)
    return geo


# ---------- 只点微信、只往微信里按键（微信桥主循环打开，诊断、校准不开） ----------
#
# 2026-11-19 真机：「校准微信桥」的窗口隔三差五自己冒出来，微信桥莫名其妙变成人工模式。桌面上的「校准微信桥」「暂停/恢复微信桥」
# 图标双击、或者选中以后按回车就会运行；微信桥一直在点鼠标、按回车，焦点或鼠标下面一旦不是微信（桌面、终端、文件管理器），
# 这些键就落到了别的程序上。打开以后：点之前看鼠标下面的窗口、按键之前看有焦点的窗口，认得出是别的程序的就不点、不按（抛 Fail）。
# 认不出是谁的（窗口没有进程号）照常做，免得因为认不出把微信桥自己卡死。

_guard = None   # None：不管；否则是 {"pids": 微信的进程号集合, "at": 什么时候查的}


def guard_wechat(on=True):
    global _guard
    _guard = {"pids": set(), "at": 0.0} if on else None


def _wechat_pids_cached():
    if _guard is None:
        return None
    if time.monotonic() - _guard["at"] > 10:
        _guard["pids"] = {int(p) for p in wechat_pids() if p.isdigit()}
        _guard["at"] = time.monotonic()
    return _guard["pids"]


def _pid_of(wid):
    if not wid:
        return None
    code, out = xdo("getwindowpid", wid)
    out = out.strip()
    return int(out) if code == 0 and out.isdigit() else None


def foreign(wid):
    """这个窗口认得出是别的程序的（不是微信）：True。认不出、或者没开防护：False。"""
    pids = _wechat_pids_cached()
    if not pids:
        return False
    pid = _pid_of(wid)
    return pid is not None and pid not in pids


def _under_mouse():
    code, out = xdo("getmouselocation", "--shell")
    vals = dict(line.split("=", 1) for line in out.split() if "=" in line)
    return vals.get("WINDOW") if code == 0 else None


def _active():
    code, out = xdo("getactivewindow")
    return out.strip() if code == 0 and out.strip() else None


def move(x, y):
    xdo("mousemove", int(x), int(y))


def click(x, y, button=1):
    xdo("mousemove", int(x), int(y))
    time.sleep(0.08)
    if _guard is not None and foreign(_under_mouse()):
        raise Fail("鼠标下面不是微信的窗口（被别的窗口挡住了？），没有点")
    xdo("click", button)


def scroll_up(x, y, notches=5):
    xdo("mousemove", int(x), int(y))
    xdo("click", "--repeat", notches, "--delay", 60, 4)


def key(*keys):
    if _guard is not None and foreign(_active()):
        raise Fail("键盘焦点不在微信上（在别的窗口上），没有按键")
    xdo("key", "--clearmodifiers", *keys)


def mouse():
    code, out = xdo("getmouselocation", "--shell")
    vals = dict(line.split("=", 1) for line in out.split() if "=" in line)
    return int(vals.get("X", -1)), int(vals.get("Y", -1))


def clip_set(text):
    code, _ = run(["xclip", "-selection", "clipboard", "-i"], data=text.encode("utf-8"), timeout=5, capture=False)
    if code != 0:
        raise Fail("写剪贴板失败（xclip）")


def clip_get(timeout=1.5):
    code, out = run(["xclip", "-selection", "clipboard", "-o"], timeout=timeout)
    if code != 0:
        return None
    return out.decode("utf-8", errors="replace")


def screen_size():
    code, out = xdo("getdisplaygeometry")
    m = re.match(r"(\d+)\s+(\d+)", out.strip())
    return (int(m.group(1)), int(m.group(2))) if m else (1600, 900)


def tiny(img):
    """画面比对用的小灰度图。"""
    return img.convert("L").resize((192, 128))


def differs(a, b, pixel=24, fraction=0.003):
    """明显变化的像素（灰度差 > pixel）超过 fraction 就算变了。
    一个新气泡只占消息区很小一块，用「平均差」会被大片不变的背景稀释掉（2026-11-15 假聊天窗口实测漏判）。"""
    pa, pb = a.getdata(), b.getdata()
    changed = sum(1 for x, y in zip(pa, pb) if abs(x - y) > pixel)
    return changed / max(1, len(pa)) > fraction
