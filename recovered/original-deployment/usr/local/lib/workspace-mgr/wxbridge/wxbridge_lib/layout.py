"""界面校准：坐标不写死。管理员把鼠标依次放到几个位置，鼠标停住一小会儿就记下，记下相对窗口左上角的坐标。
每次使用前把窗口放回校准时的位置和大小，坐标就一直有效；窗口大小对不上就要求重新校准。

为什么用「鼠标停住」而不是「回终端按回车」：校准时微信窗口在前台，键盘焦点在微信里，回车会按进微信。
（P0 的 wxp0 是在浏览器里的终端上跑的，没有这个问题；诊断窗口开在同一个桌面上，就有了。）"""
import time

from . import x11
from .common import Fail, config, load_json, save_json, say

POINTS = [
    ("title", "聊天标题：右边聊天窗口最顶上那一行里的对方名字（不是左边会话列表里的）"),
    ("msg_tl", "消息区的左上角：标题栏下面那条线的下面一点点、会话列表右边那条竖线的右边一点点"),
    ("msg_br", "消息区的右下角：输入区上面那条分隔线的上面一点点（越贴近那条线越好，别留空；最后一条消息就在这里，指高了会被切掉）、聊天窗口最右边"),
    ("input", "输入框的中间：打字的那一块"),
    ("search", "搜索框的中间：左上方会话列表上面的 Search"),
]


def check_points(rel):
    """记下的 5 个位置要合乎常理，不然就当场重来，不要带着错的位置往下发消息。
    2026-11-16 真机第一次：「标题」被指到了左边会话列表里（在消息区左上角的下面、左边），后面所有步骤都对不上。"""
    tl, br = rel["msg_tl"], rel["msg_br"]
    problems = []
    if not (tl[0] < br[0] and tl[1] < br[1]):
        problems.append("消息区的左上角要在右下角的左上方")
    if rel["title"][1] >= tl[1]:
        problems.append("标题要在消息区的上面（右边聊天窗口最顶上那一行），你指的位置在消息区的下面，像是指到了左边的会话列表")
    elif rel["title"][0] < tl[0] - 150:
        problems.append("标题要在右边的聊天窗口里，你指的位置太靠左，像是指到了左边的会话列表")
    if rel["input"][1] <= br[1]:
        problems.append("输入框要在消息区的下面")
    if rel["search"][0] >= tl[0]:
        problems.append("搜索框在左边的会话列表上面，要在消息区的左边")
    if problems:
        raise Fail("；".join(problems))


class Layout:
    def __init__(self, wid, geo, points):
        self.wid, self.geo, self.rel = wid, geo, points

    def abs(self, name):
        rx, ry = self.rel[name]
        return self.geo["x"] + rx, self.geo["y"] + ry

    def msg_bbox(self):
        x0, y0 = self.abs("msg_tl")
        x1, y1 = self.abs("msg_br")
        return (x0, y0, x1, y1)

    def title_bbox(self):
        tx, ty = self.abs("title")
        x0 = max(self.geo["x"], tx - 260)
        x1 = min(self.geo["x"] + self.geo["w"], tx + 260)
        return (x0, max(self.geo["y"], ty - 20), x1, ty + 20)


def _need_window():
    wid, geo = x11.find_window()
    if not wid:
        raise Fail("没找到微信窗口：微信没在运行，或者窗口被最小化了")
    return wid, geo


def capture_point(read_mouse=None, sleep=time.sleep, now=time.time, still_secs=2.0, timeout=90.0, tick=0.25):
    """等鼠标先动过、再停住 still_secs 秒，返回停住的位置。一直没动或没停住，超时失败。"""
    read_mouse = read_mouse or x11.mouse
    last = read_mouse()
    moved = False
    still_since = now()
    end = now() + timeout
    while now() < end:
        sleep(tick)
        cur = read_mouse()
        if cur != last:
            moved = True
            last = cur
            still_since = now()
        elif moved and now() - still_since >= still_secs:
            return cur
    raise Fail("%d 秒内没有等到鼠标停住（要先把鼠标移过去，再让它停 %d 秒不动）" % (timeout, still_secs))


def calibrate(capture=capture_point, say=say, settle=time.sleep):
    cfg = config()
    wid, _ = _need_window()
    want = cfg["window"]
    x11.activate(wid)
    geo = x11.place(wid, want["x"], want["y"], want["w"], want["h"])
    if not geo:
        raise Fail("没法读到微信窗口的位置和大小")
    say("微信窗口已放到 (%d,%d)，大小 %dx%d" % (geo["x"], geo["y"], geo["w"], geo["h"]))
    rel = {}
    for name, desc in POINTS:
        say("→ 把鼠标移到：%s。移过去以后别动，停 2 秒就记下（不要点击）" % desc)
        mx, my = capture()
        if not (geo["x"] <= mx < geo["x"] + geo["w"] and geo["y"] <= my < geo["y"] + geo["h"]):
            raise Fail("鼠标 (%d,%d) 不在微信窗口里，重新校准" % (mx, my))
        rel[name] = (mx - geo["x"], my - geo["y"])
        say("   记下 %s 在窗口里的 (%d,%d)" % (name, rel[name][0], rel[name][1]))
        settle(1.0)
    check_points(rel)
    save_json("layout.json", {"window": geo, "points": rel})
    return Layout(wid, geo, rel)


def prepare():
    """找到窗口、放回校准时的位置和大小、激活。返回 Layout。"""
    saved = load_json("layout.json")
    if not saved:
        raise Fail("还没校准")
    wid, _ = _need_window()
    want = saved["window"]
    x11.activate(wid)
    geo = x11.place(wid, want["x"], want["y"], want["w"], want["h"])
    if not geo or (geo["w"], geo["h"]) != (want["w"], want["h"]):
        raise Fail("微信窗口大小变了（现在 %s，校准时 %dx%d），需要重新校准"
                   % ("%dx%d" % (geo["w"], geo["h"]) if geo else "读不到", want["w"], want["h"]))
    return Layout(wid, geo, {k: tuple(v) for k, v in saved["points"].items()})


def numbers(saved):
    """校准结果换算成和窗口大小无关的数字（D3 的自动校准用）：每个点离窗口左、上、右、下边的距离，以及占宽高的比例。
    只有坐标，没有任何画面内容，可以发出去。"""
    geo, pts = saved["window"], saved["points"]
    w, h = geo["w"], geo["h"]
    out = {"window": {"w": w, "h": h}}
    for name, (x, y) in pts.items():
        out[name] = {"x": x, "y": y, "fromRight": w - x, "fromBottom": h - y,
                     "xRatio": round(x / w, 3), "yRatio": round(y / h, 3)}
    return out
