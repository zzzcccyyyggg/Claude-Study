"""微信桥的状态目录 ~/.wxbridge/（设计 23 第 3.6 节）：0700，所有写入先写临时文件再改名，文件 0600。

| 文件 | 内容 |
| config.json | 主控名、目标表、阈值（你改；改完重新加载） |
| bubbles.json | 最近 50 个气泡（只有左右和文字），去重、重启接着做 |
| pending.json | 等 /确认 的那一条 |
| route.json | 当前目标（「最近一次用的目标」）和当时设置里这个号的智能体（default）；设置改了就以设置为准 |
| queue/<目标>.json | 这个目标的待发消息（重启、ws01 不可达时不丢） |
| sendq.json | 要发回微信的话（智能体的答复、微信桥自己的回复），发出去一条删一条 |
| held/ | 被过滤拦下的答复（第十节） |
| outbox/ | 太长、没发全的答复全文 |
| status.json | 运行状态（/桥、管理页面读它；只有元数据） |
| pause | 存在即人工模式 |
| diag/ | D0 诊断的结果（不归这里管） |

日志只记元数据，不记正文。正文只在 queue/、sendq.json、pending.json、bubbles.json、held/、outbox/ 里，都在 0700 的目录下。"""
import json
import os
import threading
import time

def default_root():
    """每次调用时读。测试在导入之后才设置 WXBRIDGE_HOME，启动时也要认当前的家目录。"""
    return os.environ.get("WXBRIDGE_HOME") or os.path.join(os.path.expanduser("~"), ".wxbridge")


class Store:
    def __init__(self, root=None):
        self.root = root or default_root()

    def path(self, *parts):
        os.makedirs(self.root, mode=0o700, exist_ok=True)
        os.chmod(self.root, 0o700)
        if len(parts) > 1:
            d = os.path.join(self.root, *parts[:-1])
            os.makedirs(d, mode=0o700, exist_ok=True)
        return os.path.join(self.root, *parts)

    def load(self, *parts, default=None):
        try:
            with open(self.path(*parts), encoding="utf-8") as f:
                return json.load(f)
        except (OSError, ValueError):
            return default

    def save(self, *parts, data):
        path = self.path(*parts)
        # 临时文件名带上线程：几个线程（各目标的调度线程、发文件的线程）同时存同一个文件时，以前用的是同一个临时文件，
        # 一个改完名另一个就找不到它了（FileNotFoundError），那一轮的事就做了一半
        tmp = "%s.%d.%d.tmp" % (path, os.getpid(), threading.get_ident())
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC | os.O_NOFOLLOW, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            json.dump(data, f, ensure_ascii=False, indent=1)
            f.flush()
            os.fsync(f.fileno())
        os.replace(tmp, path)
        return path

    def write_text(self, *parts, text):
        """held/、outbox/ 里的全文。返回文件名（不含目录），回给你看的话里只说文件名。"""
        path = self.path(*parts)
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
        with os.fdopen(fd, "w", encoding="utf-8") as f:
            f.write(text)
        return os.path.basename(path)

    def write_bytes(self, *parts, data):
        """暂存、拦下的文件（xfer/out/、held/）。0600，不覆盖已有的。返回完整路径。"""
        path = self.path(*parts)
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW, 0o600)
        with os.fdopen(fd, "wb") as f:
            f.write(data)
        return path

    def exists(self, *parts):
        return os.path.exists(self.path(*parts))

    def remove(self, *parts):
        try:
            os.unlink(self.path(*parts))
        except FileNotFoundError:
            pass

    def touch(self, *parts):
        path = self.path(*parts)
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_NOFOLLOW, 0o600)
        os.close(fd)


def stamp(now=None):
    """文件名用的时间戳：20261116-093012。"""
    return time.strftime("%Y%m%d-%H%M%S", time.localtime(now if now is not None else time.time()))
