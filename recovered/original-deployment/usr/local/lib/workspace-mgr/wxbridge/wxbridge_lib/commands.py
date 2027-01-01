"""判定与清洗层：微信桥自己的命令、选目标、等确认的消息（设计 23 第 9.3、7.4 节，设计 14 第 6.2、6.3 节）。纯函数。

消息按这个顺序解释：
1. 以 `/` 开头：微信桥自己的命令，**不转给智能体**。命令是写死的固定文字，不接受自定义映射（不能变成任意 shell）。
   不认识的命令也不转，回「没有这个命令」。手机输入法常打出全角的「／」，按半角算。
2. 以 `//` 开头：转义，去掉一个 `/` 原样转给智能体（给 Claude Code 的 `/clear`、`/compact` 这类用，写成 `//clear`）。
3. 以 `@名字 ` 开头，名字在目标表里：发给它，正文是后面的部分；以后不带 @ 的也发给它（「最近一次用的目标」）。
4. 其余：发给最近一次用的目标；还没用过就是默认目标。
"""
import re
import time

# 命令名 -> 规范名。中文是设计里的写法，英文是别名（手机上不方便切中文时用）
COMMANDS = {
    "帮助": "help", "help": "help",
    "列表": "list", "list": "list",
    "状态": "status", "status": "status",
    "停": "stop", "stop": "stop",
    "新": "new", "new": "new",
    "模型": "model", "model": "model",
    "确认": "confirm", "confirm": "confirm", "ok": "confirm",
    "取消": "cancel", "cancel": "cancel",
    "暂停": "pause", "pause": "pause",
    "继续": "resume", "resume": "resume",
    "桥": "bridge", "bridge": "bridge",
    # 文件（设计 26）：/取 <名> 把目标 out/ 里的文件发回来，不带名字就列出最近的；/文件 看收发记录
    "取": "get", "get": "get",
    "文件": "files", "files": "files",
}
# 要带参数的命令；其余的命令后面跟了东西就当作不认识（「/停一下」不是 /停）
WITH_ARG = {"new", "get", "model"}

HELP = (
    "命令：/帮助 /列表 /状态 /停 /新 <目标> /模型 <模型> [强度] /确认 /取消 /暂停 /继续 /桥 /取 <文件名> /文件\n"
    "群的智能体：/停 <群名> 打断它、清掉排队的；/状态 <群名> 看它在干什么\n"
    "@目标 开头发给指定目标，例如「@codex 看一下」；//clear 这类以 // 开头的原样转成 /clear\n"
    "智能体做出来的文件放进工作区的 data/transfer/out/ 会自动发回来；/取 不带名字列出那里最近的文件"
)

# @名字 后面是空格（或换行）再接正文；正文保留原样（第二行起的缩进不动）
_AT = re.compile(r"@([^\s@]+)(?:[ \t]+|\n|$)(.*)", re.S)

PENDING_TTL = 600  # 等 /确认 的消息 10 分钟过期（设计 23 第 3.6 节）


def _lead(text):
    """开头的全角斜杠、全角 @ 按半角算。只看第一个字符，正文里的不动。"""
    if text[:1] == "／":
        return "/" + text[1:]
    if text[:1] == "＠":
        return "@" + text[1:]
    return text


# 后面可以跟一个群名的命令（设计 27：管理命令只在主控私聊里用，带群名指定哪个群，例如「/停 项目群」）。
# 参数不是名单里的群时照旧当作不认识（「/停 现在」不是 /停）
WITH_GROUP = {"stop", "status"}


def parse(text, targets, groups=()):
    """返回下面之一：
    {"kind": "command", "name": 规范名, "arg": 参数或 ""}
    {"kind": "unknown", "word": 原来的命令词}
    {"kind": "message", "target": 目标名或 None（用当前目标）, "text": 正文}
    {"kind": "empty"}（只有 @目标、没有正文）
    targets：目标名的集合（大小写不敏感）。groups：名单里的群名（/停、/状态 后面可以跟它，参数换成名单里的写法）。"""
    text = _lead(text.strip())
    if text.startswith("//"):
        return {"kind": "message", "target": None, "text": text[1:]}
    if text.startswith("/"):
        parts = text[1:].split(None, 1) if text[1:2].strip() else text[1:].strip().split(None, 1)
        word, arg = (parts + ["", ""])[:2] if parts else ("", "")
        word, arg = word.strip(), arg.strip()
        if any(ch in word for ch in "/\\.~"):
            # 以斜杠开头、第一个词里还有斜杠或点的是路径（「/home/ws01/data/… 这个项目你了解吗」），不是命令：原样交给智能体。
            # 以前只按空格切命令词，换行连在一起，整段被当成一个叫「home/ws01/data/隔离系统建…」的命令，回「没有这个命令」
            return {"kind": "message", "target": None, "text": text}
        name = COMMANDS.get(word.lower())
        if name in WITH_GROUP and arg:
            group = next((g for g in groups if g.lower() == arg.lower()), None)
            if group is not None:
                return {"kind": "command", "name": name, "arg": group}
        if name is None or (arg and name not in WITH_ARG):
            return {"kind": "unknown", "word": word[:20]}
        return {"kind": "command", "name": name, "arg": arg}
    m = _AT.match(text)
    if m:
        lower = {t.lower(): t for t in targets}
        name = lower.get(m.group(1).lower())
        if name is not None:
            body = m.group(2).rstrip()
            if not body.strip():
                return {"kind": "empty", "target": name}
            return {"kind": "message", "target": name, "text": body}
    return {"kind": "message", "target": None, "text": text}


class Router:
    """记住「最近一次用的目标」。状态就一个名字，由调用方存盘（重启接着用）。"""

    def __init__(self, targets, default, current=None):
        # 目标表可以是空的（还没连上工作区，主循环在「没连上」模式下跑），这时默认目标是 None
        if (targets or default is not None) and default not in targets:
            raise ValueError("默认目标不在目标表里")
        self.targets = list(targets)
        self.default = default
        self.current = current if current in self.targets else default

    def pick(self, target):
        """target 是 parse 给的（None 表示用当前的）。指定了就切过去。"""
        if target is not None and target in self.targets:
            self.current = target
        return self.current

    def switch(self, name):
        """/新 <目标>：大小写不敏感。返回切过去的目标名，没有这个目标返回 None。"""
        for t in self.targets:
            if t.lower() == (name or "").strip().lower():
                self.current = t
                return t
        return None


class Pending:
    """只有 OCR、要你 /确认 才交给智能体的那一条。只留一条：新的进来就替换旧的（回复里会说）。"""

    def __init__(self, item=None, clock=time.time, ttl=PENDING_TTL):
        self.clock = clock
        self.ttl = ttl
        self.item = item if (item and self.clock() - item.get("at", 0) < ttl) else None

    def put(self, text, target, group=None, sender=None):
        """group、sender：群里那句只有 OCR 的话（设计 27），在主控私聊里等确认；确认后交给那个群。"""
        replaced = self.item is not None and not self._expired()
        self.item = {"text": text, "target": target, "at": self.clock()}
        if group:
            self.item.update(group=group, sender=sender)
        return replaced

    def _expired(self):
        return self.item is not None and self.clock() - self.item["at"] >= self.ttl

    def waiting(self):
        """有没过期的一条在等 /确认。"""
        return self.item is not None and not self._expired()

    def take(self):
        """/确认：取出并清掉。过期或没有就是 None。"""
        item, self.item = self.item, None
        if item is None or self.clock() - item["at"] >= self.ttl:
            return None
        return item

    def cancel(self):
        had = self.item is not None and not self._expired()
        self.item = None
        return had

    def snapshot(self):
        """存盘用（pending.json）。过期的不存。"""
        return None if (self.item is None or self._expired()) else dict(self.item)
