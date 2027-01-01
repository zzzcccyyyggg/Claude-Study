"""界面层：认出哪些气泡是新的，并记住看过的（设计 23 第 7.3 节「找新消息」、验收第 4 条）。

记最近 50 个气泡（只有左右和文字）在 bubbles.json。新截图的气泡序列和它对齐，对齐点之后的是新的。

对齐要容得下 OCR 的误差，D0 的 `bubbles.align_new`（要求一段连续的气泡全部对上）在假窗口上试跑时一半以上对不上：
- 有新消息时画面往上滚，**最上面那个气泡常常只露出半截**，OCR 出来的字和上次不一样；
- 同一个气泡两次 OCR 的结果会差一两个字（`$` 认成 `S`、空格多一个少一个），偶尔差得超过 0.9 的门槛。
所以改成打分：把上次序列的最后一个气泡依次对到这次的每个位置上，从后往前逐个比，数对上的个数；对上的最多、且至少占
重叠部分的六成的那个位置就是对齐点。个数一样时取靠后的（画面没动时新气泡是零个）。

对不上时（没有一个位置够六成）：
- 从来没记过（第一次启动、bubbles.json 被删或坏了）：**现在屏上的都当成看过的**，一条也不处理（不把历史消息交给智能体）；
- 记过但对不上（一下来了一整屏、对话被清空过）：**一条也不处理**，调用方回一句「可能漏了消息」。宁可漏，不重复。
  （以前想过「最后一个自己的气泡之后的都算新的」，假窗口试跑证明不行：人工模式下看过、没回话的消息会被再处理一遍。）
"""
from .common import similarity

KEEP = 50
MIN_RATIO = 0.6


def same(a, b):
    return a["side"] == b["side"] and similarity(a["text"], b["text"]) >= 0.9


def _score(previous, current, e):
    """上次的最后一个气泡对到 current[e]，从后往前比。返回 (对上的个数, 算数的个数)。
    屏上最上面那个气泡可能只露出半截，它对不上不算数。"""
    hits = n = 0
    for i in range(min(len(previous), e + 1)):
        if same(previous[-1 - i], current[e - i]):
            hits += 1
            n += 1
        elif e - i != 0:
            n += 1
    return hits, n


def align(previous, current):
    """返回 {"new": 新气泡（两边都有，调用方只处理对方的）, "how": 怎么对上的, "base": 新气泡之前的序列}。
    how："overlap"、"first"（第一次）、"empty"（记过、但上次对话是空的）、"lost"（对不上）。
    previous 是 None 表示从来没记过。处理完前 n 个新气泡后，看过的序列 = base + new[:n]。"""
    if previous is None:
        return {"new": [], "how": "first", "base": list(current)}
    if not previous:
        return {"new": list(current), "how": "empty", "base": []}
    best = None  # (对上的个数, e)
    for e in range(len(current)):
        hits, n = _score(previous, current, e)
        if hits and hits >= MIN_RATIO * n and (best is None or hits >= best[0]):
            best = (hits, e)
    if best is None:
        return {"new": [], "how": "lost", "base": list(current)}
    e = best[1]
    return {"new": list(current[e + 1:]), "how": "overlap", "base": list(previous)}


def slim(b):
    return {"side": b["side"], "text": b["text"]}


class Seen:
    """bubbles.json 的读写。每个新气泡**处理之前**先 commit 到它（先记下再处理）：处理到一半进程没了，
    重启后这条不会再交给智能体一遍——宁可漏一条（你会发现没有「已送达」），不让智能体收两遍。"""

    def __init__(self, store):
        self.store = store
        saved = store.load("bubbles.json", default=None)
        if not isinstance(saved, list):
            self.seq = None  # 从来没记过（或文件坏了）：第一次看到的都当成看过的
        else:
            self.seq = [slim(b) for b in saved
                        if isinstance(b, dict) and b.get("side") in ("L", "R") and isinstance(b.get("text"), str)]

    def plan(self, current):
        return align(self.seq, current)

    def commit(self, plan, n=None):
        """看过的序列改成 base + new[:n]（n 是 None 表示全部），落盘。"""
        new = plan["new"] if n is None else plan["new"][:n]
        self.seq = [slim(b) for b in plan["base"] + new][-KEEP:]
        self.store.save("bubbles.json", data=self.seq)
