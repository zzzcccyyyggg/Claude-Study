#!/usr/bin/python3 -I
# managed-by: workspace-mgr
"""文件通道的受限强制命令（设计 26 第六节）。

通讯区的钥匙在 authorized_keys 里写成 restrict,command="…/xfer-server <根目录>"：不管客户端要执行什么，
跑的都是这个程序；客户端要的话在环境变量 SSH_ORIGINAL_COMMAND 里，由这里按固定词表解释，别的一律拒绝。

词表（名字做百分号编码，所以命令行里只有 A-Za-z0-9._~%- 和单个空格，没有任何要 shell 去解释的东西）：
  ls in|out                       列名字、大小、修改时间，最多 200 项
  put <名> <字节数> <sha256>      数据从标准输入来，正好这么多字节，存进 in/；已有的文件不覆盖
  get <名>                        只读 out/；先输出一行 JSON 头，再输出数据
  sweep <天数>                    只删 in/ 里超过这么多天的普通文件（和超过 1 小时的临时文件）

根目录只有 in/ 和 out/ 两个子目录。所有文件操作都用「目录文件描述符 + openat + O_NOFOLLOW」：
拒绝符号链接和非普通文件，不接受任何路径，只接受名字。没有删除、改名、覆盖、写 out/、读 in/ 里内容的词。
回的错误只用固定词；日志只记「时间 动词 结果 字节数」，不记名字和内容。
"""

import hashlib
import json
import os
import re
import secrets
import signal
import stat
import sys
import time
import unicodedata
from urllib.parse import unquote

sys.dont_write_bytecode = True

TMP_PREFIX = ".xfer-tmp-"
REQUEST_RE = re.compile(r"[A-Za-z0-9._~%-]+( [A-Za-z0-9._~%-]+){0,3}")
SHA_RE = re.compile(r"[0-9a-f]{64}")
LOG_MAX = 256 * 1024


class Limits:
    max_file = 25 * 1024 * 1024
    max_dir_bytes = 500 * 1024 * 1024
    max_dir_files = 500
    ls_max = 200
    chunk = 64 * 1024
    deadline = 600  # 一次请求最多这么多秒（读不到数据的客户端不能一直占着）
    max_request = 600


class XferError(Exception):
    """code 是固定词：bad-request bad-name bad-size bad-hash too-big full not-found exists-different busy unavailable timeout。"""

    def __init__(self, code):
        super().__init__(code)
        self.code = code


# ---------------------------------------------------------------- 名字和请求

def valid_name(name):
    """名字：1～120 字节，不含 / \\ 和控制字符，不以 . 开头（也就挡住了 .xfer-tmp-），首尾不留空白，不以 . 结尾。"""
    if not name or len(name.encode("utf-8", errors="strict")) > 120:
        return False
    if name != name.strip() or name.endswith(".") or name.startswith("."):
        return False
    for ch in name:
        if ch in "/\\" or unicodedata.category(ch)[0] == "C":
            return False
    return True


def decode_name(encoded):
    try:
        name = unquote(encoded, encoding="utf-8", errors="strict")
        name.encode("utf-8")
    except (UnicodeError, ValueError):
        raise XferError("bad-name")
    if not valid_name(name):
        raise XferError("bad-name")
    return name


def parse_request(text, limits):
    if not text or len(text) > limits.max_request or not REQUEST_RE.fullmatch(text):
        raise XferError("bad-request")
    parts = text.split(" ")
    verb, args = parts[0], parts[1:]
    shape = {"ls": 1, "put": 3, "get": 1, "sweep": 1}
    if verb not in shape or len(args) != shape[verb]:
        raise XferError("bad-request")
    if verb == "ls" and args[0] not in ("in", "out"):
        raise XferError("bad-request")
    return verb, args


# ---------------------------------------------------------------- 目录

def open_dirs(root):
    """打开 root 下的 in/ 和 out/（不存在就建）。最后一级一律 O_NOFOLLOW：谁把 transfer、in、out 换成符号链接，都打不开。"""
    root = root.rstrip("/")
    if not root.startswith("/") or "\0" in root:
        raise XferError("unavailable")
    parent, leaf = os.path.split(root)
    flags = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC
    fds = {}
    try:
        parent_fd = os.open(parent or "/", flags)
        try:
            try:
                os.mkdir(leaf, 0o770, dir_fd=parent_fd)
            except FileExistsError:
                pass
            root_fd = os.open(leaf, flags, dir_fd=parent_fd)
        finally:
            os.close(parent_fd)
        try:
            for sub in ("in", "out"):
                try:
                    os.mkdir(sub, 0o770, dir_fd=root_fd)
                except FileExistsError:
                    pass
                fds[sub] = os.open(sub, flags, dir_fd=root_fd)
        finally:
            os.close(root_fd)
    except OSError:
        for fd in fds.values():
            os.close(fd)
        raise XferError("unavailable")
    return fds


def _regular_entries(fd):
    """目录里的普通文件：[(名字, stat)]。符号链接、目录、设备等一律不算；名字不合规的（含临时文件）也不算。"""
    out = []
    with os.scandir(fd) as it:
        for entry in it:
            try:
                st = entry.stat(follow_symlinks=False)
            except OSError:
                continue
            if stat.S_ISREG(st.st_mode):
                out.append((entry.name, st))
    return out


def _hash_regular(dir_fd, name, limit):
    """名字对应的普通文件的 sha256；不是普通文件、读不了、超过 limit 返回 None。不跟随符号链接。"""
    try:
        fd = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=dir_fd)
    except OSError:
        return None
    try:
        st = os.fstat(fd)
        if not stat.S_ISREG(st.st_mode) or st.st_size > limit:
            return None
        h = hashlib.sha256()
        with os.fdopen(fd, "rb", closefd=False) as f:
            while True:
                block = f.read(65536)
                if not block:
                    break
                h.update(block)
        return h.hexdigest()
    finally:
        os.close(fd)


# ---------------------------------------------------------------- 各个词

def do_ls(fds, args, stdin, limits, now):
    items = []
    for name, st in _regular_entries(fds[args[0]]):
        if valid_name(name):
            items.append({"name": name, "size": st.st_size, "mtime_ns": st.st_mtime_ns})
    items.sort(key=lambda i: i["name"])
    return {"ok": True, "items": items[:limits.ls_max], "truncated": len(items) > limits.ls_max}, 0


def do_put(fds, args, stdin, limits, now):
    name = decode_name(args[0])
    if not args[1].isdigit() or len(args[1]) > 12:
        raise XferError("bad-size")
    size = int(args[1])
    if size > limits.max_file:
        raise XferError("too-big")
    if not SHA_RE.fullmatch(args[2]):
        raise XferError("bad-hash")
    want = args[2]
    in_fd = fds["in"]

    entries = _regular_entries(in_fd)
    if any(n == name for n, _ in entries):
        same = _hash_regular(in_fd, name, limits.max_file) == want
        return {"ok": True, "result": "exists-same", "name": name} if same else _err("exists-different"), (0 if same else 1)
    try:
        os.lstat(name, dir_fd=in_fd)  # 同名但不是普通文件（符号链接、目录）：不碰
        raise XferError("exists-different")
    except FileNotFoundError:
        pass
    if len(entries) >= limits.max_dir_files or sum(st.st_size for _, st in entries) + size > limits.max_dir_bytes:
        raise XferError("full")

    tmp = TMP_PREFIX + secrets.token_hex(8)
    fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_EXCL | os.O_NOFOLLOW | os.O_CLOEXEC, 0o660, dir_fd=in_fd)
    try:
        h = hashlib.sha256()
        remaining = size
        with os.fdopen(fd, "wb", closefd=False) as out:
            while remaining:
                block = stdin.read(min(limits.chunk, remaining))
                if not block:
                    raise XferError("bad-size")
                h.update(block)
                out.write(block)
                remaining -= len(block)
            out.flush()
        os.fsync(fd)
        if h.hexdigest() != want:
            raise XferError("bad-hash")
        try:
            os.link(tmp, name, src_dir_fd=in_fd, dst_dir_fd=in_fd, follow_symlinks=False)
        except FileExistsError:
            same = _hash_regular(in_fd, name, limits.max_file) == want  # 刚好有人先放进去了
            if not same:
                raise XferError("exists-different")
            return {"ok": True, "result": "exists-same", "name": name}, 0
        return {"ok": True, "result": "stored", "name": name}, 0
    finally:
        os.close(fd)
        try:
            os.unlink(tmp, dir_fd=in_fd)
        except OSError:
            pass


def do_get(fds, args, stdin, limits, now):
    name = decode_name(args[0])
    try:
        fd = os.open(name, os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_CLOEXEC, dir_fd=fds["out"])
    except OSError:
        raise XferError("not-found")
    try:
        st = os.fstat(fd)
        if not stat.S_ISREG(st.st_mode):
            raise XferError("not-found")
        if st.st_size > limits.max_file:
            raise XferError("too-big")
        with os.fdopen(fd, "rb", closefd=False) as f:
            data = f.read(limits.max_file + 1)
    finally:
        os.close(fd)
    if len(data) > limits.max_file:
        raise XferError("too-big")
    return {"ok": True, "size": len(data), "sha256": hashlib.sha256(data).hexdigest(), "_data": data}, 0


def do_sweep(fds, args, stdin, limits, now):
    if not args[0].isdigit() or not (1 <= int(args[0]) <= 3650):
        raise XferError("bad-request")
    cutoff = now - int(args[0]) * 86400
    tmp_cutoff = now - 3600
    removed = 0
    for name, st in _regular_entries(fds["in"]):
        old = st.st_mtime < (tmp_cutoff if name.startswith(TMP_PREFIX) else cutoff)
        if old and (name.startswith(TMP_PREFIX) or valid_name(name)):
            try:
                os.unlink(name, dir_fd=fds["in"])
                removed += 1
            except OSError:
                pass
    return {"ok": True, "removed": removed}, 0


VERBS = {"ls": do_ls, "put": do_put, "get": do_get, "sweep": do_sweep}


def _err(code):
    return {"ok": False, "err": code}


# ---------------------------------------------------------------- 日志和入口

def write_log(path, verb, result, size):
    """只记 时间 动词 结果 字节数。写不了就算了：日志不能拦着传输。超过 256 KB 留一份旧的、从头再记。"""
    if not path:
        return
    try:
        if os.path.getsize(path) > LOG_MAX:
            os.replace(path, path + ".1")
    except OSError:
        pass
    try:
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_APPEND | os.O_NOFOLLOW | os.O_CLOEXEC, 0o600)
        try:
            os.write(fd, ("%s %s %s %s\n" % (time.strftime("%Y-%m-%dT%H:%M:%S"), verb, result, size)).encode("ascii"))
        finally:
            os.close(fd)
    except OSError:
        pass


def serve(root, request, stdin, stdout, limits=Limits, now=None, log_path=None):
    """处理一个请求，返回退出码。stdin、stdout 是二进制流。"""
    now = time.time() if now is None else now
    verb, size = "?", 0
    fds = {}
    try:
        verb, args = parse_request(request, limits)
        fds = open_dirs(root)
        reply, code = VERBS[verb](fds, args, stdin, limits, now)
        data = reply.pop("_data", None)
        size = reply.get("size", len(data) if data else 0)
        if verb == "put":
            size = int(args[1])
        stdout.write((json.dumps(reply, ensure_ascii=False) + "\n").encode("utf-8"))
        if data is not None:
            stdout.write(data)
        stdout.flush()
        write_log(log_path, verb, "ok" if reply.get("ok") else reply.get("err", "error"), size)
        return code
    except XferError as exc:
        stdout.write((json.dumps(_err(exc.code)) + "\n").encode("utf-8"))
        stdout.flush()
        write_log(log_path, verb, exc.code, 0)
        return 1
    except Exception:
        # 不回异常文字（可能带路径）；固定词
        stdout.write((json.dumps(_err("unavailable")) + "\n").encode("utf-8"))
        stdout.flush()
        write_log(log_path, verb, "unavailable", 0)
        return 1
    finally:
        for fd in fds.values():
            try:
                os.close(fd)
            except OSError:
                pass


def main(argv=None, environ=None):
    argv = sys.argv if argv is None else argv
    environ = os.environ if environ is None else environ
    if len(argv) != 2:
        sys.stdout.buffer.write(b'{"ok": false, "err": "bad-request"}\n')
        return 1
    os.umask(0o007)

    def on_alarm(signum, frame):
        raise XferError("timeout")

    signal.signal(signal.SIGALRM, on_alarm)
    signal.alarm(Limits.deadline)
    home = environ.get("HOME", "")
    log_path = os.path.join(home, "xfer.log") if home.startswith("/") else None
    return serve(argv[1], environ.get("SSH_ORIGINAL_COMMAND", ""), sys.stdin.buffer, sys.stdout.buffer, log_path=log_path)


if __name__ == "__main__":
    sys.exit(main())
