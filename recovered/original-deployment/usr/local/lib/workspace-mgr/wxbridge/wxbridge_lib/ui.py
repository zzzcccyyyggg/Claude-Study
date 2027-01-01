"""界面层的真实现（设计 23 第 3.2 节第 ① 层、第 7.7、八节）：在通讯区自己的桌面上找微信窗口、截图、OCR、
右键复制、粘贴发送。bridge.py 只经这里碰微信；测试里换成模拟的聊天。

**自动校准**（设计 24 第四节）：微信版本写死（4.1.13.26），窗口放到固定位置和大小，坐标就是固定的。数字来自 D0 在
真微信上量到的（`03-实施/验收记录/微信桥-D0-验收记录.md`，窗口内容区 1000×800）：竖直分隔线 x=320（会话列表和
聊天窗口的分界），水平分隔线 y=80（标题栏下边，即消息区上边）、y=658（消息区和输入区的分界）。管理员手指的 5 个点
（标题 (330,51)、输入框 (611～639,700～712)、搜索 (149～151,48～57)）和分隔线对得上。
自检：标题 OCR 是主控名（容错比对）。自检不过先试着用搜索切到主控对话，再不过就是「需要校准」，桌面上「校准微信桥」
图标走 D0 的人工校准（layout.json 优先于自动的数字）。

**发送并确认、不发两遍**（第八节）：发之前先看一眼气泡；粘贴、回车后看有没有新的自己的气泡——有就算发出去了（字认得
不准也算，免得因为 OCR 认错再发一遍）；没有的话看输入框：字还在就只补一个回车，输入框空了就再等一会儿再看；只有
「没有新气泡、输入框也是空的」才重新粘贴发一次。"""
import io
import os
import time

from . import chat, ocr, seen, x11
from .common import Fail, best_name, group_title_matches, similarity, squash
from .layout import Layout, check_points

# 窗口内容区放在 (10,40)、1000×800：和 D0 诊断一样，D0 量到的数字就是在这个大小下量的
WINDOW = {"x": 10, "y": 40, "w": 1000, "h": 800}
AUTO_POINTS = {
    "title": (330, 51),
    "msg_tl": (324, 84),
    "msg_br": (970, 654),   # 右边留开滚动条（D0 第三轮在 x≈940、976 看到竖线）
    "input": (660, 712),
    "search": (150, 52),
}
LOGIN_WORDS = ("扫码", "二维码", "登录", "scan", "login", "log in", "qr code")
INPUT_NOISE = ("send", "发送", "发送(s)", "send(s)")
SEND_WORDS = ("发送", "发送(s)", "send", "send(s)")   # 输入区右下角的发送按钮（OCR 认出来的字，squash 过）

# 发图片、文件（2026-11-18 真机：图片粘进了输入框，却没发出去，输入框里堆着图）。以前粘贴后固定等 1.5 秒就看输入框，
# 大图片缩略图还没画出来，就当成「没粘上」、不按回车，下一轮又粘一张。现在一直等到缩略图画完、不再变；回车后等输入框空出来
# （微信发出去会清空输入框）；回车不管用就再按一次、再点「发送」按钮；都不行就把输入框清空，说没发出去。
PASTE_POLLS = 30       # 粘贴后最多看这么多次（每次 0.4 秒，共 12 秒）等输入区出现东西、而且不再变
LATE_WAIT = 3.0        # 一直没粘上：再等这么久再清一次输入框（图片迟到也不留在里面，免得跟着下一句话一起发出去）
CLEAR_WAITS = (10.0, 5.0, 5.0)   # 回车、再回车、点「发送」之后各等多久输入框空出来
SHOTS_KEEP = 5         # 没发出去时存下的窗口截图（通讯区 ~/.wxbridge/shots/）最多留几张


def auto_layout(wid, geo):
    check_points(AUTO_POINTS)
    return Layout(wid, geo, dict(AUTO_POINTS))


class WeChatUi:
    def __init__(self, store, contact, sleep=time.sleep, groups=()):
        """contact：一个备注名，或几个备注名的列表（设计 24 D5：一个微信桥认几个号）。
        groups：小号进的群（设计 27 D6-2）：认标题用 group_title_matches（标题带人数），切过去点会话列表，不用搜索框。"""
        self.store, self.sleep = store, sleep
        self.contacts = [contact] if isinstance(contact, str) else list(contact)
        self.groups = list(groups)
        self.contact = self.contacts[0] if self.contacts else None   # 没开私聊（设计 28）时只有群
        self.lay = None
        self._view = None        # (消息区小图, 那时读到的气泡)：画面没变就不用再认一遍字
        self.after_send = None   # 上一次发完以后读到的气泡（主循环拿去记「看过的」，省一遍认字）
        self.problem = None      # 上一次没发出去的原因：{"why": "not-pasted" | "not-sent", "shot": 截图名或 None}
        self.after_snap = None   # 和 after_send 同一时刻的消息区小图（认字**之前**截的）
        self._list_seen = None   # (时间, 会话列表小图, 认出来的行)：unread 刚认过，紧接着切到群时不用再认一遍

    def _is_ours(self, title):
        return best_name(self.contacts, title) is not None or any(group_title_matches(g, title) is not None for g in self.groups)

    def on_chat(self, title, contact=None):
        """标题是不是 contact 的对话（contact 是 None：是我们认的哪个都行）。群要带人数、群名对上（group_title_matches）：
        按私聊的 best_name 认，带人数的标题一律不算，往群里一句话也发不出去。"""
        if contact is None:
            return self._is_ours(title)
        if contact in self.groups:
            return group_title_matches(contact, title) is not None
        return best_name(self.contacts, title) == contact

    # ---------- 窗口和校准 ----------

    def prepare(self):
        wid, _ = x11.find_window()
        if not wid:
            self.lay = None
            return "no-window"
        x11.activate(wid)
        saved = self.store.load("layout.json", default=None)
        want = saved["window"] if saved else WINDOW
        geo = x11.place(wid, want["x"], want["y"], want["w"], want["h"])
        if not geo or (geo["w"], geo["h"]) != (want["w"], want["h"]):
            self.lay = None
            # 掉线时微信只剩一个小小的登录窗口，放不成 1000×800
            return "logged-out" if self._login_screen(geo) else "needs-calibration"
        if saved:
            self.lay = Layout(wid, geo, {k: tuple(v) for k, v in saved["points"].items()})
        else:
            self.lay = auto_layout(wid, geo)
        if self._is_ours(self.title()):
            return None
        if self._login_screen(geo):
            self.lay = None
            return "logged-out"
        return None  # 标题对不上不一定是校准错了，可能只是停在别的对话上：交给主循环切过去

    def _login_screen(self, geo):
        if not geo:
            return False
        box = (geo["x"], geo["y"], geo["x"] + geo["w"], geo["y"] + geo["h"])
        lines, _ = ocr.read(x11.grab(box), offset=box[:2])
        text = " ".join(l["text"] for l in lines).lower()
        return any(w in text for w in LOGIN_WORDS)

    # ---------- 看 ----------

    def _panel(self):
        x0, _ = self.lay.abs("msg_tl")
        x1, y1 = self.lay.abs("msg_br")
        return (x0, self.lay.geo["y"], x1, y1)

    def snapshot(self):
        return x11.tiny(x11.grab(self._panel()))

    def title(self):
        return chat.title_text(self.lay)

    def bubbles(self, group=False):
        """group：现在是群（设计 27 D6-2）：分出发话人、按名字下面那一块判断图片（chat.group_view）。"""
        snap = self.snapshot()
        found, _ = chat.read_bubbles(self.lay, group=group)
        self._view = (snap, found, group)
        return found

    def _now(self, group):
        """发之前看一眼：群按群读（只在群里带参数，私聊照旧调不带参数的，换成假界面的测试也照旧）。"""
        return self._bubbles_now(True) if group else self._bubbles_now()

    def _fresh(self, group):
        return self.bubbles(group=True) if group else self.bubbles()

    def _bubbles_now(self, group=False):
        """画面和上次认字时一样就用上次的（发之前要先看一眼气泡；刚处理完新消息时画面没动，不用再认 3 秒字）。
        上次是按群读的、这次不是（或反过来），不能用：两种读法的气泡不一样。"""
        if self._view is not None and self._view[2] == group and not self.changed(self._view[0], self.snapshot()):
            return self._view[1]
        return self._fresh(group)

    # ---------- 会话列表（几个号时用） ----------

    def _list_box(self):
        x1, _ = self.lay.abs("msg_tl")
        g = self.lay.geo
        return (g["x"] + 56, g["y"] + 72, x1 - 4, g["y"] + g["h"] - 4)

    def list_snapshot(self):
        if self.lay is None:
            return None
        return x11.tiny(x11.grab(self._list_box()))

    def changed(self, a, b):
        if a is None or b is None:
            return a is not b
        return x11.differs(a, b)

    def unread(self, names, groups=()):
        """会话列表里这几个号哪些有未读（头像角上的红点或数字），再加上 groups 里哪些群写着「有人@我」。
        一次截图、一次认字。号在前（按列表里从上到下），群在后。"""
        if self.lay is None or not (names or groups):
            return []
        box = self._list_box()
        img = x11.grab(box)
        lines, _ = ocr.read(img, offset=box[:2])
        self._list_seen = (time.monotonic(), x11.tiny(img), lines)
        return (chat.unread_names(lines, img, box, names) if names else []) + chat.mentioned_names(lines, groups)

    def mouse(self):
        return x11.mouse()

    # ---------- 动 ----------

    def copy(self, bubble):
        """文字返回字符串；图片、文件返回 {"kind": "image", "data"} / {"kind": "file", "path"}；失败返回 None。"""
        return chat.copy_any(self.lay, bubble)

    def switch_to(self, contact):
        try:
            if contact in self.groups:
                if self.lay is None:
                    return False
                if not self.on_chat(self.title(), contact):
                    # 群：点会话列表里那一行（搜索框回车打开的是「搜一搜」，真机 2026-11-19）
                    is_it = lambda t: self.on_chat(t, contact)   # noqa: E731
                    lines = self._recent_list()
                    try:
                        chat.open_from_list(self.lay, contact, is_it, self._list_box(), lines=lines)
                    except Fail:
                        if lines is None:
                            raise
                        # 刚才认的那一屏列表已经变了（行挪了位置）：重新认一遍再点
                        chat.open_from_list(self.lay, contact, is_it, self._list_box())
            else:
                chat.ensure_chat(self.lay, contact, self.contacts)
            return True
        except Fail:
            return False

    def _recent_list(self, fresh=3.0):
        """unread 刚认过的会话列表行：不到 fresh 秒、列表看起来也没变，就拿来用（省一遍认字，约一秒）。用过就作废。"""
        seen, self._list_seen = self._list_seen, None
        if seen is None or time.monotonic() - seen[0] > fresh:
            return None
        if self.changed(seen[1], x11.tiny(x11.grab(self._list_box()))):
            return None
        return seen[2]

    def _input_text(self):
        ix, iy = self.lay.abs("input")
        x0, _ = self.lay.abs("msg_tl")
        x1, _ = self.lay.abs("msg_br")
        box = (x0, iy - 20, x1, self.lay.geo["y"] + self.lay.geo["h"] - 40)
        lines, _ = ocr.read(x11.grab(box), offset=box[:2])
        return " ".join(l["text"] for l in lines if squash(l["text"]) not in INPUT_NOISE)

    def _paste_enter(self, text):
        x11.click(*self.lay.abs("input"))
        x11.key("ctrl+a")
        x11.key("BackSpace")
        x11.clip_set(text)
        x11.key("ctrl+v")
        self.sleep(0.4)
        x11.key("Return")

    def _looks_sent(self, before, after, text):
        """发出去了吗：能和发之前的画面对上，就看对上之后有没有新的自己的气泡；对不上（长消息把旧气泡都顶出去了），
        就看最后一个气泡是不是自己的、字和要发的结尾像不像（长气泡上半截可能在画面外）。"""
        if not after:
            return False
        if before:
            plan = seen.align([seen.slim(b) for b in before], after)
            if plan["how"] in ("overlap", "empty"):
                return any(b["side"] == "R" for b in plan["new"])
        last = after[-1]
        if last["side"] != "R":
            return False
        a, b = squash(last["text"]), squash(text)
        return bool(a) and similarity(a, b[-len(a):]) >= 0.6

    def _media_sent(self, before, after, changed):
        """图片、文件发出去了吗：对得上发之前的画面就看有没有新的自己的气泡（图片、文件卡片按像素认成块，见 bubbles.with_blocks）；
        对不上就要画面变了、最后一个是自己的。"""
        if not after:
            return False
        if before:
            plan = seen.align([seen.slim(b) for b in before], after)
            if plan["how"] in ("overlap", "empty"):
                return any(b["side"] == "R" for b in plan["new"])
        return bool(changed) and after[-1]["side"] == "R"

    def _input_snap(self, box):
        return x11.tiny(x11.grab(box))

    def _clear_input(self, box):
        """清空输入框（字、图片、文件卡片）：Ctrl+A、退格，再来几次，直到输入区不再变。返回清空后的样子。"""
        x11.click(*self.lay.abs("input"))
        x11.key("ctrl+a")
        x11.key("BackSpace")
        self.sleep(0.3)
        snap = self._input_snap(box)
        for _ in range(3):
            x11.key("ctrl+a")
            x11.key("BackSpace")
            self.sleep(0.3)
            now = self._input_snap(box)
            if not x11.differs(snap, now, fraction=0.01):
                return now
            snap = now
        return snap

    def _wait_pasted(self, box, empty):
        """粘贴后等输入区出现东西、并且连着两次一样（缩略图、文件卡片画完了）。出现了返回 True。"""
        last = None
        for _ in range(PASTE_POLLS):
            self.sleep(0.4)
            cur = self._input_snap(box)
            if not x11.differs(empty, cur, fraction=0.01):
                last = None
                continue
            if last is not None and not x11.differs(last, cur, fraction=0.01):
                return True
            last = cur
        return last is not None   # 到时间时有东西、只是还在变：也算粘上了

    def _wait_cleared(self, box, empty, secs):
        """等输入框空出来（回到粘贴前清空的样子）。空了返回 True。"""
        for _ in range(max(1, int(secs / 0.5))):
            self.sleep(0.5)
            if not x11.differs(empty, self._input_snap(box), fraction=0.01):
                return True
        return False

    def _still_typed(self, text):
        """输入框里认出来的字像不像要发的这句话（开头或结尾对得上一半以上）。"""
        left, want = squash(self._input_text()), squash(text)
        if not left or not want:
            return False
        return max(similarity(left, want[:len(left)]), similarity(left, want[-len(left):])) >= 0.5

    def _send_button(self):
        """输入区里「发送」按钮的位置（OCR 找字）。找不到返回 None。"""
        box = chat.input_bbox(self.lay)
        lines, _ = ocr.read(x11.grab(box), offset=box[:2])
        for l in lines:
            if squash(l["text"]).lower() in SEND_WORDS:
                return ((l["x0"] + l["x1"]) // 2, (l["y0"] + l["y1"]) // 2)
        return None

    def _shot(self, why):
        """没发出去时存一张微信窗口的截图（只在通讯区自己的 ~/.wxbridge/shots/，最多 SHOTS_KEEP 张），说原因时告诉他在哪。
        截不了返回 None。"""
        if self.store is None or self.lay is None:
            return None
        try:
            g = self.lay.geo
            img = x11.grab((g["x"], g["y"], g["x"] + g["w"], g["y"] + g["h"]))
            buf = io.BytesIO()
            img.save(buf, "PNG")
            name = "%s-%s-%s.png" % (time.strftime("%Y%m%d-%H%M%S"), why, os.urandom(2).hex())
            self.store.write_bytes("shots", name, data=buf.getvalue())
            folder = os.path.dirname(self.store.path("shots", name))
            for old in sorted(os.listdir(folder))[:-SHOTS_KEEP]:
                os.unlink(os.path.join(folder, old))
            return name
        except Exception:  # noqa: BLE001  截图只是帮着排查，截不了不影响别的
            return None

    def send_file(self, path, media, contact=None):
        """发一个图片或文件（设计 26 第 4.2 节第 5 步）。返回值和 send 一样："sent" / "failed"（确定没发出去，可以再试）/
        "unsure"（可能发出去了，**不要再发**）。self.problem 记着没发出去的原因（not-pasted、not-sent）和截图名。
        剪贴板放好 → 清空输入框 → Ctrl+V → 等输入区出现东西、不再变（没出现就是没粘上：再等一下、清一次输入框，确定没发）
        → 回车 → 等输入框空出来（空了就是微信收下了，再看消息区）；没空就再回车一次、再点「发送」按钮；
        还是没空：确定没发出去，清空输入框（不让它跟着下一句话一起发出去），存一张截图。"""
        self.after_send = None
        self.problem = None
        if self.lay is None or not os.path.isfile(path):
            return "failed"
        x11.activate(self.lay.wid)
        if not self.on_chat(self.title(), contact):
            return "failed"  # 不在收信人的对话上，什么也不发
        group = contact in self.groups
        before = self._now(group)
        box = chat.input_bbox(self.lay)
        empty = self._clear_input(box)
        try:
            chat.put_media(path, media)
        except Fail:
            self.problem = {"why": "not-pasted"}
            return "failed"
        x11.click(*self.lay.abs("input"))
        x11.key("ctrl+v")
        if not self._wait_pasted(box, empty):
            self.sleep(LATE_WAIT)
            self._clear_input(box)
            self.problem = {"why": "not-pasted"}
            return "failed"
        for how, wait in zip(("enter", "enter", "button"), CLEAR_WAITS):
            snap = chat.msg_snapshot(self.lay)
            if how == "button":
                spot = self._send_button()
                if spot is None:
                    break
                x11.click(*spot)
            else:
                x11.key("Return")
            cleared = self._wait_cleared(box, empty, wait)
            changed = chat.wait_change(self.lay, snap, timeout=5.0 if cleared else 0.5)
            if not cleared and not changed:
                continue   # 还在输入框里、消息区也没动：没发出去，换下一个办法
            after = self._fresh(group)
            mine = self._media_sent(before, after, changed)
            if mine or (cleared and changed):
                # 输入框空了、消息区也变了（图片气泡认没认出来都算）；或者认出了新的自己的气泡（输入区还有点不一样，
                # 比如鼠标停在「发送」按钮上它亮着）：微信收下了，不再发第二遍
                self.after_send, self.after_snap = after, (self._view[0] if self._view else None)
                return "sent"
            if cleared:
                return "unsure"
            # 输入框没空、消息区动了却不是自己的（多半是对方来了消息）：接着试下一个办法
        self.problem = {"why": "not-sent", "shot": self._shot("send-file")}
        self._clear_input(box)
        return "failed"

    def send(self, text, contact=None):
        """返回 "sent"（确认发出去了）、"failed"（确定没发出去，可以再试）、"unsure"（可能发出去了，**不要再发**）。
        contact：发给哪个号（几个号时）；None 是只认的那一个（或现在这个对话是我们认的号就行）。"""
        self.after_send = None
        self.problem = None
        if self.lay is None:
            return "failed"
        x11.activate(self.lay.wid)
        if not self.on_chat(self.title(), contact):
            return "failed"  # 不在收信人的对话上，一个字也不发
        group = contact in self.groups
        before = self._now(group)
        snap = chat.msg_snapshot(self.lay)
        self._paste_enter(text)
        changed = chat.wait_change(self.lay, snap)
        after = self._fresh(group)
        if self._looks_sent(before, after, text):
            self.after_send, self.after_snap = after, (self._view[0] if self._view else None)
            return "sent"
        if squash(self._input_text()):
            x11.key("Return")  # 字还在输入框里：回车没按上，只补一个回车，不重新粘贴
            self.sleep(1.5)
            if self._looks_sent(before, self._fresh(group), text):
                return "sent"
            if not squash(self._input_text()):
                return "unsure"
            # 两下回车都没发出去、字还在：点「发送」按钮
            spot = self._send_button()
            if spot is not None:
                x11.click(*spot)
                self.sleep(1.5)
                if self._looks_sent(before, self._fresh(group), text):
                    return "sent"
            if self._still_typed(text):
                # 输入框里一直是这句话：确定没发出去。清掉（不让它跟着下一句话一起发），交给发件箱再试
                self.problem = {"why": "not-sent", "shot": self._shot("send-text")}
                self._clear_input(chat.input_bbox(self.lay))
                return "failed"
            return "unsure"   # 输入区认出来的字不像这句话（可能是界面上的别的字）：不敢说没发，不重发
        self.sleep(1.5)
        if self._looks_sent(before, self._fresh(group), text):
            return "sent"
        if changed:
            return "unsure"  # 画面变了、可又认不出来：可能发出去了，不重发
        # 画面没动、输入框也是空的：确实没发出去（多半是粘贴没成功），再发一次
        snap = chat.msg_snapshot(self.lay)
        self._paste_enter(text)
        chat.wait_change(self.lay, snap)
        return "sent" if self._looks_sent(before, self._fresh(group), text) else "unsure"
