"""收图片和文件（设计 26 第 4.1 节第 2～4 步）：界面层右键「复制」拿到的东西 → 检查 → 上传到目标工作区的 in/。

界面层给的（chat.copy_any）：
    {"kind": "image", "data": 剪贴板里的 image/png 字节}     D4-0：尺寸和原图一样，字节不一样（微信重新编码过）
    {"kind": "file", "path": 剪贴板 text/uri-list 里的本地路径}  D4-0：指向微信下载目录里的原件，字节一致
返回 {"ok": True, "name": 在 in/ 里的名字} 或 {"ok": False, "why": 固定英文词, "text": 回到微信的一句话}。

文件路径来自剪贴板，只认：家目录下面、普通文件、不是符号链接、不超过上限。还没下载完（文件还不在）就等一会儿再看。
回的话、日志里**不带文件名、不带内容**。
"""
import os
import stat
import time

from . import fileguard
from .common import HOME
from .xfer_client import XferError

WAIT_DOWNLOAD = 20     # 秒：文件还没出现在下载目录里时最多等多久
RENAME_MAX = 9         # 同名不同内容：名-2 … 名-9

TEXT = {
    "not-configured": "收到了图片或文件，但文件通道还没打开，没有转过去。请在管理页面打开这个通讯区的「文件通道」开关，再重发",
    "not-fetched": "这个图片或文件没取到，没有转过去，请重发",
    "not-downloaded": "这个文件还没下载到通讯区，没有转过去。等手机上显示发送完成后再重发",
    "type": "这个文件的类型不收（只收 png、jpg、gif、webp 图片和 txt、md、json、csv、log、pdf、docx、xlsx、pptx、zip），没有转过去",
    "too-big": "文件太大（图片最多 10 MB，文件最多 20 MB），没有转过去",
    "name-ext-mismatch": "文件的扩展名和内容对不上，没有转过去",
    "empty": "收到的是空文件，没有转过去",
    "image": "图片处理不了（太大或格式不对），没有转过去",
    "unreachable": "图片或文件没送到工作区（文件通道暂时不通），请稍后重发",
    "name-taken": "工作区里同名的文件太多了，没有转过去。请改个文件名再发",
}


def fail(why):
    return {"ok": False, "why": why, "text": TEXT[why]}


def _with_suffix(name, n):
    stem, dot, ext = name.rpartition(".")
    return "%s-%d.%s" % (stem, n, ext) if dot and stem else "%s-%d" % (name, n)


def read_local(path, home=HOME, limit=fileguard.MAX_FILE):
    """读剪贴板给的本地文件。返回字节；不在返回 None；不该读的（家目录外、符号链接、不是普通文件、太大）抛 ValueError。"""
    if not isinstance(path, str) or not path.startswith("/") or "\x00" in path:
        raise ValueError("path")
    real = os.path.realpath(path)
    if real != os.path.normpath(path) or not real.startswith(home.rstrip("/") + "/"):
        raise ValueError("path")
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | getattr(os, "O_NONBLOCK", 0))
    except FileNotFoundError:
        return None
    except OSError:
        raise ValueError("path")
    try:
        st = os.fstat(fd)
        if not stat.S_ISREG(st.st_mode):
            raise ValueError("path")
        if st.st_size > limit:
            raise ValueError("too-big")
        chunks, total = [], 0
        while True:
            chunk = os.read(fd, 1 << 20)
            if not chunk:
                break
            total += len(chunk)
            if total > limit:
                raise ValueError("too-big")
            chunks.append(chunk)
        return b"".join(chunks)
    finally:
        os.close(fd)


class Inbound:
    def __init__(self, client, clock=time.time, sleep=time.sleep, home=HOME, wait=WAIT_DOWNLOAD, localtime=time.localtime):
        self.client, self.clock, self.sleep, self.home, self.wait = client, clock, sleep, home, wait
        self.localtime = localtime
        self.seq = 0

    def configured(self):
        return self.client is not None and self.client.configured()

    def _fetch(self, att):
        """(原名或 None, 字节) 或 fail(...)。"""
        if att.get("kind") == "image":
            data = att.get("data")
            return (None, data) if data else fail("not-fetched")
        path = att.get("path")
        deadline = self.clock() + self.wait
        while True:
            try:
                data = read_local(path, self.home)
            except ValueError as exc:
                return fail("too-big" if str(exc) == "too-big" else "not-fetched")
            if data is not None:
                return os.path.basename(path), data
            if self.clock() >= deadline:
                return fail("not-downloaded")
            self.sleep(1.0)

    def receive(self, att):
        if not self.configured():
            return fail("not-configured")
        got = self._fetch(att)
        if isinstance(got, dict):
            return got
        name, data = got
        self.seq += 1
        check = fileguard.check_inbound(name, data, self.localtime(), self.seq)
        if not check["ok"]:
            return fail(check["reason"])
        if check["kind"] == "image":
            prepared = fileguard.prepare_image(data, check["ext"])
            if prepared is None:
                return fail("image")
            data = prepared[0]
        base = check["name"]
        for n in range(1, RENAME_MAX + 1):
            name = base if n == 1 else _with_suffix(base, n)
            try:
                self.client.put(name, data)
                return {"ok": True, "name": name, "kind": check["kind"]}
            except XferError as exc:
                if exc.code == "exists-different":
                    continue
                if exc.code == "not-configured":
                    return fail("not-configured")
                if exc.code in ("too-big", "bad-size"):
                    return fail("too-big")
                return fail("unreachable")
        return fail("name-taken")
