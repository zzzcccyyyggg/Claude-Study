"""答复发回微信之前：分段、加目标前缀、控制发送节奏（设计 23 第八节）。纯函数（时钟可以换）。

- 每条答复前加目标前缀 `[claude]`：这个前缀只出现在微信里，智能体看不到；
- 单条 1500 字以内【微信的上限待核实】，一次答复最多 3 段，分成多段时前缀带上「1/3」；
- 3 段放不下：前两段照发，第三段是一句说明「全文 N 字，太长，存在通讯区」，全文由调用方存进 `~/.wxbridge/outbox/`；
- 两条之间至少 1.5 秒，每分钟最多 15 条，免得小号看起来在刷屏。
"""
import collections
import re
import time

LIMIT = 1500
MAX_PARTS = 3
MIN_GAP = 1.5
PER_MINUTE = 15


# Codex 画图的过程记录（管理员 2026-11-19：图和文件直接发回来很好，但这些过程数据不要）：
#   Generated Image:
#   └ <整段英文提示词>
#     └ Saved to: file:///home/…/generated_images/<编号>/<名>.png      （长路径会折行，折在连字符后面）
# 提示词和本机路径对收信人没有用。只有「Generated Image: … Saved to: file://….图片扩展名」整段都对上才去掉；
# 冒号后要紧跟「└」（整段被聊天软件挤成一行时也认），中间不能有空行，对不上（没有 Saved to、不是图片扩展名）就原样留着，不猜。
_IMG = r"(?:png|jpe?g|webp|gif|bmp)"
_PROCESS = (
    re.compile(
        r"[ \t]*(?<![A-Za-z0-9])(?:[•●▪*-][ \t]*)?Generated[ \t]+Images?[ \t]*:\s*└"
        r"(?:(?!\n[ \t]*\n).)*?"
        r"Saved[ \t]+to[ \t]*:[ \t]*file://\S*(?:\s+\S*?)?\." + _IMG + r"\b[ \t]*",
        re.I | re.S),
    # 单独一行「Saved to: file:///…」（别的过程里出现的本机路径）
    re.compile(r"(?:^|(?<=\n))[ \t]*(?:└[ \t]*)?Saved[ \t]+to[ \t]*:[ \t]*file://\S*[ \t]*(?:\n|$)", re.I),
)
_BLANKS = re.compile(r"\n[ \t]*\n(?:[ \t]*\n)+")


def strip_process(text):
    """去掉答复里的过程数据（上面那种）。只影响发到微信的文字；发文件那边看的是原文。
    去掉以后什么都没剩（整条答复只有这一块）就说一句话，不发空的。"""
    if not isinstance(text, str) or ("Generated" not in text and "Saved" not in text):
        return text
    out = text
    for rule in _PROCESS:
        out = rule.sub("", out)
    if out == text:
        return text
    out = _BLANKS.sub("\n\n", out).strip()
    return out or "（生成了图片，没有别的文字）"


def _cut(text, limit):
    """在 limit 以内找一个好的断点：空行 > 换行 > 句号等 > 空格；都在前一半以内就硬切。"""
    if len(text) <= limit:
        return text, ""
    window = text[:limit]
    for sep in ("\n\n", "\n", "。", "！", "？", ". ", "；", " "):
        i = window.rfind(sep)
        if i >= limit // 2:
            i += len(sep)
            return text[:i].rstrip(), text[i:].lstrip("\n")
    return window, text[limit:]


def split(text, target, limit=LIMIT, max_parts=MAX_PARTS, who=None):
    """返回 (要发的几条, 是否放不下)。每条都已带前缀、都不超过 limit。放不下时最后一条是说明，全文要由调用方另存。
    who：发回群里的答复（设计 27 D6-2）开头写发话人「张三：」（分段时「张三（1/2）：」），不写 [claude]。"""
    def head(i=None, n=None):
        if who is not None:
            return "%s：" % who if i is None else "%s（%d/%d）：" % (who, i, n)
        return "[%s] " % target if i is None else "[%s %d/%d] " % (target, i, n)

    text = (text or "").strip()
    if not text:
        return [head() + "（没有可读的答复）"], False
    one = head()
    if len(one) + len(text) <= limit:
        return [one + text], False
    # 多段：前缀形如「[claude 1/3] 」，按最长的算，留出余量
    room = limit - len(head(max_parts, max_parts))
    parts, rest = [], text
    while rest and len(parts) < max_parts:
        part, rest = _cut(rest, room)
        parts.append(part)
    if not rest:
        n = len(parts)
        return [head(i + 1, n) + p for i, p in enumerate(parts)], False
    keep = parts[:max_parts - 1]
    n = len(keep) + 1
    out = [head(i + 1, n) + p for i, p in enumerate(keep)]
    out.append(head(n, n) + "答复全文 %d 字，太长，上面是开头部分；全文存在通讯区里" % len(text))
    return out, True


class Pacer:
    """发送节奏：wait() 返回这一条还要等几秒（0 表示现在就能发），sent() 记下发了一条。"""

    def __init__(self, clock=time.monotonic, min_gap=MIN_GAP, per_minute=PER_MINUTE):
        self.clock = clock
        self.min_gap = min_gap
        self.per_minute = per_minute
        self.times = collections.deque()

    def wait(self):
        now = self.clock()
        while self.times and now - self.times[0] >= 60:
            self.times.popleft()
        need = 0.0
        if self.times:
            need = max(need, self.times[-1] + self.min_gap - now)
        if len(self.times) >= self.per_minute:
            need = max(need, self.times[0] + 60 - now)
        return max(0.0, need)

    def sent(self):
        self.times.append(self.clock())
