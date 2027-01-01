"""调度层（设计 23 第 3.2 节第 ③ 层、设计 14 第 7.2 节）：每个目标一条串行队列，落盘；答复过滤、分段后交给发件箱。

只认第 ② 层给的「目标 + 清洗过的原话」，不知道微信；也不直接碰 ws01，经后端（第 ④ 层）做：

    backend.submit(target, text, retry=None) -> dict
        {"ok": True, "started": 布尔, "before": 发送前的画面（不透明，collect 时原样还回去）}
        {"ok": False, "why": "busy" | "blocked" | "unreachable" | "no-terminal" | "rejected", "retry": 重发编号或 None}
        retry 不是 None 表示「不确定送没送到」（orca 的 --retry-request，只在这种失败时才给）：之后只能带着它原样重发。
    backend.collect(target, before, still) -> dict      等智能体回到空闲、读画面、取新增的部分
        {"ok": True, "text": 答复}  /  {"ok": False, "why": "unreachable" | "no-terminal"}
        等的过程中 backend 定期调 still(已等的秒数)，这里决定要不要回一句「还在处理」；
        智能体停在确认提示上时调 still(已等的秒数, blocked=原因词)，这里回一句「停住了，要你处理」。
    backend.interrupt(target) -> 布尔                    /停
    backend.probe(target) -> "idle" | "busy" | "down" | "unknown"   /列表

一条消息的状态：queued（排着）→ sending（正在发；失败且给了重发编号时停在这里）→ sent（送到了，等答复）→ 删掉。
每次改状态都先落盘。微信桥重启以后：
- queued：照常发；
- sending 且有重发编号：带编号原样重发（orca 保证不会重复提交）；
- sending 没有编号：**不知道送没送到，不重发**（宁可让你再发一次，也不让智能体收两遍），回一句说明后删掉；
- sent：不重发，接着等答复。
"""
import threading
import time
import uuid

from . import orca_client, redact, reply
from .store import stamp

QUEUE_MAX = 5
TURNS_KEEP = 50        # turns.json 里留最近这么多次「交给智能体 → 答复回来」
TURN_LEAD = 5          # 秒：文件的时间比交给智能体早这么一点也算这一次（两边时钟是同一台机器，留点余量）
TURN_GRACE = 60        # 秒：答复回来以后这么久里写完的文件也算这一次（智能体最后才写文件、或写完才停）
BACKOFF = (10, 30, 60, 120, 300)
STILL_FIRST = 180      # 第一次提醒「还在处理」：3 分钟（以前要等 10 分钟，看起来就像没反应）
STILL_EVERY = 600      # 之后每 10 分钟一次
STILL_MAX = 6          # 最多提醒 6 次，之后只在 /状态 时说

# 等答复时智能体停在要人确认的地方（orca terminal wait 的 blockedReason）
BLOCKED = {
    "agent-approval-prompt": "在问要不要批准执行命令或改文件",
    "agent-interactive-prompt": "在等你在终端里选一个选项",
    "agent-trust-workspace": "在问要不要信任这个目录",
    "agent-update-prompt": "在问要不要更新版本",
    "agent-cwd-prompt": "在问要不要换工作目录",
    "agent-hooks-review-prompt": "在等你审一下 hooks",
}

WHY = {
    "no-terminal": "找不到智能体的终端（没在运行，或者终端标题变了）",
    "rejected": "智能体的终端没有接收这条输入",
    "unreachable": "暂时连不上工作区里的智能体（Orca 通道不通，或者工作区没在运行）",
    "busy": "智能体正忙",
    "blocked": "智能体在终端里等确认（权限或信任提示），要你在 Orca 里处理",
    # 设计 24 D3-6：微信桥自己开的专用终端
    "starting": "智能体还在启动",
    "not-agent": "那个终端的画面不像智能体的界面，没有发",
    "no-worktree": "还没有指定在目标工作区的哪个工作树里开（在通讯区的终端里用 wxbridge worktree 指定）",
    "launch-failed": "没能在目标工作区里启动智能体",
    "internal": "微信桥内部出错（通讯区的 ~/.wxbridge/log 里有记录）",
}


def gist(text, n=20):
    """回给你看的「是哪一条」：前 n 个字，换行变空格。"""
    one = " ".join(text.split())
    return one if len(one) <= n else one[:n] + "…"


class Outbox:
    """要发回微信的话（sendq.json）。各个目标的线程往里放，主循环（界面层）一条条发，发出去一条删一条。

    to：发给哪个微信号（设计 24 D5：一个微信桥认几个号，各开各的会话）；None 是发到现在这个对话（只有一个号时都是 None）。
    kind="ack" 的是「已开始处理」「已送达」：同一个号、同一个目标的答复先到了，还没发出去的这句就不发了
    （发一句要截图、认字、确认，七八秒；答复已经来了还先发它，答复就晚到这么久）。"""

    def __init__(self, store):
        self.store = store
        self.lock = threading.Lock()
        self.items = [x for x in (store.load("sendq.json", default=[]) or []) if isinstance(x, dict) and x.get("text")]

    def put(self, text, to=None, kind=None, target=None, extra=None):
        with self.lock:
            carried = None
            if kind != "ack" and target is not None:
                keep = []
                for x in self.items:
                    if x.get("kind") == "ack" and x.get("to") == to and x.get("target") == target:
                        carried = x.get("times") or carried   # 「已开始处理」不发了：它记的时间点交给答复，照样能算每一段
                    else:
                        keep.append(x)
                self.items = keep
            item = {"id": uuid.uuid4().hex[:12], "text": text}
            if carried:
                item["times"] = carried
            if to is not None:
                item["to"] = to
            if kind is not None:
                item["kind"] = kind
            if target is not None:
                item["target"] = target
            item.update(extra or {})
            self.items.append(item)
            self.store.save("sendq.json", data=self.items)

    def put_file(self, path, name, media, to=None):
        """一个要发回微信的文件（设计 26 D4-3）：path 是通讯区里暂存的那一份，name 是工作区 out/ 里的名字，
        media 是 "image"（按图片发）或 "file"。text 是名字（发不出去时回话里用）。"""
        self.put(name, to=to, kind="file", extra={"path": path, "media": media})

    def peek(self):
        with self.lock:
            return dict(self.items[0]) if self.items else None

    def done(self, item_id):
        with self.lock:
            self.items = [x for x in self.items if x["id"] != item_id]
            self.store.save("sendq.json", data=self.items)

    def __len__(self):
        with self.lock:
            return len(self.items)


class PeerOutbox:
    """给一个微信号的调度层用：往同一个发件箱里放，带上「发给谁」。"""

    def __init__(self, outbox, to):
        self.outbox, self.to = outbox, to

    def put(self, text, kind=None, target=None, extra=None):
        self.outbox.put(text, to=self.to, kind=kind, target=target, extra=extra)

    def put_file(self, path, name, media):
        self.outbox.put_file(path, name, media, to=self.to)

    def __len__(self):
        return len(self.outbox)


class Dispatcher:
    def __init__(self, store, targets, backend, outbox, clock=time.time, queue_max=QUEUE_MAX, log=lambda *a: None,
                 group=None, admin=None):
        """group：这是哪个群的调度层（设计 27 D6-2），None 是微信号的。群的不一样：
        - 每条话记着发话人（submit 的 sender），这一条的结局（已开始处理、答复、没处理成）发回群里，开头写「张三：」；
        - 「排队中」不说；「还在处理」、智能体停住了、连不上工作区这类进度和提醒不刷群，发到 admin（主控私聊的发件箱），带群名；
        - 队列满了群里回「排满了」。"""
        self.store, self.backend, self.outbox, self.clock = store, backend, outbox, clock
        self.group, self.admin = group, admin
        self.log = log
        self.targets = list(targets)
        self.queue_max = queue_max
        self.cond = threading.Condition()
        self.queues = {}
        for t in self.targets:
            saved = store.load("queue", t + ".json", default=[]) or []
            self.queues[t] = [x for x in saved if isinstance(x, dict) and x.get("id") and isinstance(x.get("text"), str)]
        # 只在内存里：现在在干什么、什么时候开始的、上次答复、退避
        self.info = {t: {"phase": "idle", "since": None, "lastReply": None, "next": 0.0, "fails": 0, "told": None}
                     for t in self.targets}
        self._threads = []
        self._stop = threading.Event()
        # 答复发进发件箱以后调它（原文）：答复里提到工作区 out/ 里的文件，就把文件发给这个号（outfiles.OutFiles.watch_answers）
        self.on_answer = None
        # 每次「交给智能体 → 答复回来」的起止时间（turns.json）：工作区 out/ 里新出来的文件发给谁，就看它是在谁的这段时间里写的
        saved = store.load("turns.json", default=[]) or []
        self.turns = [t for t in saved if isinstance(t, dict) and t.get("target") in self.queues
                      and isinstance(t.get("start"), (int, float))] if isinstance(saved, list) else []
        waiting = {t for t, q in self.queues.items() if any(x.get("state") == "sent" for x in q)}
        for t in self.turns:
            if t.get("end") is None and t["target"] not in waiting:
                t["end"] = self.clock()   # 重启前没收尾的：答复不会再来了，按现在收尾

    # ---------- 第 ② 层调进来的 ----------

    def submit(self, target, text, seen=None, sender=None):
        """放进队列。返回前面还有几条；队列满了返回 None（已经回过话了）。
        seen：微信桥第一次看到这条消息的时间（墙上时间），只用来算每一段花了多久（/桥 里看）。
        sender：群里是谁说的（群的调度层用：答复开头写他的名字）。"""
        with self.cond:
            q = self.queues[target]
            if len(q) >= self.queue_max:
                full = True
            else:
                full = False
                item = {"id": uuid.uuid4().hex[:12], "text": text, "at": self.clock(), "state": "queued"}
                if isinstance(seen, (int, float)):
                    item["seen"] = seen
                if sender:
                    item["sender"] = sender
                # 前面没有排着的、也没在退避：现在就回「已开始处理」，不等交给智能体（见 _early_ack）
                early = not q and self.clock() >= self.info[target]["next"]
                if early:
                    item["acked"] = True
                q.append(item)
                self._save(target)
                ahead = len(q) - 1
                self.cond.notify_all()
        if full:
            if self.group is not None:
                self._to_speaker(sender, "排满了（已经有 %d 条在排队），这条没收，等前面的处理完再发" % self.queue_max)
            else:
                self.outbox.put("[%s] 排队的太多了（%d 条），这条没收，稍后再发" % (target, self.queue_max))
            return None
        if early:
            self._early_ack(target, item)
        if ahead and self.group is None:   # 群里不说「排队中」，不刷群
            self.outbox.put("[%s] 排队中，前面还有 %d 条" % (target, ahead))
        return ahead

    def _early_ack(self, target, item):
        """收下就回「已开始处理」（管理员 2026-11-19：回得太慢）。以前要等交给智能体以后才回：通讯区经 Orca 通道调四次 orca
        （找终端、读画面、看空闲、发），最后还要等智能体真的开始，加起来常常十几秒。现在前面没有排着的就马上回；
        之后真没交过去（智能体正忙、连不上、开不出终端……），照旧另外说原因。"""
        times = {"queued": item.get("at"), "early": True}   # 没有「交给智能体」这一段：收下就回了
        if isinstance(item.get("seen"), (int, float)):
            times["seen"] = item["seen"]
        if self.group is not None:
            self._to_speaker(item.get("sender"), "已开始处理", kind="ack", target=target, extra={"times": times})
        else:
            self.outbox.put("[%s] 已开始处理" % target, kind="ack", target=target, extra={"times": times})

    # ---------- 群（设计 27 D6-2）：话发给谁 ----------

    def _to_speaker(self, sender, text, kind=None, target=None, extra=None):
        """发回群里，开头写发话人。"""
        self.outbox.put("%s：%s" % (sender, text) if sender else text, kind=kind, target=target, extra=extra)

    def _to_admin(self, target, text):
        """群的进度和提醒：发到主控私聊，带上是哪个群的哪个智能体。没有主控（不该发生）就不说。"""
        if self.admin is not None:
            self.admin.put("[群「%s」的 %s] %s" % (self.group, target, text))

    def _tell(self, target, text):
        """进度、提醒：微信号的照旧发给这个号；群的发到主控私聊。"""
        if self.group is None:
            self.outbox.put("[%s] %s" % (target, text))
        else:
            self._to_admin(target, text)

    def relaunch(self, target, command):
        """/模型：智能体正忙（有排着的或正在等答复的）就不换，返回 "busy"；不然换掉启动命令、关掉旧会话，返回 "ok"。"""
        with self.cond:
            if self.queues[target] or self.info[target]["phase"] != "idle":
                return "busy"
        closed = self.backend.relaunch(target, command)
        return "ok" if closed else "close-failed"

    def stop(self, target):
        """/停：清掉还没发的，给智能体发中断。正在等答复的那一条不删，答复照样会回来。"""
        with self.cond:
            q = self.queues[target]
            keep = [x for x in q if x["state"] != "queued"]
            dropped = len(q) - len(keep)
            self.queues[target] = keep
            self._save(target)
        ok = self.backend.interrupt(target)
        head = "已发中断" if ok else "中断没发出去（%s）" % WHY["unreachable"]
        return "[%s] %s，清掉了排队的 %d 条" % (target, head, dropped)

    def status(self, target):
        """/状态：只有元数据，不读终端内容。"""
        with self.cond:
            n = len(self.queues[target])
            info = dict(self.info[target])
        now = self.clock()
        phase = {"idle": "空闲", "sending": "发送中", "waiting": "等答复"}[info["phase"]]
        if info["since"] and info["phase"] != "idle":
            phase += "（%d 分钟）" % int((now - info["since"]) // 60)
        last = "还没有" if not info["lastReply"] else "%d 分钟前" % int((now - info["lastReply"]) // 60)
        return "[%s] %s；队列 %d 条；上次答复：%s" % (target, phase, n, last)

    def listing(self, current):
        """/列表：每个目标问一次后端（空闲 / 忙 / 未运行），加上队列条数。"""
        words = {"idle": "空闲", "busy": "忙", "down": "未运行", "unknown": "不知道（后端不可用）"}
        out = []
        for t in self.targets:
            state = words.get(self.backend.probe(t), "不知道")
            with self.cond:
                n = len(self.queues[t])
            out.append("%s %s：%s，队列 %d 条" % ("*" if t == current else " ", t, state, n))
        return "\n".join(out)

    def pending_counts(self):
        with self.cond:
            return {t: len(q) for t, q in self.queues.items()}

    # ---------- 每个目标的线程 ----------

    def step(self, target):
        """处理队头那一条的一次状态变化。做了事返回 True；没事可做（空、在退避）返回 False。测试直接调它。"""
        with self.cond:
            q = self.queues[target]
            info = self.info[target]
            if not q or self.clock() < info["next"]:
                return False
            item = dict(q[0])
        if item["state"] == "queued":
            self._submit(target, item, None)
        elif item["state"] == "sending":
            if item.get("retry"):
                self._submit(target, item, item["retry"])
            else:
                self._remove(target, item["id"])
                text = "重启前这条不确定发出去没有，为了不让智能体收两遍，没有重发：「%s」。需要的话再发一次" % gist(item["text"])
                if self.group is not None:
                    self._to_speaker(item.get("sender"), text)
                else:
                    self.outbox.put("[%s] %s" % (target, text))
        elif item["state"] == "sent":
            self._collect(target, item)
        else:  # 不认识的状态：当作没发过
            self._update(target, item["id"], state="queued")
        return True

    def _submit(self, target, item, retry):
        self._phase(target, "sending")
        self._update(target, item["id"], state="sending")
        r = self.backend.submit(target, item["text"], retry=retry)
        if r.get("ok"):
            now = self.clock()
            self._update(target, item["id"], state="sent", before=r.get("before"), retry=None, sentAt=now)
            self._turn_start(target, now)
            self._phase(target, "waiting", since=now)
            self._ok(target)
            # 带上这条的几个时间点：主循环发出「已开始处理」时算出每一段花了多久
            times = {"queued": item.get("at"), "started": now}
            if isinstance(item.get("seen"), (int, float)):
                times["seen"] = item["seen"]
            word = "已开始处理" if r.get("started") else "已送达"
            if item.get("acked"):
                return   # 收下时已经回过了
            if self.group is not None:
                self._to_speaker(item.get("sender"), word, kind="ack", target=target, extra={"times": times})
            else:
                self.outbox.put("[%s] %s" % (target, word), kind="ack", target=target, extra={"times": times})
            return
        why = r.get("why") or "unreachable"
        if why in ("busy", "unreachable", "blocked", "starting"):
            if r.get("retry"):
                self._update(target, item["id"], state="sending", retry=r["retry"])
            else:
                self._update(target, item["id"], state="queued", retry=None)
            self._backoff(target, why, {"unreachable": "这条留着，连上以后自动发，不用重发", "busy": "等它空下来再发",
                                        "blocked": "处理完自动接着发", "starting": "等它起来再发"}[why])
            return
        self._remove(target, item["id"])
        self._phase(target, "idle")
        if self.group is not None:
            self._to_speaker(item.get("sender"), "这条没交给智能体（出了问题，已经告诉管理员）")
            self._to_admin(target, "没发出去：%s。「%s」" % (WHY.get(why, "原因不明"), gist(item["text"])))
        else:
            self.outbox.put("[%s] 没发出去：%s。「%s」" % (target, WHY.get(why, "原因不明"), gist(item["text"])))

    def _collect(self, target, item):
        self._phase(target, "waiting", since=item.get("sentAt"))
        reminded = {"n": 0, "blocked": None}

        sent_at = item.get("sentAt")

        def still(elapsed, blocked=None):
            if isinstance(sent_at, (int, float)):
                elapsed = max(elapsed, self.clock() - sent_at)   # 从交给智能体算起（中间断过、重新等也接着算）
            if blocked:
                # 停在确认提示上：同一种提示只说一次（处理完、又停在别的提示上再说）
                if reminded["blocked"] != blocked:
                    reminded["blocked"] = blocked
                    self._tell(target, "智能体停住了：%s。要你在 Orca 里它的终端上处理，或者发 /停%s 打断；"
                               "处理完以后答复会自动发回来" % (BLOCKED.get(blocked, "在等人确认（%s）" % blocked),
                                                    " " + self.group if self.group else ""))
                return
            reminded["blocked"] = None
            due = STILL_FIRST if reminded["n"] == 0 else STILL_EVERY * reminded["n"]
            if elapsed >= due and reminded["n"] < STILL_MAX:
                # 一次跳过了好几个时间点（比如重启后接着等）只说一次
                reminded["n"] = max(reminded["n"] + 1, int(elapsed // STILL_EVERY))
                self._tell(target, "还在处理（已 %d 分钟）" % int(elapsed // 60))

        r = self.backend.collect(target, item.get("before"), still)
        if r.get("ok"):
            self._turn_end(target)
            # 答复先放进发件箱（落盘），再从队列里删掉这一条：两步之间进程没了，重启后照样接着等、再取一遍答复
            # （宁可答复发两遍，不能丢）。以前先删后放，中间被停掉答复就没了，你只看到「已开始处理」
            self.answer(target, r.get("text") or "", item["id"], sender=item.get("sender"))
            self._remove(target, item["id"])
            self._ok(target)
            with self.cond:
                self.info[target]["lastReply"] = self.clock()
            self._phase(target, "idle")
            return
        why = r.get("why") or "unreachable"
        if why == "unreachable":
            self._backoff(target, why, "智能体那边照样在做，连上以后自动把答复取回来，不用重发")
            return
        self._turn_end(target)
        self._remove(target, item["id"])
        self._phase(target, "idle")
        if self.group is not None:
            self._to_speaker(item.get("sender"), "这条的答复没取到（已经告诉管理员）", target=target)
            self._to_admin(target, "取不到答复：%s。「%s」" % (WHY.get(why, "原因不明"), gist(item["text"])))
        else:
            self.outbox.put("[%s] 取不到答复：%s" % (target, WHY.get(why, "原因不明")), target=target)

    def answer(self, target, text, tag="x", sender=None):
        """答复过滤（第十节，命中就整条不发、存 held/）、分段（太长的全文存 outbox/），放进发件箱。
        群的答复开头写发话人（sender），不写 [claude]。"""
        name = "%s-%s-%s.txt" % (stamp(self.clock()), target, tag[:6])
        if not redact.is_safe(text):
            self.store.write_text("held", name, text=text)
            if self.group is not None:
                self._to_speaker(sender, "答复里像是有密钥或口令，没有发到群里", target=target)
                self._to_admin(target, "答复里像是有密钥或口令，没有发到群里，全文存在通讯区的 held/%s" % name)
            else:
                self.outbox.put("[%s] 答复里像是有密钥或口令，没有发到微信，全文存在通讯区的 held/%s" % (target, name))
            return
        shown = reply.strip_process(text)   # 发到微信的字去掉过程数据；全文、发文件那边看的还是原文
        parts, over = reply.split(shown, target, who=sender if self.group is not None and sender else None)
        if over:
            self.store.write_text("outbox", name, text=text)
            parts[-1] += "（outbox/%s）" % name
        for p in parts:
            self.outbox.put(p, target=target)  # 答复到了：还没发出去的「已开始处理」就不发了
        hint = self._model_hint(target, text)
        if hint and self.group is not None:
            self._to_admin(target, hint.split("] ", 1)[-1])
        elif hint:
            self.outbox.put(hint, target=target)
        if self.on_answer is not None:
            try:
                self.on_answer(text)
            except Exception:  # noqa: BLE001  发文件那边出意外不能让答复的线程停下
                self.log("answer-hook-error")

    def _model_hint(self, target, text):
        """智能体说模型用不了，而这个目标是指定了模型启动的（/模型 或管理页面）：告诉他现在用的是什么、怎么换。
        2026-11-18 真机：/模型 gpt-6.2-Astra high 之后，Codex 只回了一句英文的「not supported」。"""
        command_of = getattr(self.backend, "command_of", None)
        command = command_of(target) if command_of else None
        model = orca_client.command_model(command)
        if not model or not orca_client.model_trouble(text):
            return None
        example = "gpt-6.2-astra high" if (command or "").startswith("codex") else "opus high"
        return ("[%s] 智能体说模型「%s」用不了（名字不对，或者这个账号不能用）。现在的启动命令是 %s。"
                "发 /模型 <模型名> [强度] 换一个，例如 /模型 %s；或者发 /模型 默认 回到管理页面里的设置"
                % (target, model, command, example))

    # ---------- 这个号的智能体什么时候在干活（发文件时认人用） ----------

    def _turn_start(self, target, now):
        with self.cond:
            for t in self.turns:
                if t["target"] == target and t.get("end") is None:
                    t["end"] = now
            self.turns.append({"target": target, "start": now, "end": None})
            del self.turns[:-TURNS_KEEP]
            self.store.save("turns.json", data=self.turns)

    def _turn_end(self, target):
        with self.cond:
            for t in self.turns:
                if t["target"] == target and t.get("end") is None:
                    t["end"] = self.clock()
            self.store.save("turns.json", data=self.turns)

    def active_at(self, when):
        """when（墙上时间，秒）落在这个号哪次「交给智能体 → 答复回来」里（前留 TURN_LEAD、后留 TURN_GRACE）就是 True。"""
        now = self.clock()
        with self.cond:
            return any(t["start"] - TURN_LEAD <= when <= (t["end"] if t.get("end") is not None else now) + TURN_GRACE
                       for t in self.turns)

    # ---------- 内部 ----------

    def _save(self, target):
        self.store.save("queue", target + ".json", data=self.queues[target])

    def _update(self, target, item_id, **fields):
        with self.cond:
            for x in self.queues[target]:
                if x["id"] == item_id:
                    for k, v in fields.items():
                        if v is None:
                            x.pop(k, None)
                        else:
                            x[k] = v
            self._save(target)

    def _remove(self, target, item_id):
        with self.cond:
            self.queues[target] = [x for x in self.queues[target] if x["id"] != item_id]
            self._save(target)
            self.cond.notify_all()

    def _phase(self, target, phase, since=None):
        with self.cond:
            info = self.info[target]
            if info["phase"] != phase or since is not None:
                info["since"] = since if since is not None else self.clock()
            info["phase"] = phase

    def _ok(self, target):
        with self.cond:
            info = self.info[target]
            info.update(next=0.0, fails=0)
            told, info["told"] = info["told"], None
        if told == "unreachable":
            self._tell(target, "又连上工作区了")

    def _backoff(self, target, why, what):
        with self.cond:
            info = self.info[target]
            wait = BACKOFF[min(info["fails"], len(BACKOFF) - 1)]
            info["fails"] += 1
            info["next"] = self.clock() + wait
            first = info["told"] != why
            info["told"] = why
        if first:  # 同一个原因只说一次，不刷屏
            self._tell(target, "%s，%s" % (WHY[why], what))

    def _worker(self, target):
        while not self._stop.is_set():
            try:
                busy = self.step(target)
            except Exception as exc:  # noqa: BLE001  后端的意外不能让线程死掉；退避后再试
                busy = False
                self.log("worker-error", "".join(ch for ch in type(exc).__name__ if ch.isascii() and ch.isalnum())[:32] or "unknown")
                # 以前这里说「后端暂时不可用」，其实是微信桥自己的毛病，排查时会去查错地方
                self._backoff(target, "internal", "消息留在队列里，过一会儿自动再试")
            if not busy:
                with self.cond:
                    wait = max(0.2, min(5.0, self.info[target]["next"] - self.clock()))
                    self.cond.wait(wait)

    def start(self):
        for t in self.targets:
            th = threading.Thread(target=self._worker, args=(t,), name="wxbridge-" + t, daemon=True)
            th.start()
            self._threads.append(th)

    def shutdown(self, timeout=2.0):
        self._stop.set()
        with self.cond:
            self.cond.notify_all()
        for th in self._threads:
            th.join(timeout)
