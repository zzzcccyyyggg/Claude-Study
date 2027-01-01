"""调度层：附件和文字合成一条话（设计 26 第 4.3 节）。纯逻辑，时间由调用方给，好测。

规则（管理员 2026-11-17 第二次定，为了回复快）：**文字不等，只合并「先图片或文件、后文字」**。
- 文字进来时没有正在等的一批：马上交出去（不等 5 秒）；
- 图片或文件进来：开一批（或接着上一批），从它**处理完**（已经上传到工作区）算起等 window 秒（默认 10）；
  这段时间里来的文字、图片、文件都进这一批；说明（文字）到了以后只再等 text_wait 秒（默认 3），看后面还有没有图；
- 到时间没有新的就收尾：整批合成**一条**话，文字按先后用换行接起来，后面是各个附件的路径；
- 2026-11-18 真机：先发图、再打一句说明，没合成一条。当时按「看到图片」算 5 秒，可微信桥右键复制、上传图片就要好几秒，
  手机上打一句话也要好几秒，等它看到那句话，5 秒早过了（而且每轮开头还会把到时间的一批先交出去）。
  所以从处理完算、放宽到 10 秒，说明到了就快收尾（不白等 10 秒）；画面有没读的变化时不收尾（调用方 hold）；
- 一批最多 MAX_REFS 个附件，第 6 个另起一批；一批最长 total 秒（默认 60），到了就收尾；
- 「先文后图」不合并：文字已经交出去了，图片单独一条（第一次定的是前后都合并，代价是每条文字都晚 5 秒，管理员改了）；
- 命令（/停、/新 …）不进批：调用方先把这一批收尾再执行命令，先后顺序不乱。

交给智能体的话里，除了你的原话，只有路径，写法和你在 Orca 里自己引用文件一样：<原话> @data/transfer/in/<名>。
路径相对智能体终端的工作目录；引用前缀 ref_prefix 默认 @（Codex 等不认的换成空）。
"""
import re
import time

MAX_REFS = 5
WINDOW = 10.0      # 秒：图片或文件处理完（已经上传）以后，等后面的说明等多久
TEXT_WAIT = 3.0    # 秒：说明到了以后再等多久（看后面还有没有图），然后马上合成一条交出去
TOTAL = 60.0


def format_message(text, names, prefix="@", base="data/transfer/in"):
    """names：上传后在目标 in/ 里的名字（已经清洗过，没有空格和特殊字符）。"""
    refs = ["%s%s/%s" % (prefix, base.strip("/"), n) for n in names]
    parts = ([text.strip()] if text and text.strip() else []) + refs
    return " ".join(parts)


_PATH_MENTION = re.compile(r"(?<!\S)@(?=[^\s@]*/)")   # 词首的 @，这个词里有斜杠（是路径）


def for_agent(agent, text):
    """交给哪个智能体，就按它输入框的脾气改一下（只改 Codex）。

    2026-11-18 真机：Codex 收到「44 @data/transfer/in/img-….jpg」后话停在输入框里，没发出去。开发机上 codex-cli 0.167.1
    复现：粘贴进去的话最后一个词以 @ 开头、又能找到文件时，Codex 弹出「提及」列表（enter/tab insert · esc close），
    第一下回车只是把列表里的路径填进框里，要第二下回车才发。Orca 只按一下。所以给 Codex 的话：
    - 路径前面的 @ 去掉（Codex 不靠 @ 认文件，弹出列表选了以后框里也是不带 @ 的路径；原话里自己写的路径也一样）；
    - 最后一个词还以 @ 开头（例如原话结尾是「@张三」），后面补一个空格，列表就不弹（同一台机器上试过）。
    Claude Code 照旧带 @（它靠 @ 把文件附上，D4-2 真机先图后文合成一条是好的）。"""
    if agent != "codex" or "@" not in text:
        return text
    text = _PATH_MENTION.sub("", text)
    words = text.split()
    if words and words[-1].startswith("@"):
        text = text.rstrip() + " "
    return text


class Batcher:
    """items：[{"kind": "text", "target": 目标, "text": 原话} | {"kind": "file", "name": 上传后的名字}]，按到达的先后。
    时间用墙上时间（重启后接着算）；store 不是 None 时每次改动都存到 batch.json。"""

    def __init__(self, window=WINDOW, total=TOTAL, clock=time.time, store=None, prefix="@", base="data/transfer/in",
                 text_wait=TEXT_WAIT):
        self.window, self.total, self.clock, self.store = window, total, clock, store
        self.text_wait = text_wait
        self.prefix, self.base = prefix, base
        self.batch = None   # {"items": [...], "started": t, "last": t}
        if store is not None:
            saved = store.load("batch.json", default=None)
            if isinstance(saved, dict) and isinstance(saved.get("items"), list) and saved["items"]:
                last = float(saved.get("last") or 0)
                self.batch = {"items": [i for i in saved["items"] if isinstance(i, dict) and i.get("kind") in ("text", "file")],
                              "started": float(saved.get("started") or 0), "last": last,
                              "until": float(saved.get("until") or last + self.window)}
        self.out = []       # 已经收尾、等 take() 取走的

    def _save(self):
        if self.store is not None:
            self.store.save("batch.json", data=self.batch or {})

    def _expired(self, now):
        b = self.batch
        return b is not None and (now > b["until"] or now - b["started"] >= self.total)

    def _close(self):
        b, self.batch = self.batch, None
        if not b or not b["items"]:
            return
        files = [i["name"] for i in b["items"] if i["kind"] == "file"]
        texts = [i for i in b["items"] if i["kind"] == "text"]
        if not files:
            self.out += [(i.get("target"), i["text"]) for i in texts]
            return
        target = texts[0].get("target") if texts else None
        words = "\n".join(i["text"] for i in texts)
        self.out.append((target, format_message(words, files, self.prefix, self.base)))

    def _add(self, item, at):
        if self._expired(at):
            self._close()
        if item["kind"] == "file" and self.batch is not None and \
                sum(1 for i in self.batch["items"] if i["kind"] == "file") >= MAX_REFS:
            self._close()
        if self.batch is None:
            self.batch = {"items": [], "started": at, "last": at, "until": at}
        self.batch["items"].append(item)
        self.batch["last"] = max(self.batch["last"], at)
        wait = self.window if item["kind"] == "file" else self.text_wait
        if item["kind"] == "file":
            self.batch["until"] = max(self.batch["until"], at + wait)
        else:
            self.batch["until"] = at + wait   # 说明到了：不再等满 10 秒
        self._save()

    def add_text(self, target, text, at=None):
        at = self.clock() if at is None else at
        if self.batch is None or self._expired(at):
            if self.batch is not None:
                self._close()
                self._save()
            self.out.append((target, text))   # 没有在等的图片或文件：马上交出去
            return
        self._add({"kind": "text", "target": target, "text": text}, at)

    def add_file(self, name, at=None):
        self._add({"kind": "file", "name": name}, self.clock() if at is None else at)

    def take(self, force=False, hold=False):
        """收尾到时间的（force：不管时间，现在就收尾；hold：画面上还有没读的变化，只在到了最长时间时才收尾），
        返回 [(目标或 None, 话)]，按先后。目标是 None 时由调用方用当前目标。"""
        now = self.clock()
        due = self._expired(now) if not hold else (self.batch is not None and now - self.batch["started"] >= self.total)
        if self.batch is not None and (force or due):
            self._close()
            self._save()
        out, self.out = self.out, []
        return out

    def waiting(self):
        return self.batch is not None
