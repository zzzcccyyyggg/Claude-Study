"""发文件（设计 26 第 4.2 节，D4-3）：智能体放进目标工作区 `~/data/transfer/out/` 的文件，发回给微信里要它的那个人。

跑在自己的线程里（xfer 要走 ssh，一次一两秒，不能卡住主循环），只做到「拉下来、暂存、放进发件箱」；
真正在微信里粘贴、回车、确认发出去，是主循环（bridge.drain → ui.send_file）的事。

**发给谁**（管理员 2026-11-18：「不要出现找错人」）：几个微信号共用同一个工作区、同一个 out/。
- 只认一个号：都发给它；
- 几个号：看文件的修改时间落在谁的「交给智能体 → 答复回来」里（dispatch.Dispatcher.active_at）。
  正好一个人 → 发给他；不止一个人 → **不猜**，告诉这几个人「分不清是给谁的，要的话发 /取 名字」；
  一个都没有（管理员自己放的、智能体在微信以外干的活）→ 不发，谁要谁 /取。
- `/取 <名>` 是本人明确要的：发给发这条命令的人。
- **答复里写了 out/ 里的文件**（`data/transfer/out/<名>`）：发给收这条答复的人，不看文件是什么时候写的。
  2026-11-18 真机：Codex 答「我会把之前画好的链路图用 PNG 原图发给你 … (data/transfer/out/微信与智能体消息链路.png)」，
  图是**以前**画好的（修改时间不在这次里，或者第一次启动时已经在 out/ 里、记成了发过的），按时间认人就一直没发。
  同一个人 10 分钟内收到过一样的内容就不再发；一条答复提到的超过 3 个就不一个个发，列出来让他 /取；
  写了 `transfer/out/<名>` 可 out/ 里没有这个文件，也告诉他（多半是放到别处了）。

**每种结局都要有回话**（「不要出现不回答」）：名字像密钥文件、内容像有口令、类型不收、太大、要 /确认、取了三次都没取到，
都回给收信人一句；主循环发不出去、不确定发没发出去，也回一句（bridge._file_done）。

**不发两遍**：发过的记在 sent.json（outbox.Ledger：名字、大小、修改时间、sha256）；第一次启动时 out/ 里已有的都记成发过的，
不把旧文件一股脑发出去。只是 touch 了（内容一样）不重发；内容改了的同名文件算新的。

**不碰工作区**：只 ls、get，不改、不删 out/ 里的任何东西。暂存在通讯区 `~/.wxbridge/xfer/out/<编号>/<原名>`
（微信里显示的文件名就是这个原名），发完就删，最多留 24 小时。
"""
import os
import queue
import re
import shutil
import threading
import time
import urllib.parse
import uuid

from . import fileguard
from .outbox import Ledger, Scanner
from .xfer_client import XferError, sha256

POLL_EVERY = 10        # 秒：多久看一次 out/
BACKOFF = (10, 30, 60, 120, 300)
GET_TRIES = 3          # 自动发时，一个文件取几次都没取到就不再取（告诉收信人用 /取）
LIST_MAX = 10
STAGE_KEEP = 24 * 3600
RECORDS_KEEP = 30
MENTION_MAX = 3        # 一条答复里提到的 out/ 文件最多自动发几个（再多就列出来让他 /取）
MENTION_AGAIN = 600    # 秒：同一个人这么久以内收到过一样的内容，答复里再提到也不重发
GOT_KEEP = 100         # 每个号记住最近发给他的这么多个文件（名字、sha256、时间）

WHY = {
    "not-configured": "文件通道没打开（管理页面里这个通讯区的「文件通道」开关）",
    "unreachable": "文件通道暂时不通",
    "timeout": "文件通道超时",
    "not-found": "工作区 out/ 里已经没有这个文件了",
    "too-big": "文件太大",
    "busy": "工作区那边正忙",
    "full": "工作区那边的空间满了",
}
REASON = {
    "name": "名字像是密钥或口令文件，不发",
    "secret": "内容里像是有密钥或口令，不发，存在通讯区的 held/",
    "type": "这种类型不发（只发 png、jpg、gif、webp 图片和 txt、md、json、csv、log、pdf、docx、xlsx、pptx、zip）",
    "too-big": "太大了（图片最多 10 MB，文件最多 20 MB）",
    "name-ext-mismatch": "扩展名和内容对不上，不发",
    "empty": "是空文件，不发",
}
_records_lock = threading.Lock()

# 答复里的「out/<名>」。左边不能紧挨着字母数字（layout/、checkout/ 不算）
_OUT_AT = re.compile(r"(?<![A-Za-z0-9_.-])out/")
# 写了 transfer/out/<名>.<扩展名>、out/ 里却没有的：名字到空白、括号、引号、中文标点为止，要有扩展名
_NAMED = re.compile(r"transfer/out/([^\s()\[\]<>\"'`，。、；：！？（）「」『』《》]+\.[A-Za-z0-9]{1,8})(?![A-Za-z0-9])")
_SPACE = re.compile(r"\s+")


def _squash(text):
    return _SPACE.sub("", text)


def wants_files(text):
    """答复里有没有可能提到了 out/ 里的文件（便宜的预判，在答复的线程里做；真的对名字要 ls，交给发文件的线程）。"""
    if not isinstance(text, str) or ("out/" not in text and "out%2f" not in text.lower()):
        return False
    return any(_OUT_AT.search(v) for v in _variants(text))


def _variants(text):
    """答复的几种写法：原样、去掉百分号编码（Markdown 链接里的中文名可能被编码）。"""
    out = [text]
    try:
        plain = urllib.parse.unquote(text)
    except (TypeError, ValueError):
        plain = text
    if plain != text:
        out.append(plain)
    return out


def mentioned(text, names):
    """答复里提到的 out/ 里的文件 → (找到的名字（按出现的先后，不重复）, 写了 transfer/out/ 下的名字、out/ 里却没有的)。

    终端会把长路径折到下一行（中间插进换行和缩进），所以比的时候答复和名字都去掉空白；同一处对得上几个名字时取最长的
    （「a.png」和「a.png.bak」都在时，「out/a.png.bak」是后一个）。"""
    found = []
    squashed = {n: _squash(n) for n in names}
    longest = max([len(n) for n in names] + [0])
    for variant in _variants(text):
        for m in _OUT_AT.finditer(variant):   # 左边界在原文上看（去掉空白后「and out/」会变成「andout/」）
            # 往后取一段、去掉空白再比：名字最长 200 字节，折行时中间多出换行和缩进，留足余量
            rest = _squash(variant[m.end():m.end() + 4 * longest + 200])
            hits = [n for n, q in squashed.items() if q and rest.startswith(q)]
            if hits:
                best = max(hits, key=lambda n: len(squashed[n]))
                if best not in found:
                    found.append(best)
    missing = []
    for variant in _variants(text):
        for m in _NAMED.finditer(variant):
            want = urllib.parse.unquote(m.group(1))
            # 名字本身在 out/ 里，或者是某个名字的开头（路径被折行截断了）：不算没有
            if any(q.startswith(_squash(want)) for q in squashed.values()) or want in missing:
                continue
            if safe_name(want) or "/" in want:
                missing.append(want)
    return found, missing


def why_text(code):
    return WHY.get(code, "文件通道出错（%s）" % code)


def size_text(n):
    if n < 1024:
        return "%d B" % n
    if n < 1024 * 1024:
        return "%d KB" % (n // 1024)
    return "%.1f MB" % (n / 1024 / 1024)


def safe_name(name):
    """ls 给的名字能不能拿来当暂存的文件名、出现在回话里：一层、不是隐藏文件、没有控制字符。"""
    return (isinstance(name, str) and 0 < len(name.encode("utf-8")) <= 200 and os.path.basename(name) == name
            and not name.startswith(".") and not any(ord(ch) < 32 or ord(ch) == 127 for ch in name))


def record(store, direction, name, status, clock=time.time):
    """这个号的收发记录（/文件 看），最多 RECORDS_KEEP 条。只有名字、方向、结局、时间。"""
    with _records_lock:
        items = store.load("files.json", default=[]) or []
        items = [i for i in items if isinstance(i, dict)] if isinstance(items, list) else []
        items.append({"t": int(clock()), "dir": direction, "name": name, "status": status})
        store.save("files.json", data=items[-RECORDS_KEEP:])


STATUS_TEXT = {"queued": "排着发", "sent": "已发出", "failed": "没发出去", "unsure": "不确定发出去没有", "held": "拦下了",
               "offered": "等你 /取", "received": "已交给智能体", "not-received": "没收进来", "ambiguous": "分不清给谁，没发",
               "not-found": "out/ 里没有"}


def records_text(store, clock=time.time):
    items = store.load("files.json", default=[]) or []
    items = [i for i in items if isinstance(i, dict) and isinstance(i.get("name"), str)][-10:]
    if not items:
        return "还没有收发过文件。智能体做出来的文件要放进工作区的 data/transfer/out/，才会发回来"
    lines = ["最近收发的文件："]
    for i in reversed(items):
        ago = max(0, int(clock() - (i.get("t") or 0)) // 60)
        lines.append("%s「%s」%s（%d 分钟前）" % ("收" if i.get("dir") == "in" else "发", i["name"],
                                          STATUS_TEXT.get(i.get("status"), i.get("status") or ""), ago))
    return "\n".join(lines)


class OutFiles:
    """peers：bridge.Peer 的列表（要 name、dispatcher.active_at、outbox.put / put_file、store）。"""

    def __init__(self, client, store, peers, clock=time.time, log=lambda *a: None, auto=True, every=POLL_EVERY,
                 scanner=None):
        self.client, self.store, self.peers = client, store, list(peers)
        self.clock, self.log, self.auto, self.every = clock, log, auto, every
        fresh = not os.path.exists(os.path.join(store.root, "sent.json"))
        self.ledger = Ledger(store)
        self.baseline = fresh          # 第一次：out/ 里已有的都记成发过的
        self.scanner = scanner or Scanner(clock=clock)
        self.tries = {}                # 名字 -> 自动发时取失败的次数
        self.requests = queue.Queue()  # (号, "get" | "list", 名字)
        self.next_poll = 0.0
        self.fails = 0
        self.told = None               # 通道不通时只记一次日志
        self._stop = threading.Event()
        self._thread = None

    # ---------- 主循环（/取）调进来的：放进请求队列，这个线程处理，一定回话 ----------

    def request(self, peer, name):
        self.requests.put((peer, "get" if name else "list", name or ""))

    def answered(self, peer, text):
        """这个号收到了一条答复（调度层的线程调进来）：里面可能提到了 out/ 里的文件，交给这个线程去对、去发。"""
        if wants_files(text):
            self.requests.put((peer, "mention", text))

    def watch_answers(self):
        """每个号的调度层答复一到就告诉这里（run.build 和测试都调它）。"""
        for p in self.peers:
            p.dispatcher.on_answer = lambda text, p=p: self.answered(p, text)

    # ---------- 线程 ----------

    def start(self):
        self._thread = threading.Thread(target=self._loop, name="wxbridge-outfiles", daemon=True)
        self._thread.start()

    def shutdown(self, timeout=2.0):
        self._stop.set()
        if self._thread is not None:
            self._thread.join(timeout)

    def _loop(self):
        self.clean_stage()
        while not self._stop.is_set():
            try:
                self.step()
            except Exception as exc:  # noqa: BLE001  线程不能死：记下来，过一会儿接着干
                self.log("outfiles-error", "".join(ch for ch in type(exc).__name__ if ch.isascii() and ch.isalnum())[:32]
                         or "unknown")
                self.next_poll = self.clock() + BACKOFF[-1]
            self._stop.wait(1.0)

    def step(self):
        """处理所有排着的 /取，到时间了再看一次 out/。测试直接调它。"""
        while True:
            try:
                peer, what, name = self.requests.get_nowait()
            except queue.Empty:
                break
            try:
                if what == "mention":
                    self._mention(peer, name)
                else:
                    self._list(peer) if what == "list" else self._get(peer, name)
            except Exception:  # noqa: BLE001  /取 一定要回话
                peer.outbox.put("答复里提到的文件出了意外，没有发。发 /取 文件名 再试" if what == "mention"
                                else "/取 出了意外，没有取到。发 /桥 看状态")
                raise
        if self.clock() >= self.next_poll:
            self.poll()

    # ---------- 自动发 ----------

    def poll(self):
        self.next_poll = self.clock() + self.every
        if not self.client.configured():
            return
        try:
            items = self.client.ls("out")
        except XferError as exc:
            # 和文字一样退避，不刷屏：自动发的文件不急，谁 /取 时会当场说原因
            wait = BACKOFF[min(self.fails, len(BACKOFF) - 1)]
            self.fails += 1
            self.next_poll = self.clock() + wait
            if self.told != exc.code:
                self.told = exc.code
                self.log("outfiles-ls", exc.code)
            return
        self.fails, self.told = 0, None
        items = [i for i in items if safe_name(i["name"])]
        if self.baseline:
            for item in items:
                if not self.ledger.meta_seen(item):
                    self.ledger.add(item, None)
            self.ledger.save()
            self.baseline = False
            self.log("outfiles-baseline")
            return
        for item in self.scanner.scan(items, self.ledger):
            self._new(item)

    def owners(self, item):
        if len(self.peers) == 1:
            return list(self.peers)
        when = item["mtime_ns"] / 1e9
        return [p for p in self.peers if p.dispatcher.active_at(when)]

    def _new(self, item):
        name = item["name"]
        owners = self.owners(item)
        if not owners:
            self.ledger.add(item, None)
            self.log("file-out", "unclaimed")
            return
        if len(owners) > 1:
            self.ledger.add(item, None)
            self.log("file-out", "ambiguous")
            for p in owners:
                record(p.store, "out", name, "ambiguous", self.clock)
                p.outbox.put("工作区 out/ 里新生成了文件「%s」。那段时间不止一个人在用智能体，分不清是给谁的，没有自动发。"
                             "是你要的话，发 /取 %s" % (name, name))
            return
        self._send(owners[0], item, how="auto")

    # ---------- 答复里提到的 ----------

    def _mention(self, peer, text):
        named = any(_NAMED.search(v) for v in _variants(text))
        if not self.client.configured():
            if named:
                peer.outbox.put("答复里提到了 out/ 里的文件，但%s，发不回来" % WHY["not-configured"])
            return
        try:
            items = [i for i in self.client.ls("out") if safe_name(i["name"])]
        except XferError as exc:
            self.log("file-out-mention-ls", exc.code)
            if named:
                peer.outbox.put("答复里提到了 out/ 里的文件，但%s，没能发回来。稍后发 /取 文件名 再试" % why_text(exc.code))
            return
        found, missing = mentioned(text, [i["name"] for i in items])
        byname = {i["name"]: i for i in items}
        if len(found) > MENTION_MAX:
            self.log("file-out-mention", "many")
            peer.outbox.put("答复里提到了 out/ 里的 %d 个文件，没有一个个发。要哪个发 /取 文件名：\n%s"
                            % (len(found), self._recent([byname[n] for n in found])))
        else:
            for name in found:
                self._send(peer, byname[name], how="mention")
        for name in missing[:MENTION_MAX]:
            self.log("file-out-mention", "missing")
            record(peer.store, "out", name, "not-found", self.clock)
            peer.outbox.put("答复里提到了「%s」，但工作区 data/transfer/out/ 里没有这个文件（只发直接放在 out/ 里的文件），"
                            "没有发。让智能体把它放进 data/transfer/out/，或者发 /取 看那里有什么" % name)

    def _got(self, peer):
        items = peer.store.load("got.json", default=[]) or []
        return [i for i in items if isinstance(i, dict)] if isinstance(items, list) else []

    def _got_recently(self, peer, name, digest):
        now = self.clock()
        return any(i.get("name") == name and i.get("sha256") == digest and now - (i.get("t") or 0) < MENTION_AGAIN
                   for i in self._got(peer))

    def _remember(self, peer, name, digest):
        items = self._got(peer)
        items.append({"name": name, "sha256": digest, "t": int(self.clock())})
        peer.store.save("got.json", data=items[-GOT_KEEP:])

    # ---------- /取 ----------

    def _ls(self, peer):
        if not self.client.configured():
            peer.outbox.put("没法取文件：%s" % WHY["not-configured"])
            return None
        try:
            return [i for i in self.client.ls("out") if safe_name(i["name"])]
        except XferError as exc:
            peer.outbox.put("没法看工作区 out/ 里有什么：%s，稍后再试" % why_text(exc.code))
            return None

    def _recent(self, items):
        items = sorted(items, key=lambda i: i["mtime_ns"], reverse=True)[:LIST_MAX]
        now = self.clock()
        return "\n".join("%d. %s（%s，%d 分钟前）" % (n, i["name"], size_text(i["size"]),
                                                  max(0, int(now - i["mtime_ns"] / 1e9) // 60))
                         for n, i in enumerate(items, 1))

    def _list(self, peer):
        items = self._ls(peer)
        if items is None:
            return
        if not items:
            peer.outbox.put("工作区 out/ 里现在没有文件。智能体做出来的文件要放进 data/transfer/out/ 才能发回来")
            return
        peer.outbox.put("工作区 out/ 里最近的文件：\n%s\n发 /取 文件名 就发给你" % self._recent(items))

    @staticmethod
    def _match(items, want):
        """先找一模一样的，再不分大小写，再找名字里包含它的（只有一个时才算）。"""
        for test in (lambda n: n == want, lambda n: n.lower() == want.lower(), lambda n: want.lower() in n.lower()):
            hits = [i for i in items if test(i["name"])]
            if len(hits) == 1:
                return hits[0], []
            if len(hits) > 1:
                return None, hits
        return None, []

    def _get(self, peer, want):
        items = self._ls(peer)
        if items is None:
            return
        item, many = self._match(items, want.strip())
        if item is None:
            if many:
                peer.outbox.put("「%s」对上了好几个，写完整一点：\n%s" % (want, self._recent(many)))
            elif items:
                peer.outbox.put("工作区 out/ 里没有「%s」。现在有的：\n%s" % (want, self._recent(items)))
            else:
                peer.outbox.put("工作区 out/ 里没有「%s」，现在那里是空的" % want)
            return
        self._send(peer, item, how="get")

    # ---------- 取、查、暂存、交给发件箱 ----------

    def _tell(self, peer, name, status, text):
        record(peer.store, "out", name, status, self.clock)
        peer.outbox.put(text)

    def _send(self, peer, item, how):
        """how：auto（按时间认出来的）、mention（答复里提到的）、get（/取，本人要的）。"""
        requested = how == "get"
        name = item["name"]
        if fileguard.name_blocked(name):
            self.ledger.add(item, None)
            self.log("file-out-held", "name")
            self._tell(peer, name, "held", "工作区 out/ 里的文件「%s」%s" % (name, REASON["name"]))
            return
        try:
            data = self.client.get(name)
        except XferError as exc:
            self.log("file-out-get", exc.code)
            if how != "auto":
                self._tell(peer, name, "failed", "没取到「%s」：%s，稍后再发一次 /取 %s" % (name, why_text(exc.code), name))
                return
            self.tries[name] = self.tries.get(name, 0) + 1
            if self.tries[name] >= GET_TRIES or exc.code in ("not-found", "too-big"):
                self.tries.pop(name, None)
                self.ledger.add(item, None)
                self._tell(peer, name, "failed", "工作区里生成了文件「%s」，但没取下来（%s）。稍后发 /取 %s 再试"
                           % (name, why_text(exc.code), name))
            # 没到次数：不记进 sent.json，下一轮接着取
            return
        self.tries.pop(name, None)
        digest = sha256(data)
        if how == "auto" and self.ledger.content_seen(name, digest):
            self.ledger.add(item, digest)   # 只是 touch 了，内容发过
            return
        if how == "mention" and self._got_recently(peer, name, digest):
            self.ledger.add(item, digest)   # 刚发给过他（多半是写出来时按时间认人已经发了）
            self.log("file-out-mention", "dup")
            return
        self.ledger.add(item, digest)
        check = fileguard.check_outbound(name, data)
        if not check["ok"]:
            reason = check["reason"]
            if reason == "secret":
                try:
                    self.store.write_bytes("held", "%s-%s" % (uuid.uuid4().hex[:6], name), data=data)
                except OSError:
                    pass
            self.log("file-out-held", reason)
            self._tell(peer, name, "held", "工作区 out/ 里的文件「%s」%s" % (name, REASON.get(reason, "没有发")))
            return
        if not requested and (check["needs_confirm"] or not self.auto):
            why = "里面的内容看不到，" if check["needs_confirm"] else ""
            self._tell(peer, name, "offered", "工作区里生成了文件「%s」（%s，%s）。%s要的话发 /取 %s"
                       % (name, check["ext"], size_text(len(data)), why, name))
            return
        try:
            folder = uuid.uuid4().hex[:12]
            path = self.store.write_bytes("xfer", "out", folder, name, data=data)
        except OSError:
            self.log("file-out-stage", "failed")
            self._tell(peer, name, "failed", "文件「%s」取下来了，但通讯区存不下（磁盘满了？），没有发" % name)
            return
        media = "image" if check["kind"] == "image" and check["ext"] != "gif" else "file"
        self.log("file-out", media)
        record(peer.store, "out", name, "queued", self.clock)
        self._remember(peer, name, digest)
        peer.outbox.put_file(path, name, media)

    def clean_stage(self):
        """暂存里超过 24 小时的（发的时候崩了、没来得及删的）删掉。"""
        root = os.path.join(self.store.root, "xfer", "out")
        try:
            folders = os.listdir(root)
        except OSError:
            return
        now = time.time()
        for f in folders:
            path = os.path.join(root, f)
            try:
                if now - os.lstat(path).st_mtime > STAGE_KEEP:
                    shutil.rmtree(path, ignore_errors=True)
            except OSError:
                continue


def drop_staged(path, root):
    """发完（或确定发不了）以后删掉暂存的那一份和它的目录。只删 root（~/.wxbridge/xfer/out/）下面的。"""
    if not isinstance(path, str):
        return
    folder = os.path.dirname(os.path.realpath(path))
    base = os.path.realpath(root)
    if os.path.dirname(folder) != base:
        return
    shutil.rmtree(folder, ignore_errors=True)
