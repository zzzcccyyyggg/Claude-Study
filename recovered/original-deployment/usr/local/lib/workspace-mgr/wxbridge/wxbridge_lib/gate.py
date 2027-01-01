"""判定与清洗层的总入口（设计 23 第 3.2 节第 ② 层）：界面层交上来一个新气泡，这里决定怎么办。纯函数，单独测试。

这一层是安全的关口：名单、确认、清洗、命令都在这里。往下（调度层、后端层）走的只有清洗过的原话；
微信的任何格式、界面信息都不越过这一层。

输入 cand（界面层给的，都是这一个气泡的）：
    side      "L" 对方 / "R" 自己
    title     这一刻对话标题的 OCR 文字
    ocr       气泡的 OCR 文字
    copied    右键复制拿到的原文（失败是 None）
    notified  通知正文（默认不启用，None）
    retried   这是不是复制重试过以后的第二次

输出是动作列表，界面层和调度层照着做：
    ("drop", 原因)            不处理（不是主控、自己发的、人工模式……）。原因只是固定的英文词，进日志
    ("retry",)                复制到的和 OCR 差太多：再复制一次，带 retried=True 再来
    ("reply", 文字)           微信桥自己回一句（发回微信，不经过智能体）
    ("forward", 目标, 原话)   交给调度层，发给这个目标的智能体
    ("command", 名字, 参数)   要调度层、后端层才能做的命令：list status stop pause resume bridge
"""
import re

from . import commands, decide, sanitize
from .common import group_title_matches, same_name, title_matches

UNSUPPORTED = "暂不支持图片、文件、语音这类消息，只收文字"
NO_PENDING = "没有等确认的消息（10 分钟内有效，可能已经过期）"
BARE_CONFIRM = ("确认", "确定", "确认。", "确定。")


def _targets_line(router):
    return "目标：" + "、".join(router.targets) + "；当前是 " + router.current


def incoming(cand, cfg, router, pending, paused=False):
    """cfg 至少有 contact（主控名）、quote（drop / inline）。router、pending 是 commands.Router、commands.Pending，
    这里会改它们的状态（切目标、放进或取出等确认的消息），由调用方存盘。"""
    if cand.get("side") != "L":
        return [("drop", "own")]
    if not title_matches(cfg.get("contact", ""), cand.get("title") or ""):
        return [("drop", "not-controller")]

    d = decide.decide(cand.get("ocr"), cand.get("copied"), cand.get("notified"), bool(cand.get("retried")))
    if d["action"] == "retry":
        return [("retry",)]
    if not d["text"]:
        return [("drop", "no-text")]

    c = sanitize.clean(d["text"], quote=cfg.get("quote", "drop"))
    if c["status"] == "unsupported":
        return [("drop", "paused")] if paused else [("reply", UNSUPPORTED)]
    if c["status"] == "empty":
        return [("drop", "empty")]

    p = commands.parse(c["text"], router.targets, groups=cfg.get("groups") or ())
    # 有一条在等 /确认 时，只回「确认」两个字（没打斜杠）也算确认（2026-11-17 真机：回了「确认」，被当成一句话发给了智能体，
    # 等确认的那句反而没发出去）。没有等确认的时候，「确认」照常是一句话
    if p["kind"] == "message" and p["target"] is None and p["text"].strip() in BARE_CONFIRM and pending.waiting():
        p = {"kind": "command", "name": "confirm", "arg": ""}
    # 人工模式（/暂停 或桌面上的「暂停微信桥」）：只看不动，只认 /继续
    if paused:
        if p["kind"] == "command" and p["name"] == "resume":
            return [("command", "resume", "")]
        return [("drop", "paused")]

    if p["kind"] == "unknown":
        return [("reply", "没有这个命令：/%s。发 /帮助 看命令；要把以 / 开头的话原样发给智能体，前面再加一个 /，例如 //clear" % p["word"])]
    if p["kind"] == "empty":
        router.pick(p["target"])
        return [("reply", "当前目标：" + router.current)]
    if p["kind"] == "command":
        return _command(p["name"], p["arg"], router, pending)

    target = p["target"] if p["target"] is not None else router.current
    if not d["auto"]:
        # 只有 OCR：宁可不发给智能体。把认出来的给你看，回 /确认 才发（设计 23 第 7.4 节、验收标准第 3 条）
        replaced = pending.put(p["text"], target)
        tail = "（替换了上一条等确认的）" if replaced else ""
        return [("reply", "我识别到的是：\n%s\n回 /确认 才发给 %s，10 分钟内有效%s" % (p["text"], target, tail))]
    return [("forward", router.pick(target), p["text"])]


def _command(name, arg, router, pending):
    if name == "help":
        return [("reply", commands.HELP + "\n" + _targets_line(router))]
    if name == "confirm":
        item = pending.take()
        if item is None:
            return [("reply", NO_PENDING)]
        if item.get("group"):
            # 群里那句只有 OCR 的话（设计 27 第二节）：确认后交给那个群的智能体，不是你私聊的
            return [("group-forward", item["group"], item.get("sender") or "", item["text"])]
        return [("forward", router.pick(item["target"]), item["text"])]
    if name == "cancel":
        return [("reply", "已取消等确认的消息" if pending.cancel() else NO_PENDING)]
    if name == "new":
        if not arg:
            return [("reply", "用法：/新 <目标>。" + _targets_line(router))]
        got = router.switch(arg)
        if got is None:
            return [("reply", "没有这个目标。" + _targets_line(router))]
        return [("reply", "当前目标：" + got)]
    return [("command", name, arg)]


# ---------- 微信群（设计 27 D6-2） ----------
#
# 群里只认：名单里的人、@小号、不是命令。和私聊不同的地方：
# - 发话人是气泡上方那行名字（bubbles.split_senders 分出来的），和名单逐字比（common.same_name，不容忍认错字）；
# - @ 只在正文里找，引用块（被引用的那条，可能也带着 @小号）不算；
# - 以「/」开头的话不转、不当命令（「/clear」会被 Claude Code 当成它自己的命令），回「群里不能用命令」；
# - 转给智能体的话带发话人：「张三：<去掉 @小号 的原话>」（对设计 23 第 4.3 节「原样转发」的有意例外，只限群）；
# - 只有 OCR 的话不在群里问，回到主控私聊里问（bridge 做）。

NO_COMMANDS = "群里不能用命令"
_H = r"[^\S\n]"   # 空白，不含换行（微信 @ 后面插的是 U+2005 这类特殊空格；OCR 会把它吞掉）


def member_of(members, sender):
    """sender（气泡上方认出来的名字）是名单上的哪一个人，返回名单里的写法；不是返回 None。"""
    if not sender:
        return None
    return next((m for m in members or () if same_name(m, sender)), None)


def maybe_at(text):
    """气泡的字里有没有 @（还没右键复制之前先看一眼：连 @ 都没有的，不用复制，记成看过的就行）。"""
    return "@" in (text or "") or "＠" in (text or "")


def strip_at(text, self_name):
    """正文里有「@小号」（@ 和名字之间、名字后面可以有空白，也可以直接接字）就返回去掉它以后的话；没有返回 None。"""
    if not self_name or not text:
        return None
    pat = re.compile(_H + r"*[@＠]" + _H + r"*" + re.escape(self_name) + _H + r"*", re.I)
    if not pat.search(text):
        return None
    return sanitize.normalize(pat.sub(" ", text))


def group_incoming(cand, cfg, paused=False):
    """群里一个新气泡怎么办。cand 和私聊的一样，另外有 sender（发话人）；cfg：group 群名、members 名单、self 小号在群里的名字。
    输出：("drop", 原因) / ("retry",) / ("reply", 发回群里的话) / ("forward", 发话人, 原话) / ("confirm", 发话人, OCR 认出来的话)。"""
    if cand.get("side") != "L":
        return [("drop", "own")]
    if group_title_matches(cfg.get("group", ""), cand.get("title") or "") is None:
        return [("drop", "not-group")]
    who = member_of(cfg.get("members"), cand.get("sender"))
    if who is None:
        return [("drop", "not-member")]
    if paused:
        return [("drop", "paused")]
    d = decide.decide(cand.get("ocr"), cand.get("copied"), None, bool(cand.get("retried")))
    if d["action"] == "retry":
        return [("retry",)]
    if not d["text"]:
        return [("drop", "no-text")]
    c = sanitize.clean(d["text"], quote="drop")   # 引用块丢掉：@ 只看正文
    if c["status"] == "unsupported":
        return [("drop", "group-media")]
    if c["status"] == "empty":
        return [("drop", "empty")]
    body = strip_at(c["text"], cfg.get("self"))
    if body is None:
        return [("drop", "no-at")]
    if not body:
        return [("drop", "empty")]
    if body[:1] in "/／":
        return [("reply", "%s：%s" % (who, NO_COMMANDS))]
    if not d["auto"]:
        return [("confirm", who, body)]
    return [("forward", who, body)]
