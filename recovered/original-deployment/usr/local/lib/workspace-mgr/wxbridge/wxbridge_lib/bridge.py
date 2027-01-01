"""微信桥的主循环（设计 23 第 3.5、7.1、7.6、八、十一节）：把界面层、第 ② 层、调度层接起来。

只有这个线程碰微信（点鼠标、按键盘、读剪贴板）——一次只做一件事，界面锁就是「只有主循环做界面动作」。
各个目标的线程只往发件箱里放话，由这里按节奏发出去。

界面经 ui 对象（真的在 ui.py，测试里是模拟的聊天）：
    prepare() -> None 或原因（"no-window" "logged-out" "needs-calibration"）
    snapshot() / changed(a, b)       画面比对
    title() -> 标题的 OCR 文字
    bubbles() -> 气泡列表（从上到下，side/text/anchor）
    copy(bubble) -> 原文（字符串）、{"kind": "image"|"file", …}（图片、文件，见 inbound.py）或 None
    switch_to(contact) -> 是否切过去了
    send(text) -> "sent" | "failed"（确定没发出去，可以再试）| "unsure"（可能发出去了，不再发）
    mouse() -> (x, y)

图片和文件（设计 26 D4-2）：气泡带 media（照片、截图）或复制出来是图片、文件的，交给 files（inbound.Inbound）上传到
目标工作区的 in/，再和前后 5 秒内的文字合成一条话（attach.Batcher）。所以每条文字都要先等 5 秒再交给智能体。

每一轮（约 1 秒）：组件开关关了就退出；有人在动鼠标就让 3 秒；画面变了且稳定了就读新气泡、逐条交给第 ② 层；
发件箱里有话、节奏允许就发一条；隔一会儿写一次 status.json。

没连上工作区（blocked 不是 None：还没有 Orca 环境、配置不对……）时也照样跑，状态是 not-ready：
主控发来的话不转给智能体，回一句原因（同一分钟里只回一次）；每隔 RECHECK_EVERY 秒用 recheck() 再看一次，
能连上了就让 run() 以 RELOAD 退出，看守脚本几秒后用新配置重新拉起（看过的气泡已落盘，不会重复处理）。
以前这种情况入口直接退出、每 5 秒重试，屏幕上和微信里都没有任何提示，新装的通讯区看起来就是「不动」。
"""
import time

import os

from . import attach, commands, dispatch, gate, orca_client, outfiles, reply, seen
from .bubbles import split_senders
from .common import best_group, best_name

VERSION = "D5"
PREPARE_EVERY = 30      # 秒：多久重新找一次窗口、放回位置
RETRY_EVERY = 10        # 秒：找不到窗口、掉线、切不回主控时，多久再试一次
STATUS_EVERY = 10       # 秒：多久写一次 status.json
HOLD = 3.0              # 秒：有人动了鼠标，让出这么久（设计 23 第 7.6 节）
SEND_TRIES = 2          # 一条发两次都没确认就放弃（记进状态）
RECHECK_EVERY = 30      # 秒：没连上工作区时，多久再看一次能不能连上
LIST_EVERY = 20         # 秒：几个号时，会话列表没变也隔这么久看一次别的号有没有未读
VISIT_EVERY = 300       # 秒：几个号时，别的号的对话最多隔这么久亲自去看一眼（未读角标没认出来也不会一直漏）
REREAD_EVERY = 60       # 秒：画面看起来没变，空闲时也隔这么久重新读一遍现在这个对话（万一漏看了画面的变化）
TELL_EVERY = 60         # 秒：没连上工作区时，回原因的最短间隔（连发几条只回一次）
RELOAD = 4              # run() 的退出码：配置能用了，请看守脚本重新拉起（和 3「被关掉」区分）
YIELD = 5               # run() 的退出码：诊断或校准要用内存和鼠标，让出来了（yieldlock.py）；看守脚本等锁没了再拉起
OK_STATES = ("running", "paused", "not-ready")
# 主循环的一轮出了意外（界面、认字、截图……）：以前整个进程退出，看守脚本 5 秒后重来——要重新加载认字程序，在等的、
# 正在发的都被打断；坏的那条待发的话每次都让它退出，就一直重启。现在记下来、退避后接着跑；连着出错太多次才退出重来
ERROR_WAITS = (1, 2, 5, 10, 30, 60)
ERRORS_MAX = 30         # 连着这么多轮出错：退出，让看守脚本重新拉起一个干净的进程
CRASHED = 1             # run() 的退出码：连着出错太多次（看守脚本照常隔几秒拉起）
HOUSEKEEP_EVERY = 3600  # 秒：多久收拾一次（删旧的存档、看磁盘）
OLD_DAYS = 30           # held/、outbox/、unsent/ 里超过这么多天的删掉
OLD_KEEP = 200          # 每个目录最多留这么多个最新的
DISK_LOW_MB = 500       # 通讯区家目录所在的磁盘只剩这么多就提醒
DISK_TELL_EVERY = 12 * 3600
INFLIGHT_STALE = 24 * 3600   # 「正在处理」的记号太旧（一天以上）就不提了
GROUP_PER_MINUTE = 3    # 群里每个人一分钟最多交给智能体这么多条（设计 27 第三节第 6 条）；超了这一分钟里只说一次
READ_FIRST = 15         # 秒：切到一个号或群以后，先把它读完再去看别的（见 _switched）；画面一直在动也最多等这么久
PRIME_RETRY = 60        # 秒：第一次去看一个号或群切不过去（群不在会话列表第一屏……），隔这么久再试，不每轮都认一遍列表
NO_FILES = "收到了图片或文件，但这个微信桥没有接上文件通道，没有转过去"
NOT_FETCHED = "这个图片或文件没取到，没有转过去，请重发"  # 界面正常的状态；别的（掉线、找不到窗口……）要隔一会儿重试
# /桥 里「最近的问题」说成人话（状态文件里还是英文词）
NOTE_TEXT = {
    "send-failed": "有话没能发到微信（全文在通讯区 unsent/）",
    "send-unsure": "有话不确定发出去没有",
    "send-dropped": "有话的收信人已不在名单里，没发",
    "lost-alignment": "画面对不上，可能漏了消息",
    "handle-error": "处理消息时出了意外",
    "contacts-bad": "管理页面的微信号名单读不懂，只认了一个号",
    "loop-error": "主循环出了意外（已接着跑）",
    "disk-low": "通讯区的磁盘快满了",
    "restarted": "微信桥处理消息时意外停过（多半是通讯区内存不够被系统停掉）",
}
NO_TEXT = "收到一条认不出内容的消息（表情、语音、名片之类），没有转给智能体。要转的话请发文字、图片或文件"
def prune(folder, now, days=OLD_DAYS, keep=OLD_KEEP):
    """删掉 folder 里超过 days 天的普通文件，再只留最新的 keep 个。目录不在、删不掉都不管。"""
    try:
        names = os.listdir(folder)
    except OSError:
        return
    items = []
    for n in names:
        path = os.path.join(folder, n)
        try:
            st = os.lstat(path)
        except OSError:
            continue
        if not os.path.isfile(path) or os.path.islink(path):
            continue
        items.append((st.st_mtime, path))
    items.sort()
    drop = [p for t, p in items if now - t > days * 86400]
    rest = [p for t, p in items if now - t <= days * 86400]
    drop += rest[:-keep] if len(rest) > keep else []
    for path in drop:
        try:
            os.unlink(path)
        except OSError:
            pass


def free_mb(path):
    """path 所在磁盘还剩多少 MB（普通用户能用的）。看不了返回 None。"""
    try:
        st = os.statvfs(path)
    except OSError:
        return None
    return int(st.f_bavail * st.f_frsize // (1024 * 1024))


def timing_text(t):
    """上一条每一段花了多久，说成人话。"""
    parts = []
    if "read" in t:
        parts.append("认消息 %d 秒" % t["read"])
    if "send" in t:
        parts.append("交给智能体 %d 秒" % t["send"])
    parts.append("回「已开始处理」%d 秒" % t.get("ack", 0))
    return "上一条：" + "、".join(parts)


HANDLE_ERROR = "微信桥处理这条消息时出了意外，没有转给智能体，请重发。一直这样请发 /桥 看状态，把通讯区的 ~/.wxbridge/log 发给开发"


def _word(text):
    """日志只收固定的英文词：异常类名里别的字符去掉。"""
    word = "".join(ch for ch in str(text) if ch.isascii() and (ch.isalnum() or ch == "-"))[:32]
    return word or "unknown"

STATES = {
    "starting": "启动中", "running": "运行中", "paused": "人工模式", "off": "已被管理员关闭",
    "no-window": "找不到微信窗口", "logged-out": "微信已掉线，等你扫码", "needs-calibration": "微信窗口不在原位",
    "wrong-chat": "切不到主控对话", "not-ready": "没连上工作区", "diag": "让给诊断了",
}


class Peer:
    """一个微信号（设计 24 D5）：它自己的对话、目标和当前目标、等确认的、看过的气泡、合并中的一批、调度层（各自的终端和队列）。
    第一个号用微信桥的根目录（和只认一个号时一样，升级不丢状态）；别的号各用 peers/<序号>/。
    kind="group" 是一个群（设计 27 D6-2）：members 是能 @小号 指挥智能体的人，self_name 是小号在群里的名字；
    状态在 peers/g<序号>/，终端是 ext-claude-g<序号>。"""

    def __init__(self, name, store, targets, default_target, dispatcher, outbox, wall, merge_window=attach.WINDOW,
                 prefix="@", base="data/transfer/in", kind="contact", members=(), self_name=None):
        self.name, self.store, self.dispatcher, self.outbox = name, store, dispatcher, outbox
        self.kind, self.members, self.self_name = kind, list(members), self_name
        self.targets = targets if isinstance(targets, dict) else {}
        route = store.load("route.json", default={}) or {}
        # 「最近一次用的目标」只在管理页面上这个号的智能体没改过时沿用。2026-11-18 真机：号已经设成 Codex、保存了，
        # 发来的话还是给了 Claude——route.json 里记着以前用的 claude，盖过了设置。现在 route.json 同时记下当时设置的是哪个
        # （default）；设置变了、或者是没记 default 的旧文件，就以设置为准。设置没变时，/新、@codex 切过去的照旧记得（重启也是）。
        saved = route.get("current") if isinstance(route, dict) and route.get("default") == default_target else None
        self.router = commands.Router(list(targets), default_target, current=saved)
        self.pending = commands.Pending(store.load("pending.json", default=None), clock=wall)
        self.seen = seen.Seen(store)
        self.batch = attach.Batcher(window=merge_window, clock=wall, store=store, prefix=prefix, base=base)
        self.last_seen = None   # 最近一条交给智能体的话是什么时候看到的（算每一段花了多久用）
        # 启动时（管理页面里保存的设置）每个目标的启动命令：/模型 默认 回到它
        self.saved_commands = {t: s.get("command") for t, s in self.targets.items() if isinstance(s, dict)}

    is_group = property(lambda self: self.kind == "group")

    def save(self):
        self.store.save("route.json", data={"current": self.router.current, "default": self.router.default})
        self.store.save("pending.json", data=self.pending.snapshot())


class GroupLimit:
    """群里每个人一分钟最多 per_minute 条（设计 27 第三节第 6 条）。只在内存里（重启后重新算，没关系）。"""

    def __init__(self, clock, per_minute=GROUP_PER_MINUTE):
        self.clock, self.per_minute = clock, per_minute
        self.times = {}
        self.told = {}

    def allow(self, group, who):
        key, now = (group, who.lower()), self.clock()
        recent = [t for t in self.times.get(key, ()) if now - t < 60]
        ok = len(recent) < self.per_minute
        if ok:
            recent.append(now)
        self.times[key] = recent
        return ok

    def tell(self, group, who):
        """超了以后这一分钟里只说一次。"""
        key, now = (group, who.lower()), self.clock()
        if key in self.told and now - self.told[key] < 60:
            return False
        self.told[key] = now
        return True


class Bridge:
    def __init__(self, ui, store, cfg, dispatcher, outbox, control_off=lambda: False,
                 clock=time.monotonic, wall=time.time, sleep=time.sleep, log=lambda *a: None,
                 blocked=None, recheck=None, yield_check=lambda: False, files=None, merge_window=attach.WINDOW,
                 peers=None, config_changed=None, out_files=None, control_mode=lambda: None):
        """blocked：没连上工作区时是 {"why": 固定英文词, "text": 给人看的原因}，这时 cfg 的目标表是空的。
        recheck()：再看一次能不能连上，能就返回 None，不能返回新的 blocked。
        yield_check()：诊断或校准要用（拿着 diag.lock）就返回 True，这一轮让出来退出。
        peers：几个微信号（设计 24 D5，Peer 的列表）；None 是只认 cfg["contact"] 一个号，用传进来的 dispatcher。
        config_changed()：管理页面改了微信号名单就返回 True，这一轮以 RELOAD 退出，看守脚本用新名单重新拉起。
        out_files：outfiles.OutFiles（发文件，设计 26 D4-3）；None 是没有（/取 回「没接上文件通道」）。
        control_mode()：管理页面上「人工模式 / 自动模式」开关写在控制目录里的请求 {"mode": "manual"|"auto", "seq": 整数}，没有是 None。"""
        self.ui, self.store, self.cfg = ui, store, cfg
        self.outbox = outbox
        self.control_off = control_off
        self.control_mode = control_mode
        self.clock, self.wall, self.sleep, self.log = clock, wall, sleep, log
        if peers is None:
            peers = [Peer(cfg["contact"], store, cfg["targets"], cfg["defaultTarget"], dispatcher, outbox, wall,
                          merge_window, cfg.get("refPrefix", "@"), cfg.get("refBase", "data/transfer/in"))]
        self.peers = list(peers)
        self.peer = self.peers[0]
        # 主控：第一个微信号。群的进度、提醒、「只有 OCR 要确认」都发到它的私聊（设计 27：群里只回「已开始处理」和答复）。
        # 没开私聊（设计 28，名单里只有群）就没有主控：这些话不发，**不能**退到第一个群（会把提醒发进群里）
        self.admin = next((p for p in self.peers if not p.is_group), None)
        self.limit = GroupLimit(clock)
        self.group_told = {}        # 群 -> 上次在群里说「没连上工作区」的时间
        self.prime_failed = {}      # 号或群 -> 上次第一次去看它却切不过去的时间
        self.config_changed = config_changed
        self.out_files = out_files
        self.pacer = reply.Pacer(clock=clock)
        self.state = "starting"
        self.prepared_at = None
        self.last_snap = None
        self.mouse_at = None
        self.hold_until = 0.0
        self.status_at = None
        self.send_fails = 0
        self.last_in = self.last_out = None
        self.notes = ["contacts-bad"] if cfg.get("contactsBad") else []  # 给 /桥 和状态文件的最近问题（只有固定的英文词）
        self.blocked, self.recheck = blocked, recheck
        self.yield_check = yield_check
        self.checked_at = clock()
        self.cfg_checked_at = clock()
        self.told_at = None
        self.told = set()
        self.files = files
        self.last_list = None       # 会话列表的小图（几个号时用来发现别的号来了消息）
        self.change_at = None       # 消息区第一次看到变化的时间（还没读完的那一次）
        self.list_checked = None
        self.no_text_at = None
        self.timing = None          # 上一条从看到到回「已开始处理」每一段的秒数（/桥、状态文件里看）
        self.visited = {}
        self.back_to = None         # 兜底去看了别的号、那边没有新消息：回到这个号的对话（它是刚才在说话的人）
        self.handled = False        # 这一遍 process 有没有处理对方的新消息
        self.read_at = None         # 上一次读这个对话的气泡的时间
        self.switched_at = None     # 切到了一个对话、还没读过它（见 _switched）
        self.via_mention = None     # 因为「[有人@我]」切进来的群（读的时候没找到 @ 就告诉主控）
        self.errors = 0             # 主循环连着出错几轮
        self.housekept_at = None
        self.disk_told_at = None
        self._recover_inflight()

    # 这几样都跟着「现在在处理的那个号」走（只认一个号时就是那一个）
    router = property(lambda self: self.peer.router)
    pending = property(lambda self: self.peer.pending)
    seen = property(lambda self: self.peer.seen)
    batch = property(lambda self: self.peer.batch)
    dispatcher = property(lambda self: self.peer.dispatcher)

    def say(self, text):
        """发回给现在这个号。"""
        self.peer.outbox.put(text)

    def _tell(self, text, peer=None, kind=None):
        """给人看的说明（出了意外、发不出去……）：微信号的发给那个号；群的不发进群里，发到主控私聊，开头写是哪个群。"""
        peer = peer or self.peer
        if peer.is_group:
            if self.admin is None:
                self.log("drop", "no-admin")   # 没开私聊：没有主控可说，也不往群里说
                return
            self.admin.outbox.put("[群「%s」] %s" % (peer.name, text), kind=kind)
        else:
            peer.outbox.put(text, kind=kind)

    def _peer_for(self, title):
        """标题是名单里的哪个号或群。微信号按 best_name（标题带人数的一律不算，D6-1）；群按 best_group（要带人数）。"""
        title = title or ""
        name = best_name([p.name for p in self.peers if not p.is_group], title)
        if name is None:
            groups = [p.name for p in self.peers if p.is_group]
            name = best_group(groups, title) if groups else None
        return self._by_name(name)

    def _read(self, peer=None):
        """读现在这个对话的气泡。群里先把每条上方的发话人名字分出来（真机：不分的话名字被当成气泡第一行，
        右键点在名字上，菜单里没有「复制」；@ 也不在第一行了），按名字下面那一块判断是不是图片（ui 按群读）。
        这里再 split_senders 一次不会重复分（分过的不再分），给只会按私聊读的界面兜底。"""
        if (peer or self.peer).is_group:
            return split_senders(self.ui.bubbles(group=True))
        return self.ui.bubbles()

    def _by_name(self, name):
        return next((p for p in self.peers if p.name == name), None)

    # ---------- 状态 ----------

    def paused(self):
        return self.store.exists("pause")

    def _apply_mode_request(self):
        """管理页面详情里的开关：请求的 seq 比上次处理的新，就按它建（manual）或删（auto）pause 文件，记下 seq。
        只认新的：之后桌面图标、/暂停、/继续拨过的，不会被老请求改回去。读不懂的请求当没有。"""
        try:
            req = self.control_mode()
        except Exception:
            return
        if not isinstance(req, dict):
            return
        mode, seq = req.get("mode"), req.get("seq")
        if mode not in ("manual", "auto") or type(seq) is not int or seq < 0:
            return
        done = self.store.load("modeseq.json", default=None)
        last = done.get("seq") if isinstance(done, dict) else None
        if type(last) is int and seq <= last:
            return
        try:
            if mode == "manual":
                self.store.touch("pause")
            else:
                self.store.remove("pause")
            self.store.save("modeseq.json", data={"seq": seq})
        except OSError:
            return  # 没写成就不记 seq，下一轮再来
        self.log("mode", mode)

    def _set(self, state):
        if state != self.state:
            self.log("state", state)
            self.state = state
            self.write_status(force=True)

    def write_status(self, force=False):
        now = self.clock()
        if not force and self.status_at is not None and now - self.status_at < STATUS_EVERY:
            return
        self.status_at = now
        data = {
            "version": VERSION, "state": self.state, "updatedAt": int(self.wall()),
            "why": self.blocked["why"] if self.blocked else None,
            "lastIn": self.last_in, "lastOut": self.last_out, "current": self.router.current,
            "queued": self._queued(), "sendq": len(self.outbox),
            "notes": self.notes[-3:],
            # 现在认几个微信号、几个群；管理页面的名单读不懂时 contactsBad（只认了老办法的那一个）。只有数字和真假，不带名字
            "contacts": sum(1 for p in self.peers if not p.is_group), "groups": sum(1 for p in self.peers if p.is_group),
            "contactsBad": bool(self.cfg.get("contactsBad")),
            # 人工模式开着没有（pause 文件在不在）：掉线等状态会盖住 paused，管理页面的开关要看这一项
            "manual": self.paused(),
            "timing": self.timing,
        }
        self.store.save("status.json", data=data)

    def _unsettled(self):
        """有在等的一批，而且画面变了还没读：这一轮开头先别收尾（新来的可能就是图片的说明）。"""
        if self.state not in OK_STATES or not any(p.batch.waiting() for p in self.peers):
            return False
        if self.last_snap is None:
            return True
        try:
            return self.ui.changed(self.last_snap, self.ui.snapshot())
        except Exception:
            return False

    def _queued(self):
        if len(self.peers) == 1:
            return self.peer.dispatcher.pending_counts()
        out = {}
        for i, p in enumerate(self.peers, 1):
            for target, n in p.dispatcher.pending_counts().items():
                out["%d-%s" % (i, target)] = n  # 不带名字：status.json 里只有序号
        return out

    def _note(self, word):
        self.notes = (self.notes + [word])[-5:]

    def _save_session(self):
        self.peer.save()

    # ---------- 每一轮 ----------

    def tick(self):
        """跑一轮，返回这一轮的状态。"""
        if self.control_off():
            self._set("off")
            return "off"
        self._apply_mode_request()
        if self.yield_check():
            # 诊断或校准要加载自己的认字程序、动鼠标：这里退出，把内存和鼠标让出来（两套一起会把通讯区挤卡）
            self.log("yield")
            self._set("diag")
            return "yield"
        self.flush(hold=self._unsettled())
        now = self.clock()
        if self.blocked and self.recheck and now - self.checked_at >= RECHECK_EVERY:
            self.checked_at = now
            still = self.recheck()
            if not still:
                self.log("reload")
                for p in self.peers:  # 跟谁说过没连上，现在告诉他好了（发件箱落盘，新进程接着发）
                    if p.name in self.told:
                        p.outbox.put("微信桥已经连上工作区，可以发了。没连上那段时间发的话没有转过去，要的话请重发")
                return "reload"
            self.blocked = still
        if self.config_changed is not None and now - self.cfg_checked_at >= RECHECK_EVERY:
            self.cfg_checked_at = now
            if self.config_changed():
                self.log("reload")  # 管理页面改了微信号名单
                return "reload"
        failing = self.state not in OK_STATES
        every = RETRY_EVERY if failing else PREPARE_EVERY
        if self.prepared_at is None or now - self.prepared_at >= every:
            why = self.ui.prepare()
            self.prepared_at = now
            if why:
                self.last_snap = None
                self._set(why)
                self.write_status()
                return why
            if failing:
                self.last_snap = None  # 刚恢复（找到窗口、切回主控……）：重新看一遍画面
        elif failing:
            self.write_status()
            return self.state  # 出问题时隔 RETRY_EVERY 秒再试，不每秒都折腾（掉线时找登录界面要整窗 OCR）
        self._set("paused" if self.paused() else "not-ready" if self.blocked else "running")

        # 有人在用桌面（鼠标不在我们上次放的位置）：让 3 秒，什么也不动
        m = self.ui.mouse()
        if self.mouse_at is not None and m != self.mouse_at:
            self.hold_until = now + HOLD
        self.mouse_at = m
        if now < self.hold_until:
            self.write_status()
            return "hold"

        # 刚切过来、还没读这个对话：先读它，不急着看别的。2026-11-19 真机：两个群差不多同时 @小号，切到第一个群还没读，
        # 下一轮就被第二个群的「[有人@我]」叫走了；第一个群的提示点开就没了，那句话再也没人理
        unread_here = self.switched_at is not None and now - self.switched_at < READ_FIRST
        if len(self.peers) > 1 and not self.paused() and not unread_here and (
                self._prime() or self._other_unread(now) or self._visit_stale(now)):
            self.write_status()
            return self.state

        snap = self.ui.snapshot()
        idle = not len(self.outbox) and not any(p.batch.waiting() for p in self.peers)
        stale = idle and self.read_at is not None and now - self.read_at >= REREAD_EVERY
        if stale:
            self.log("reread")
        if self.last_snap is None or stale or self.ui.changed(self.last_snap, snap):
            if self.change_at is None:
                self.change_at = self.wall()  # 第一次看到画面变了的时间：新消息的到达时间按这个算
            self.sleep(0.5)
            again = self.ui.snapshot()
            if self.ui.changed(snap, again):
                self.last_snap = None  # 还在动，下一轮再看
            else:
                self.last_snap = again
                self.process()
                if self.state not in OK_STATES:
                    return self.state
                self._go_back()
        self.visited[self.peer.name] = now   # 正看着这个号的对话
        self.flush(hold=self.last_snap is None)  # 画面还在动（没读完）：先不收尾
        self.drain()
        self.housekeep()
        self.mouse_at = self.ui.mouse()
        self.write_status()
        return self.state

    def _loop_error(self, exc):
        self.errors += 1
        self.log("loop-error", _word(type(exc).__name__))
        self._note("loop-error")
        self.last_snap = None          # 界面可能停在半截：下一轮从头看
        self.prepared_at = None        # 重新找窗口、放回位置
        if self.errors >= ERRORS_MAX:
            return "crashed"
        self.sleep(ERROR_WAITS[min(self.errors - 1, len(ERROR_WAITS) - 1)])
        try:
            self.write_status(force=True)
        except Exception:  # noqa: BLE001
            pass
        return "error"

    def housekeep(self, force=False):
        """隔一小时收拾一次：held/、outbox/、unsent/ 里太旧的删掉（每个号的目录都收拾）；磁盘快满了告诉每个号（12 小时一次）。"""
        now = self.clock()
        if not force and self.housekept_at is not None and now - self.housekept_at < HOUSEKEEP_EVERY:
            return
        self.housekept_at = now
        for st in {id(x): x for x in [self.store] + [p.store for p in self.peers]}.values():
            for sub in ("held", "outbox", "unsent"):
                prune(os.path.join(st.root, sub), self.wall())
        free = free_mb(self.store.root)
        if free is None or free >= DISK_LOW_MB:
            return
        self._note("disk-low")
        self.log("disk-low")
        if self.disk_told_at is not None and now - self.disk_told_at < DISK_TELL_EVERY:
            return
        self.disk_told_at = now
        for p in self.peers:
            if p.is_group:
                continue   # 不往群里说
            p.outbox.put("通讯区的磁盘快满了（还剩 %d MB）。满了以后微信收不了图片、微信桥存不下消息。请管理员清理一下："
                         "在通讯区桌面的微信里清掉聊天记录里的图片和文件缓存，或者给这台服务器腾出空间" % free, kind="notice")

    def _switched(self, via_mention=None):
        """切到了另一个对话：下一轮重新看画面，读完它之前不去看别的号和群（tick 里的 unread_here）。"""
        self.last_snap = None
        self.switched_at = self.clock()
        self.via_mention = via_mention

    def _prime(self):
        """几个号时，从来没看过的号（刚加进名单）先去它的对话看一眼、把屏上已有的都记成看过的，再回来。
        和只认一个号时第一次启动一样：之前的消息不交给智能体；以后因为未读切过去，就只处理真正新来的。每轮最多一个。"""
        now = self.clock()
        for p in self.peers:
            if p.seen.seq is not None or p is self.peer and self.last_snap is None:
                continue
            if p.name in self.prime_failed and now - self.prime_failed[p.name] < PRIME_RETRY:
                continue
            if not self.ui.switch_to(p.name):
                self.prime_failed[p.name] = now
                self.log("prime-failed")
                return False
            if self._peer_for(self.ui.title()) is p:
                p.seen.commit(p.seen.plan(self._read(p)))
                self.log("prime")
            self.last_snap = None
            return True
        return False

    def _other_unread(self, now):
        """几个号时：会话列表变了（或隔了 LIST_EVERY 秒），看别的号有没有未读，有就切过去。切了返回 True。"""
        snap = self.ui.list_snapshot()
        changed = self.last_list is None or self.ui.changed(self.last_list, snap)
        self.last_list = snap
        if not changed and self.list_checked is not None and now - self.list_checked < LIST_EVERY:
            return False
        self.list_checked = now
        others = [p.name for p in self.peers if p is not self.peer and not p.is_group]
        # 群：只看那一行有没有「[有人@我]」（群里谁说话都有红角标，只有 @小号 的才要切过去）
        groups = [p.name for p in self.peers if p is not self.peer and p.is_group]
        for name in (self.ui.unread(others, groups) if groups else self.ui.unread(others)):
            if self.ui.switch_to(name):
                self.log("switch-unread")
                self._switched(via_mention=name if name in groups else None)
                self.last_list = None
                return True
        return False

    def _visit_stale(self, now):
        """兜底：别的号的新消息只靠会话列表上的红色未读角标发现（OCR 认名字 + 看颜色），认漏了这个号就一直没人理。
        空闲时（没有要发的话、没有在等的一批），哪个号的对话超过 VISIT_EVERY 秒没看过，就切过去看一眼。"""
        if len(self.outbox) or any(p.batch.waiting() for p in self.peers):
            return False
        for p in self.peers:
            if p is self.peer or p.is_group:
                continue   # 群不兜底去看：只等「[有人@我]」，省认字
            last = self.visited.get(p.name)
            if last is None:
                self.visited[p.name] = now   # 刚起来：从现在算
                continue
            if now - last >= VISIT_EVERY:
                self.visited[p.name] = now   # 切不过去也不每轮都试
                # 从群里过来的不回去：群只等「[有人@我]」叫，停在主控私聊里最省事（不然每 5 分钟来回切一次）
                back = None if self.peer.is_group else self.peer.name
                if self.ui.switch_to(p.name):
                    self.back_to = back
                    self.log("switch-visit")
                    self._switched()
                    self.last_list = None
                    return True
                return False
        return False

    def _go_back(self):
        """兜底去看的那个号没有新消息：回到原来的对话，刚才在说话的人下一句不用等未读角标。有新消息就留在这边。"""
        back, self.back_to = self.back_to, None
        if not back or self.handled or self.peer.name == back or self._by_name(back) is None:
            return
        if self.ui.switch_to(back):
            self.log("switch-back")
            self._switched()

    def _wanted(self):
        """不在任何一个号的对话上时，切到哪个号：有话要发给它的优先，不然是第一个。"""
        item = self.outbox.peek()
        if item and item.get("to"):
            p = self._by_name(item["to"])
            if p is not None:
                return p
        return self.peers[0]

    def process(self):
        self.handled = False
        self.read_at = self.clock()
        title = self.ui.title()
        peer = self._peer_for(title)
        if peer is None:
            # 认不出是名单里的哪个号：记下认出来的标题（只在通讯区自己的 ~/.wxbridge/ 里，wxbridge status 会说），
            # 「切不到主控对话」时一眼看出是标题认错了，还是真的停在了别的对话上
            self.store.save("title.json", data={"t": int(self.wall()), "title": (title or "")[:120]})
            if self.paused():
                return
            want = self._wanted()
            if not self.ui.switch_to(want.name):
                self._set("wrong-chat")
                self.prepared_at = self.clock()
                return
            self.last_snap = None  # 切过去了，下一轮重新看
            return
        self.peer = peer
        self.switched_at = None
        via_mention, self.via_mention = self.via_mention, None
        self.visited[peer.name] = self.clock()
        # 这一屏新来的按第一次看到画面变了的时间算到达时间（认字、处理图片要好几秒，不能把这几秒算进间隔里）
        at, self.change_at = (self.change_at or self.wall()), None
        current = self._read(peer)
        plan = self.seen.plan(current)
        if plan["how"] in ("first", "lost"):
            known = list(self.seen.seq or [])
            self.seen.commit(plan)
            if plan["how"] == "lost":
                if peer.is_group:
                    # 热闹的群一下来一整屏很平常：不往群里说。屏上没看过的对方消息照样一条条过（不是名单里的人、没有 @ 的
                    # 不复制，很快）。2026-11-19 真机：以前整屏记成看过、一条不处理，被 @ 的那句也跟着丢了
                    self.log("realign-group")
                    fresh = [b for b in current if b["side"] == "L" and not any(seen.same(b, k) for k in known)]
                    for b in fresh:
                        self._handle_one(peer, b, title, at)
                    if via_mention == peer.name and not any(gate.maybe_at(b.get("text")) for b in fresh):
                        self.log("mention-off-screen")
                        self._tell("有人 @ 了小号，但那句话已经被后面的消息顶出屏幕，没看到。要的话请他再 @ 一次", peer=peer)
                elif self._maybe_missed(current, known):
                    self._note("lost-alignment")
                    self.say("画面对不上，可能漏了消息；没收到「已送达」的请重发")
                else:
                    self.log("realign")
            return
        for i, b in enumerate(plan["new"]):
            if b["side"] == "L":
                # 「正在处理」的记号先落盘，再记成看过的：进程在处理中途被系统停掉（通讯区内存紧时它先被停），
                # 重启后看到记号就告诉他这条可能没转过去。以前这种时候这条话就悄悄没了
                self.peer.store.save("inflight.json", data={"t": int(self.wall()), "text": dispatch.gist(b.get("text") or "")})
            self.seen.commit(plan, i + 1)  # 先记下再处理：宁可漏，不重复
            if b["side"] == "L":
                self._handle_one(peer, b, title, at, marked=True)

    def _handle_one(self, peer, b, title, at, marked=False):
        """处理一个对方的新气泡（已经记成看过的）。marked：「正在处理」的记号已经落盘了。"""
        if not marked:
            self.peer.store.save("inflight.json", data={"t": int(self.wall()), "text": dispatch.gist(b.get("text") or "")})
        self.handled = True
        try:
            if peer.is_group:
                self.handle_group(b, title, at)
            else:
                self.handle(b, title, at)
        except Exception as exc:  # noqa: BLE001  一条消息出意外不能悄悄丢：已经记成看过的，不说就再也没人知道
            self.log("handle-error", _word(type(exc).__name__))
            self._note("handle-error")
            self._tell(HANDLE_ERROR)
            self.last_snap = None  # 界面可能停在半截（右键菜单开着……）：下一轮重新看
        self.peer.store.remove("inflight.json")

    def _recover_inflight(self):
        """上次处理到一半进程就没了（记号还在）：告诉那个号这条可能没转过去，请他重发。"""
        for p in self.peers:
            mark = p.store.load("inflight.json", default=None)
            if mark is None:
                continue
            p.store.remove("inflight.json")
            if not isinstance(mark, dict) or not isinstance(mark.get("t"), int) or self.wall() - mark["t"] > INFLIGHT_STALE:
                continue
            self._note("restarted")
            self.log("inflight-lost")
            what = "「%s」" % mark["text"] if isinstance(mark.get("text"), str) and mark["text"] else "一条消息"
            self._tell("微信桥处理%s%s时意外停了（多半是通讯区内存不够，被系统停掉了），已经重新起来。"
                       "这条可能没有转给智能体，需要的话请重发" % ("群里的" if p.is_group else "你的", what), peer=p, kind="notice")

    @staticmethod
    def _maybe_missed(current, known):
        """对不上的这一屏里，有没有可能是新来的对方气泡：最上面那个（可能只露出半截）不算，别的对方气泡都在看过的里面就没有。
        2026-11-17 真机：智能体的长答复分几段发，一段就有一屏高，把看过的气泡全顶出去，画面里只剩自己的气泡，
        于是每发一段就回一句「画面对不上，可能漏了消息」（一次答复回了 4 句）。这种时候不会漏对方的消息，不用说。"""
        for b in current[1:]:
            if b["side"] == "L" and not any(seen.same(b, k) for k in known):
                return True
        return False

    def _relocate(self, bubble):
        """复制失败以后，画面可能刚滚过（复制时又来了新消息）：等一下，按字找回这个气泡的新位置。找不到返回 None。"""
        self.sleep(1.0)
        found = [b for b in self._read() if b["side"] == "L" and seen.same(b, bubble)]
        return found[-1] if found else None

    def flush(self, force=False, hold=False):
        """每个号收尾到时间的那一批，交给它的调度层。窗口是 0（测试里）时马上收尾。
        hold：画面上有还没读的变化（可能就是图片的说明），先不收尾，只有到了最长时间才收。"""
        for p in self.peers:
            for target, text in p.batch.take(force=force or p.batch.window <= 0, hold=hold and not force):
                p.dispatcher.submit(target or p.router.current, text, seen=p.last_seen)

    def receive(self, att, at):
        """一个图片或文件：上传，成功就放进这一批，失败回一句（不带名字）。"""
        got = self.files.receive(att) if self.files is not None else {"ok": False, "why": "not-configured",
                                                                       "text": NO_FILES}
        if got["ok"]:
            self.log("file-in", got.get("kind", "file"))
            outfiles.record(self.peer.store, "in", got["name"], "received", self.wall)
            # 从处理完（已经上传）算起等说明：右键复制、上传要好几秒，按看到图片的时间算，说明还没读到就过期了
            self.batch.add_file(got["name"], max(at, self.wall()))
        else:
            self.log("file-in-failed", got["why"])
            self.say(got["text"])

    def handle(self, bubble, title, at=None):
        paused = self.paused()
        if self.blocked and not paused:
            # 没连上工作区：不转、不复制原文，回一句原因。连发几条只回一次
            self.last_in = int(self.wall())
            self.log("drop", "not-ready")
            now = self.clock()
            if self.told_at is None or now - self.told_at >= TELL_EVERY or self.peer.name not in self.told:
                self.told_at = now
                self.told.add(self.peer.name)
                self.say("微信桥还没连上工作区，这条没有转过去：%s" % self.blocked["text"])
            return
        at = self.wall() if at is None else at
        copied = None if paused else self.ui.copy(bubble)
        if copied is None and bubble.get("media") and not paused:
            self.sleep(1.5)  # 图片可能还在加载：再试一次
            copied = self.ui.copy(bubble)
            if copied is None:
                # 照片、截图复制不出来：不把图里认出来的字当成你说的话（2026-11-17 真机就是这样被当成了文字）
                self.last_in = int(self.wall())
                self.log("file-in-failed", "not-fetched")
                self.say(NOT_FETCHED)
                return
        if copied is None and not paused and not bubble.get("media"):
            # 2026-11-17 真机：先发一句话、紧接着发一张图，复制那句话时图片到了、画面往上滚，右键点空了，
            # 这句话就成了「只有 OCR、回 /确认」，没能和图片合成一条。重新找到它再复制一次
            again = self._relocate(bubble)
            if again is not None:
                copied = self.ui.copy(again)
        if isinstance(copied, dict):
            self.last_in = int(self.wall())
            self.receive(copied, at)
            return
        cand = {"side": "L", "title": title, "ocr": bubble["text"], "copied": copied}
        if copied is not None and bubble.get("lines") == []:
            # 按像素补出来的块（没认出字）复制出来却是文字：没有 OCR 可以核对，按「只有一个来源」处理，给你看、回 /确认 才发
            cand.update(ocr=copied, copied=None)
        # 第 ② 层按这个号的名字认；/停、/状态 后面可以跟群名
        cfg = dict(self.cfg, contact=self.peer.name, groups=[p.name for p in self.peers if p.is_group])
        acts = gate.incoming(cand, cfg, self.router, self.pending, paused=paused)
        if acts == [("retry",)]:
            again = self.ui.copy(bubble)
            if isinstance(again, dict):
                self.last_in = int(self.wall())
                self.receive(again, at)
                return
            cand.update(copied=again, retried=True)
            acts = gate.incoming(cand, cfg, self.router, self.pending, paused=paused)
        self.last_in = int(self.wall())
        for act in acts:
            self.apply(act, at)
        self._save_session()

    # ---------- 群（设计 27 D6-2） ----------

    def handle_group(self, bubble, title, at=None):
        """群里一个新的对方气泡。便宜的先看：发话人不在名单里、是图片文件、字里连 @ 都没有的，不右键复制，直接记成看过的。
        名单里的人 @小号 的才复制原文，交给第 ② 层（gate.group_incoming）定。"""
        g = self.peer
        self.last_in = int(self.wall())
        who = gate.member_of(g.members, bubble.get("sender"))
        if who is None:
            self.log("drop", "not-member" if bubble.get("sender") else "no-sender")
            return
        if bubble.get("lines") == []:
            self.log("drop", "group-media")   # 没有字的块（照片、文件卡片）：群里的图片、文件默认不收（设计 27 已定的第 6 条）
            return
        if not gate.maybe_at(bubble.get("text")):
            self.log("drop", "no-at")
            return
        if self.paused():
            self.log("drop", "paused")
            return
        if self.blocked:
            self.log("drop", "not-ready")
            now = self.clock()
            if g.name not in self.group_told or now - self.group_told[g.name] >= TELL_EVERY:
                self.group_told[g.name] = now
                g.outbox.put("%s：微信桥还没连上工作区，这条没有转过去，等一会儿再发" % who)
            return
        at = self.wall() if at is None else at
        copied = self.ui.copy(bubble)
        if copied is None:
            again = self._relocate(bubble)
            if again is not None:
                copied = self.ui.copy(again)
        # 是不是图片，以右键复制出来的为准（和私聊一样）：复制出文字就是一句话，哪怕按像素看像图片。
        # 4.11.22 只看像素就扔，群里每条文字都被当成了图片（名字和气泡被头像连成一块，见 bubbles.relabel_media）
        if isinstance(copied, dict):
            self.log("drop", "group-media")
            return
        if copied is None and bubble.get("media"):
            self.log("drop", "group-media")   # 像图片、又复制不出来：不把图里认出来的字当成话，也不去问主控
            return
        cand = {"side": "L", "title": title, "ocr": bubble["text"], "copied": copied, "sender": bubble.get("sender")}
        cfg = {"group": g.name, "members": g.members, "self": g.self_name}
        acts = gate.group_incoming(cand, cfg)
        if acts == [("retry",)]:
            again = self.ui.copy(bubble)
            cand.update(copied=again if isinstance(again, str) else None, retried=True)
            acts = gate.group_incoming(cand, cfg)
        if any(a[0] != "drop" for a in acts) and not self.limit.allow(g.name, who):
            self.log("drop", "rate")
            if self.limit.tell(g.name, who):
                g.outbox.put("%s：说得太快了，这条没收，过一分钟再发" % who)
            return
        for act in acts:
            self.apply_group(act, at)

    def apply_group(self, act, at=None):
        g = self.peer
        kind = act[0]
        if kind == "drop":
            self.log("drop", act[1])
        elif kind == "reply":
            g.outbox.put(act[1])
        elif kind == "forward":
            who, body = act[1], act[2]
            g.last_seen = self.wall() if at is None else at
            # 群不收图片文件，不用等着合成一条：直接进这个群自己的队列。交给智能体的话带发话人
            g.dispatcher.submit(g.router.current, "%s：%s" % (who, body), seen=g.last_seen, sender=who)
            self.log("group-forward")
        elif kind == "confirm":
            # 只有 OCR：不在群里问，回到主控私聊里问（设计 27 第二节）。主控回 /确认 才交给这个群的智能体
            who, body = act[1], act[2]
            if self.admin is None:
                # 没开私聊（设计 28）：没人能 /确认，只认出来的字不交给智能体
                self.log("drop", "group-ocr-no-admin")
                return
            replaced = self.admin.pending.put("%s：%s" % (who, body), None, group=g.name, sender=who)
            self.admin.save()
            self.admin.outbox.put("群「%s」里 %s 的这句话没能复制到原文，我认出来的是：\n%s\n回 /确认 才交给这个群的智能体，"
                                  "10 分钟内有效%s" % (g.name, who, body, "（替换了上一条等确认的）" if replaced else ""))
            self.log("group-confirm")

    def apply(self, act, at=None):
        kind = act[0]
        if kind == "drop":
            self.log("drop", act[1])
            if act[1] == "no-text" and not self.paused():
                # 对方发来的气泡里认不出字、也复制不出东西（表情、语音、名片……）：以前什么也不回。一分钟里最多说一次
                now = self.clock()
                if self.no_text_at is None or now - self.no_text_at >= TELL_EVERY:
                    self.no_text_at = now
                    self.say(NO_TEXT)
        elif kind == "reply":
            self.say(act[1])
        elif kind == "forward":
            self.peer.last_seen = self.wall() if at is None else at
            # 先放进这一批：5 秒内来了图片或文件就合成一条（attach.py）
            self.batch.add_text(act[1], act[2], self.wall() if at is None else at)
        elif kind == "command":
            self.flush(force=True)  # 命令之前的话先交出去，先后不乱
            self.command(act[1], act[2])
        elif kind == "group-forward":
            # 主控对群里那句只有 OCR 的话回了 /确认：交给那个群的智能体
            g = self._by_name(act[1])
            if g is None or not g.is_group:
                self.say("群「%s」已经不在名单里了，那句话没有转过去" % act[1])
                return
            g.dispatcher.submit(g.router.current, act[3], seen=self.wall() if at is None else at, sender=act[2] or None)
            self.say("已交给群「%s」的智能体，答复会发到群里" % g.name)

    def command(self, name, arg):
        cur = self.router.current
        group = self._by_name(arg) if name in ("stop", "status") and arg else None
        if group is not None and group.is_group:
            # /停 群名、/状态 群名（设计 27：群里不认命令，管理命令只在主控私聊里用，带群名）
            d, target = group.dispatcher, group.router.current
            self.say("群「%s」：%s" % (group.name, d.stop(target) if name == "stop" else d.status(target)))
            return
        if name == "list":
            self.say(self.dispatcher.listing(cur))
        elif name == "status":
            self.say(self.dispatcher.status(cur))
        elif name == "stop":
            self.say(self.dispatcher.stop(cur))
        elif name == "pause":
            # 先把这句话发出去再进人工模式（人工模式下不发任何东西）
            self.ui.send("已暂停：微信桥只看不动，发 /继续 恢复")
            self.store.touch("pause")
            self._set("paused")
        elif name == "resume":
            self.store.remove("pause")
            if self.blocked:
                self._set("not-ready")
                self.say("已恢复。不过微信桥还没连上工作区，发的话转不过去：%s" % self.blocked["text"])
            else:
                self._set("running")
                self.say("已恢复，微信桥接着工作")
        elif name == "bridge":
            self.say(self.summary())
        elif name == "model":
            self.say(self._model(cur, arg))
        elif name == "get":
            # /取 [名字]：工作区 out/ 里的文件发给你（不带名字列出最近的）。走 ssh 要一两秒，交给发文件的线程做，它一定回话
            if self.out_files is None:
                self.say("这个微信桥没有接上文件通道，取不了文件")
            else:
                self.out_files.request(self.peer, arg)
        elif name == "files":
            self.say(outfiles.records_text(self.peer.store, self.wall))
        else:
            # 第 ② 层认了、这里没有的命令：以前什么也不回（/取、/文件 就是这样不声不响的）
            self.log("command-unknown")
            self.say("这个命令微信桥还不会做。发 /帮助 看能用的命令")

    def _model(self, target, arg):
        """/模型 <模型> [强度]：关掉这个号现在的会话，下一条消息按新模型和强度新开一个。
        改的是这一次运行；微信桥重启后回到管理页面里保存的设置。"""
        spec = self.peer.targets.get(target)
        if not isinstance(spec, dict):
            return "没有这个目标。"
        agent = spec.get("agent") or target
        if agent not in orca_client.EFFORTS:
            agent = "claude"
        usage = self._model_usage(agent)
        if not (arg or "").strip():
            return "现在是：%s。%s" % (spec.get("command") or agent, usage)
        parts = arg.split()
        if len(parts) == 1 and parts[0].lower() in ("默认", "default"):
            return self._relaunch(target, self.peer.saved_commands.get(target) or orca_client.agent_command(agent),
                                  "已回到管理页面里的设置：%s。")
        if len(parts) > 2 or not orca_client.MODEL_RE.fullmatch(parts[0]):
            return ("模型名只能有字母、数字、点、下划线、连字符，中间不能有空格，例如 opus、gpt-6.2-astra。%s" % usage)
        # 大小写不论（真机照着界面上的「GPT-6.2-Astra」写，Codex 不认）：一律换成小写
        model = orca_client.norm_model(parts[0])
        effort = parts[1].lower() if len(parts) == 2 else None
        if effort is not None and effort not in orca_client.EFFORTS[agent]:
            who = "Claude" if agent == "claude" else "Codex"
            return "「%s」没有「%s」这个强度。%s" % (who, parts[1], usage)
        lowered = "（模型名按小写：%s）" % model if model != parts[0] else ""
        return self._relaunch(target, orca_client.agent_command(agent, model, effort), "已换成 %s" + lowered + "。")

    def _relaunch(self, target, command, done):
        got = self.dispatcher.relaunch(target, command)
        if got == "busy":
            return "「%s」正在处理，或还有排队的消息。先等它处理完，或发 /停，再换模型。" % target
        self.peer.targets[target]["command"] = command
        if got == "close-failed":
            return "新命令已经记下（%s），但旧会话没关掉。过一会儿再发一次 /模型。" % command
        return (done % command + "这个会话已关掉，下一条消息按新模型和强度新开一个，之前的对话不带过去。"
                "微信桥重启后回到管理页面里保存的设置。")

    def _model_usage(self, agent):
        who = "Claude" if agent == "claude" else "Codex"
        efforts = "、".join(orca_client.EFFORTS.get(agent, ()))
        example = "gpt-6.2-astra high" if agent == "codex" else "opus high"
        return ("用法：/模型 <模型> [强度]。%s 的强度可以是 %s。例如 /模型 %s；/模型 默认 回到管理页面里的设置"
                % (who, efforts, example))

    def _seen_after_send(self, to):
        """发完以后界面层已经认过一遍字（确认发出去了）：新出现的全是自己的气泡，就直接记进「看过的」，下一轮不用为了
        自己刚发的这条再认一遍字（每发一条省三秒左右）。新出现的里有对方的，就不记，留给下一轮照常处理。"""
        view = getattr(self.ui, "after_send", None)
        peer = self._by_name(to) if to else self.peer
        if not view or peer is not self.peer:
            return
        if peer.is_group:
            view = split_senders(view)   # 和读群时一样分出发话人，才对得上记下的
        plan = self.seen.plan(view)
        if plan["how"] == "overlap" and all(b["side"] == "R" for b in plan["new"]):
            self.seen.commit(plan)
            # 比对的基准要用**认这些字之前**截的那张小图，不能现在再截一张：认字要三秒左右，这期间你刚好回了一句的话，
            # 新截的图里有它、记下的气泡里没有，下一轮「画面没变」就再也不读它了——直到下一条消息把画面又变了一次
            # （2026-11-18 真机：答复刚到就回「是6.2吗」，没反应；几分钟后发「你好」，两条才一起处理）
            self.last_snap = getattr(self.ui, "after_snap", None)   # 没有就是 None：下一轮重新读一遍，不会漏
            self.read_at = self.clock()

    def summary(self):
        def ago(t):
            return "还没有" if not t else "%d 分钟前" % int((self.wall() - t) // 60)
        queued = self.dispatcher.pending_counts()
        return "微信桥：%s；当前目标 %s；排队 %s；待发回 %d 条；上次收到 %s，上次发出 %s%s%s" % (
            STATES.get(self.state, self.state), self.router.current,
            "、".join("%s %d" % (t, n) for t, n in queued.items()), len(self.outbox),
            ago(self.last_in), ago(self.last_out),
            "；最近的问题：" + "、".join(NOTE_TEXT.get(n, n) for n in self.notes[-3:]) if self.notes else "",
            "；" + timing_text(self.timing) if self.timing else "")

    def drain(self):
        """发件箱里有话、节奏允许，就发一条。人工模式下不发。"""
        if self.state not in ("running", "not-ready") or self.paused():
            return
        item = self.outbox.peek()
        if not item or self.pacer.wait() > 0:
            return
        try:
            self._drain_one(item)
        except Exception as exc:  # noqa: BLE001  发这一条时出了意外：不能让它每次都把微信桥弄停（以前会一直重启）
            self.log("send-error", _word(type(exc).__name__))
            self.last_snap = None
            if item.get("kind") == "file":
                self._file_crashed(item)
            else:
                self._send_failed(item, "error")

    def _file_crashed(self, item):
        self.send_fails += 1
        if self.send_fails < SEND_TRIES:
            return
        self.outbox.done(item["id"])
        self.send_fails = 0
        outfiles.drop_staged(item.get("path"), os.path.join(self.store.root, "xfer", "out"))
        self._note("send-failed")
        name = item.get("text") or "文件"
        peer = self._by_name(item.get("to")) if item.get("to") else self.peer
        if peer is not None:
            outfiles.record(peer.store, "out", name, "failed", self.wall)
            self._tell("文件「%s」发的时候微信桥出了意外，没有发。稍后发 /取 %s 再试" % (name, name), peer=peer, kind="notice")

    def _drain_one(self, item):
        to = item.get("to")
        if to is None and len(self.peers) > 1:
            # 没写收信人（4.11.6 以前只认一个号时放进来的）：几个号时不知道该发给谁，不能发进碰巧开着的那个对话
            self.outbox.done(item["id"])
            self._note("send-dropped")
            self.log("send-dropped", "no-recipient")
            return
        if to is not None and self._by_name(to) is None:
            # 收信人已经不在名单里（管理页面上删掉了）：不发。以前只认一个号时不看收信人，会把给别人的话发进剩下那个号的对话
            self.outbox.done(item["id"])
            self._note("send-dropped")
            self.log("send-dropped", "not-listed")
            return
        here = self._peer_for(self.ui.title()) if to is not None else None
        if to is not None and (here is None or here.name != to):
            # 发之前先切到收信人的对话；切不过去就算这次没发出去，下一轮再试
            if not self.ui.switch_to(to):
                if item.get("kind") == "file":
                    self.send_fails += 1
                    if self.send_fails >= SEND_TRIES:
                        self._file_switch_failed(item, to)
                    return
                self._send_failed(item, "switch")
                return
            self._switched()
        if item.get("kind") == "file":
            self.pacer.sent()
            self._send_file(item, to)
            return
        got = self.ui.send(item["text"], to) if to is not None else self.ui.send(item["text"])
        self.pacer.sent()
        if got == "sent" and item.get("times"):
            self._timed(item["times"])
        if got == "sent":
            self.outbox.done(item["id"])
            self.send_fails = 0
            self.last_out = int(self.wall())
            self._seen_after_send(to)
            return
        if got == "unsure":
            # 可能已经发出去了：不再发，免得你收到两遍
            self.outbox.done(item["id"])
            self.send_fails = 0
            self._note("send-unsure")
            self.log("send-unsure")
            return
        self._send_failed(item, "ui")

    def _timed(self, times):
        """一条话从微信桥看到它，到「已开始处理」发出去，每一段花了多久。慢的时候 /桥 一看就知道慢在哪：
        read 认消息（截图、认字、右键复制）；send 排队 + 交给智能体（orca 核对画面、等空闲、等它开始）；ack 在微信里发这句回话
        （答复先到、「已开始处理」没发的，是到答复发出去为止）。"""
        if not isinstance(times, dict):
            return
        now = self.wall()
        if times.get("early") is True and isinstance(times.get("queued"), (int, float)):
            # 收下就回的（dispatch._early_ack）：没有「交给智能体」这一段，ack 从收下算
            got = {"ack": now - times["queued"]}
            start = times["queued"]
        elif isinstance(times.get("started"), (int, float)):
            got = {"send": times["started"] - (times.get("queued") or times["started"]), "ack": now - times["started"]}
            start = times.get("queued") or times["started"]
        else:
            return
        if isinstance(times.get("seen"), (int, float)):
            got["read"] = start - times["seen"]
        self.timing = {k: max(0, int(round(v))) for k, v in got.items()}
        self.timing["at"] = int(now)
        self.log("timing", *("%s-%d" % (k, self.timing[k]) for k in ("read", "send", "ack") if k in self.timing))

    def _send_file(self, item, to):
        """发件箱里的一个文件（outfiles 放进来的）。每种结局都给收信人一句话；暂存的那一份发完就删。"""
        peer = self._by_name(to) if to else self.peer
        name = item.get("text") or "文件"
        path = item.get("path")
        if not (isinstance(path, str) and os.path.isfile(path)):
            got = "missing"
        else:
            got = self.ui.send_file(path, item.get("media", "file"), to) if to is not None else \
                self.ui.send_file(path, item.get("media", "file"))
        if got == "failed":
            self.send_fails += 1
            if self.send_fails < SEND_TRIES:
                return
        self.outbox.done(item["id"])
        self.send_fails = 0
        outfiles.drop_staged(path, os.path.join(self.store.root, "xfer", "out"))
        store = peer.store if peer is not None else self.store
        if got == "sent":
            self.last_out = int(self.wall())
            self.log("file-out-sent")
            outfiles.record(store, "out", name, "sent", self.wall)
            self._seen_after_send(to)
            return
        status = "unsure" if got == "unsure" else "failed"
        self._note("send-unsure" if got == "unsure" else "send-failed")
        self.log("file-out-" + status)
        outfiles.record(store, "out", name, status, self.wall)
        if peer is None:
            return
        if got == "unsure":
            text = "文件「%s」不确定发出去没有（微信界面没确认）。没收到的话发 /取 %s" % (name, name)
        elif got == "missing":
            text = "文件「%s」在通讯区的暂存不见了，没有发。发 /取 %s 再取一次" % (name, name)
        else:
            text = "文件「%s」没能发到微信（%s）。稍后发 /取 %s 再试" % (name, self._ui_problem(), name)
        self._tell(text, peer=peer, kind="notice")

    def _file_switch_failed(self, item, to):
        """切不到收信人的对话：文件不发，告诉他（说明本身走普通的发件流程，切不过去也会照样失败、不再补）。"""
        self.outbox.done(item["id"])
        self.send_fails = 0
        outfiles.drop_staged(item.get("path"), os.path.join(self.store.root, "xfer", "out"))
        name = item.get("text") or "文件"
        self._note("send-failed")
        self.log("file-out-failed")
        peer = self._by_name(to)
        outfiles.record(peer.store, "out", name, "failed", self.wall)
        self._tell("文件「%s」没能发到微信（切不到这个对话）。稍后发 /取 %s 再试" % (name, name), peer=peer, kind="notice")

    def _ui_problem(self, default="粘贴不进输入框，或者切不到这个对话"):
        """界面层说的没发出去的原因（ui.problem），说成人话；有截图就说在哪。"""
        problem = getattr(self.ui, "problem", None)
        why = problem.get("why") if isinstance(problem, dict) else None
        if why == "not-pasted":
            return "粘贴不进微信的输入框"
        if why == "not-sent":
            shot = problem.get("shot")
            return "粘进了输入框，但按回车、点「发送」都没发出去，已经从输入框里清掉了%s" % (
                "；当时的画面存在通讯区的 ~/.wxbridge/shots/%s" % shot if shot else "")
        return default

    def _send_failed(self, item, why):
        """一条话发了 SEND_TRIES 次都没确认发出去：不再发它。以前到这里就悄悄丢了（只在 /桥 的「最近的问题」里有个词），
        你只看到「已开始处理」、答复再也不来。现在全文存进通讯区的 unsent/，再给收信人补一句短的说明（说明本身发不出去就不再补，
        免得越补越多）。"""
        self.send_fails += 1
        if self.send_fails < SEND_TRIES:
            return
        self.outbox.done(item["id"])
        self.send_fails = 0
        self._note("send-failed")
        self.log("send-failed", why)
        if item.get("kind") in ("ack", "notice"):
            return
        name = "%s-%s.txt" % (time.strftime("%Y%m%d-%H%M%S", time.localtime(self.wall())), item["id"][:6])
        try:
            self.store.write_text("unsent", name, text=item["text"])
            where = "全文存在通讯区的 ~/.wxbridge/unsent/%s" % name
        except OSError:
            where = "全文也没能存下来"
        text = "有一条答复发到微信时没能确认发出去（%s），%s。发 /桥 看微信桥的状态" % (
            "切不到这个对话" if why == "switch" else "发的时候微信桥出了意外" if why == "error"
            else self._ui_problem("微信界面没反应"), where)
        peer = self._by_name(item.get("to")) if item.get("to") else self.peer
        if peer is not None:
            self._tell(text, peer=peer, kind="notice")

    def run(self, every=1.0):
        """一直跑到组件开关关掉。返回退出码：3 表示被管理员关掉（和入口的约定一致）。"""
        for p in self.peers:
            p.dispatcher.start()
        if self.out_files is not None:
            self.out_files.start()
        try:
            while True:
                try:
                    got = self.tick()
                    self.errors = 0
                except Exception as exc:  # noqa: BLE001  一轮出了意外：记下来、退避，接着跑（见 ERROR_WAITS）
                    got = self._loop_error(exc)
                if got == "off":
                    return 3
                if got == "reload":
                    return RELOAD
                if got == "yield":
                    return YIELD
                if got == "crashed":
                    return CRASHED
                self.sleep(every)
        finally:
            self.flush(force=True)  # 还在等的一批先交进队列（队列落盘，重启后照常发），不等下次启动
            for p in self.peers:
                p.dispatcher.shutdown()
            if self.out_files is not None:
                self.out_files.shutdown()
            self.write_status(force=True)
