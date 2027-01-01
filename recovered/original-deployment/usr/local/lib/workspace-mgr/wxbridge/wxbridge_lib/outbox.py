"""调度层：发件箱的新文件怎么认（设计 26 第 4.2 节）。纯逻辑。

每隔几秒看一次目标 out/ 的列表（名字、大小、修改时间）。新的 = 不在 sent.json 里的；
**写完了才算**：连续两次看到的大小和修改时间都一样、而且第一次看到它已经过了 3 秒（智能体可能还在写）。
内容变了的同名文件（大小、修改时间、sha256 不一样）算新的；只是 touch 了（内容一样）不重发。
一轮最多 5 个。不改动、不删除目标里的任何东西：记录只在通讯区的 sent.json 里。
"""
import time

STABLE_SECS = 3.0
PER_ROUND = 5
LEDGER_CAP = 500


class Ledger:
    """发过的：{name, size, mtime_ns, sha256}，最多 500 条，最旧的先丢。"""

    def __init__(self, store=None, name="sent.json"):
        self.store, self.file = store, name
        data = store.load(name, default=[]) if store is not None else []
        self.items = [i for i in data if isinstance(i, dict) and isinstance(i.get("name"), str)] if isinstance(data, list) else []

    def meta_seen(self, item):
        return any(i["name"] == item["name"] and i.get("size") == item["size"] and i.get("mtime_ns") == item["mtime_ns"]
                   for i in self.items)

    def content_seen(self, name, sha):
        return any(i["name"] == name and i.get("sha256") == sha for i in self.items)

    def add(self, item, sha):
        self.items.append({"name": item["name"], "size": item["size"], "mtime_ns": item["mtime_ns"], "sha256": sha})
        del self.items[:-LEDGER_CAP]
        self.save()

    def save(self):
        if self.store is not None:
            self.store.save(self.file, data=self.items)


class Scanner:
    def __init__(self, stable_after=STABLE_SECS, per_round=PER_ROUND, clock=time.time):
        self.stable_after, self.per_round, self.clock = stable_after, per_round, clock
        self.seen = {}   # name -> (size, mtime_ns, 第一次看到这个样子的时间)

    def scan(self, items, ledger):
        """items 是 ls out 的结果。返回这一轮可以去取的，最多 per_round 个，旧的在前。"""
        now = self.clock()
        names = {i["name"] for i in items}
        for gone in [n for n in self.seen if n not in names]:
            del self.seen[gone]
        ready = []
        for item in items:
            if ledger.meta_seen(item):
                self.seen.pop(item["name"], None)
                continue
            stamp = (item["size"], item["mtime_ns"])
            prev = self.seen.get(item["name"])
            if prev is None or prev[:2] != stamp:
                self.seen[item["name"]] = stamp + (now,)
                continue
            if now - prev[2] >= self.stable_after:
                ready.append(item)
        ready.sort(key=lambda i: (i["mtime_ns"], i["name"]))
        return ready[:self.per_round]
