#!/usr/bin/python3 -I
# managed-by: workspace-mgr
"""把工作区家目录里别人建的文件交还给工作区用户（ws-home-owner.service，root 常驻，每 5 秒看一轮）。

为什么要有它：管理员常以 root 往 /home/wsNN 里传文件（root 的 Mutagen、WinSCP、scp）。这些文件属主是 root，
Mutagen 还默认用 0600/0700 建，于是 wsNN 读不了、改不了、删不了，网页端（Orca 等以 wsNN 运行的程序）选不到、传不了这些文件。
wsNN-acl.service 以 wsNN 自己的身份运行，改不了 root 的文件，所以这一步只能由 root 来做。设计见 14-文件同步设计.md 第十二节。

做什么：每一套的家目录下（/home/<用户名>，没指定用户名就是 /home/wsNN；整个家目录，不只是 data）属主既不是 wsNN、也不是文件通道用户 wsNNf 的
普通文件、目录、符号链接，改成 wsNN:wsNN，补上属主的读写（目录和原来可执行的文件补上执行），去掉 setuid/setgid。
wsNN 自己的文件一概不动（权限是它自己的事）；wsNNf 的文件也不动（data 上的 ACL 已经让两边都能读写）。

root 在用户能控制的目录树里干活，安全靠这几条：
- 全程「目录文件描述符 + openat + O_NOFOLLOW」：不跟随任何符号链接，不按路径拼字符串；符号链接只改它自己（lchown）。
- 普通文件和目录先打开、再对打开的描述符 fstat/fchown/fchmod：判断和修改的是同一个 inode，中途被换掉也不会改到别处。
- 普通文件和符号链接的链接数必须是 1：防止把系统文件硬链接进来骗 root 交出去（fs.protected_hardlinks 关掉时也挡得住）。
- 不跨文件系统（挂进来的目录不进），设备文件、管道、套接字不碰，家目录本身属主不对就整套跳过。
- 日志只记数量，不记文件名。

为了快：每个目录记下 (inode → ctime, 子目录名单)。目录里新建、删除、改名进出、硬链接进来都会改这个目录的 ctime，
所以 ctime 没变的目录不用再读，只按名单进子目录；变了的才读一遍、逐个看里面的东西。
改了属主的目录，整个子树不看记录（整棵移进来的目录）。每小时一次全量，不看记录。

用法：ws-home-owner [wsNN ...]          全量做一次就退出（不给编号就是 workspace-ctl 记录里所有的套）
      ws-home-owner --loop 秒数          常驻，每隔这么多秒一轮（单元里用）
"""

import json
import os
import pwd
import re
import signal
import stat
import sys
import time

sys.dont_write_bytecode = True

HOME_ROOT = "/home"
STATE_FILE = "/var/lib/workspace-ctl/state.json"
WS_RE = re.compile(r"ws0[1-8]")
FULL_EVERY = 3600        # 秒：至少这么久做一次全量
MAX_DEPTH = 512
FILES_USER_SUFFIX = "f"
# ctime 是按时钟节拍（几毫秒）记的：同一个节拍里先被我们读、又被人放进东西的目录，ctime 看不出变化。
# 所以这么近之内变过的目录不记 ctime，下一轮一定重读。
RECENT_NS = 2 * 10 ** 9
SEP = "\0"               # 子目录名单用它连成一个字符串存（名字里不可能有 NUL），省内存

DIR_FLAGS = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC
FILE_FLAGS = os.O_RDONLY | os.O_NOFOLLOW | os.O_NONBLOCK | os.O_NOCTTY | os.O_CLOEXEC


def log(msg):
    sys.stderr.write("[home-owner] %s\n" % msg)
    sys.stderr.flush()


class Stats:
    def __init__(self):
        self.fixed = 0          # 交还了属主的
        self.skipped_links = 0  # 链接数不是 1 的，没动
        self.errors = 0

    def as_dict(self):
        return {"fixed": self.fixed, "skippedHardlinks": self.skipped_links, "errors": self.errors}


class Walker:
    """处理一个家目录。uid/gid 是要交还给的用户，keep 是不用改的属主（wsNN 和 wsNNf）。
    cache 是上一轮留下的 {目录 inode: (ctime_ns, 子目录名单)}，None 表示全量；这一轮的记录在 self.cache。"""

    def __init__(self, uid, gid, keep, cache=None):
        self.uid = uid
        self.gid = gid
        self.keep = frozenset(keep)
        self.old = cache
        self.cache = {}
        self.stats = Stats()

    # ---------------------------------------------------------------- 修一个

    def _owner_ok(self, st):
        return st.st_uid in self.keep

    @staticmethod
    def _new_mode(st):
        # setuid/setgid 一律去掉（目录的 setgid 也去：单元里 RestrictSUIDSGID 不让设这两位）
        mode = stat.S_IMODE(st.st_mode) & ~(stat.S_ISUID | stat.S_ISGID)
        if stat.S_ISDIR(st.st_mode) or mode & 0o111:
            return mode | 0o700
        return mode | 0o600

    def _fix_fd(self, fd, st):
        os.fchown(fd, self.uid, self.gid)
        os.fchmod(fd, self._new_mode(st))
        self.stats.fixed += 1

    def _fix_symlink(self, dir_fd, name, st):
        if st.st_nlink != 1:
            self.stats.skipped_links += 1
            return
        os.chown(name, self.uid, self.gid, dir_fd=dir_fd, follow_symlinks=False)
        self.stats.fixed += 1

    def _fix_file(self, dir_fd, name):
        fd = os.open(name, FILE_FLAGS, dir_fd=dir_fd)
        try:
            st = os.fstat(fd)
            if not stat.S_ISREG(st.st_mode) or self._owner_ok(st):
                return
            if st.st_nlink != 1:
                self.stats.skipped_links += 1
                return
            self._fix_fd(fd, st)
        finally:
            os.close(fd)

    # ---------------------------------------------------------------- 走

    def run(self, home_fd, dev):
        """从家目录（描述符由调用方负责关）往下走，深度优先。

        栈里每一层是 [目录描述符, 目录 inode, 还没进的子目录名, 这棵子树是否不看记录]。同时打开的描述符只有
        当前这条路径上的（不超过 MAX_DEPTH 个），不会因为一个目录里有几万个子目录就把描述符用光。"""
        st = os.fstat(home_fd)
        full = self.old is None
        stack = [[home_fd, st.st_ino, iter(self._one_dir(home_fd, st, full, dev)), full]]
        try:
            while stack:
                frame = stack[-1]
                name = next(frame[2], None)
                if name is None:
                    stack.pop()
                    if frame[0] != home_fd:
                        os.close(frame[0])
                    continue
                if len(stack) > MAX_DEPTH:
                    self._failed_in(frame[1])
                    continue
                try:
                    child = self._open_dir(frame[0], name, frame[3], dev)
                except FileNotFoundError:
                    continue
                except OSError:
                    self._failed_in(frame[1])
                    continue
                if child is None:
                    continue
                fd, cst, child_full = child
                try:
                    pending = self._one_dir(fd, cst, child_full, dev)
                except BaseException:
                    os.close(fd)
                    raise
                stack.append([fd, cst.st_ino, iter(pending), child_full])
        finally:
            for frame in stack:
                if frame[0] != home_fd:
                    os.close(frame[0])

    def _failed_in(self, ino):
        """这个目录里有东西没处理成：不记它的 ctime，下一轮重读（子目录名单照留，出错的子目录下一轮再进）。"""
        self.stats.errors += 1
        if ino in self.cache:
            self.cache[ino] = (None, self.cache[ino][1])

    def _open_dir(self, parent_fd, name, full, dev):
        """打开一个子目录，属主不对就交还。返回 (描述符, fstat, 子树是否不看记录)；挂进来的返回 None。"""
        fd = os.open(name, DIR_FLAGS, dir_fd=parent_fd)
        try:
            st = os.fstat(fd)
            if st.st_dev != dev:
                os.close(fd)
                return None
            if not self._owner_ok(st):
                self._fix_fd(fd, st)
                st = os.fstat(fd)
                full = True  # 整棵移进来的目录：里面的东西都要看
            return fd, st, full
        except BaseException:
            os.close(fd)
            raise

    def _one_dir(self, fd, st, full, dev):
        """处理一个目录里的文件和符号链接，返回要进的子目录名。"""
        known = None if full else self.old.get(st.st_ino)
        if known is not None and known[0] is not None and known[0] == st.st_ctime_ns:
            # 没变过：里面的普通文件、符号链接不会换属主，只按名单进子目录
            self.cache[st.st_ino] = known
            return known[1].split(SEP) if known[1] else []
        try:
            with os.scandir(fd) as it:
                names = [e.name for e in it]
        except OSError:
            self.stats.errors += 1
            return []
        subdirs = []
        errors = self.stats.errors
        for name in names:
            if self._visit(fd, name, dev):
                subdirs.append(name)
        # 用的是读之前拿的 ctime：读的过程中有人往里放东西，下一轮 ctime 对不上，会再读一遍。
        # 刚变过的（见 RECENT_NS）、这次有东西没改成的，不记 ctime，下一轮重读重试。
        recent = time.time_ns() - st.st_ctime_ns < RECENT_NS
        ctime = None if recent or self.stats.errors != errors else st.st_ctime_ns
        self.cache[st.st_ino] = (ctime, SEP.join(subdirs))
        return subdirs

    def _visit(self, fd, name, dev):
        """看一项（不是目录就当场处理）。返回它是不是要进的子目录。挂进来的目录不进、不改，也不记。"""
        try:
            st = os.stat(name, dir_fd=fd, follow_symlinks=False)
        except FileNotFoundError:
            return False
        except OSError:
            self.stats.errors += 1
            return False
        if st.st_dev != dev:
            return False
        if stat.S_ISDIR(st.st_mode):
            return True
        if self._owner_ok(st):
            return False
        try:
            if stat.S_ISREG(st.st_mode):
                self._fix_file(fd, name)
            elif stat.S_ISLNK(st.st_mode):
                self._fix_symlink(fd, name, st)
            # 设备、管道、套接字：不碰
        except FileNotFoundError:
            pass
        except OSError:
            self.stats.errors += 1
        return False


# ---------------------------------------------------------------- 工作区

USER_RE = re.compile(r"[a-z][a-z0-9_-]{1,15}")
USER_LIKE_ID_RE = re.compile(r"ws[0-9]+f?")
USER_MARK = "workspace-mgr %s"     # workspace-ctl 建的用户在 passwd 注释一栏写的（config.USER_MARK）


def _accounts():
    """{编号: 用户名}：workspace-ctl 的记录（2026-11-20 起用户名可以自己指定，家目录是 /home/<用户名>）。
    读不了记录（还没装 workspace-ctl 之类）就按老办法：/home 下名字是 ws01～ws08 的，用户名就是编号。"""
    try:
        with open(STATE_FILE, encoding="utf-8") as f:
            data = json.load(f)
        recs = data["workspaces"]
        if not isinstance(recs, dict):
            raise ValueError
    except (OSError, ValueError, KeyError, TypeError):
        try:
            return {n: n for n in os.listdir(HOME_ROOT) if WS_RE.fullmatch(n)}
        except OSError:
            return {}
    out = {}
    for ws_id, rec in recs.items():
        if WS_RE.fullmatch(ws_id) and isinstance(rec, dict):
            out[ws_id] = rec.get("user", ws_id)
    return out


def workspaces(requested):
    """[(编号, 用户名, uid, gid, 不用改的属主)]。只认 ws01～ws08、有这个用户、家目录正好是 /home/<用户名> 的；
    自己指定的用户名还要带 workspace-ctl 的标记（passwd 注释一栏），不是本系统建的账号不碰。"""
    accounts = _accounts()
    names = requested or sorted(accounts)
    out = []
    for ws_id in names:
        if not WS_RE.fullmatch(ws_id):
            log("不认识的编号，跳过")
            continue
        user = accounts.get(ws_id, ws_id)
        if user != ws_id and (not isinstance(user, str) or not USER_RE.fullmatch(user) or USER_LIKE_ID_RE.fullmatch(user)):
            log("%s 记录里的用户名不对，跳过" % ws_id)
            continue
        try:
            pw = pwd.getpwnam(user)
        except KeyError:
            continue
        if pw.pw_dir != HOME_ROOT + "/" + user or pw.pw_uid < 1000:
            log("%s 的家目录或 uid 不对，跳过" % ws_id)
            continue
        if user != ws_id and pw.pw_gecos != USER_MARK % ws_id:
            log("%s 的用户不是 workspace-ctl 建的，跳过" % ws_id)
            continue
        keep = {pw.pw_uid}
        try:
            keep.add(pwd.getpwnam(ws_id + FILES_USER_SUFFIX).pw_uid)
        except KeyError:
            pass
        out.append((ws_id, user, pw.pw_uid, pw.pw_gid, keep))
    return out


def process(name, uid, gid, keep, cache):
    """处理一套（name 是家目录的名字，也就是用户名）。返回 Walker（结果在 stats、cache）；家目录不对时返回 None。"""
    root_fd = os.open(HOME_ROOT, DIR_FLAGS)
    try:
        home_fd = os.open(name, DIR_FLAGS, dir_fd=root_fd)
    except OSError:
        return None
    finally:
        os.close(root_fd)
    try:
        st = os.fstat(home_fd)
        if st.st_uid != uid:
            log("家目录 %s 的属主不对，跳过" % name)
            return None
        walker = Walker(uid, gid, keep, cache)
        walker.run(home_fd, st.st_dev)
        return walker
    finally:
        os.close(home_fd)


class Loop:
    """常驻时各套的记录和上次全量的时间。"""

    def __init__(self):
        self.caches = {}
        self.last_full = {}
        self.last_report = {}

    def one_round(self, requested=(), force_full=False):
        now = time.monotonic()
        ok = True
        seen = set()
        for name, user, uid, gid, keep in workspaces(list(requested)):
            seen.add(name)
            full = force_full or name not in self.caches or now - self.last_full.get(name, now) >= FULL_EVERY
            walker = process(user, uid, gid, keep, None if full else self.caches[name])
            if walker is None:
                self.caches.pop(name, None)
                ok = False
                continue
            s = walker.stats
            # 交还了就记；没交还时，同样的「没动」「出错」只在数字变了时记一次（改不了的文件每轮都会数到）
            report = (s.skipped_links, s.errors)
            if s.fixed or (report != (0, 0) and report != self.last_report.get(name)):
                log("%s %s：交还 %d 个，链接数不是 1 没动 %d 个，出错 %d 个"
                    % (name, "全量" if full else "增量", s.fixed, s.skipped_links, s.errors))
            self.last_report[name] = report
            self.caches[name] = walker.cache
            if full:
                self.last_full[name] = now
        for name in list(self.caches):
            if name not in seen:
                del self.caches[name]
                self.last_full.pop(name, None)
                self.last_report.pop(name, None)
        return ok


def main(argv):
    if os.geteuid() != 0:
        log("要以 root 运行")
        return 2
    interval = None
    args = list(argv)
    if args[:1] == ["--loop"]:
        try:
            interval = float(args[1])
        except (IndexError, ValueError):
            interval = -1
        if not 1 <= interval <= 3600:
            log("用法：ws-home-owner --loop 秒数（1～3600）")
            return 2
        args = args[2:]
    if any(a.startswith("-") for a in args):
        log("用法：ws-home-owner [wsNN ...] | --loop 秒数")
        return 2
    loop = Loop()
    if interval is None:
        return 0 if loop.one_round(args, force_full=True) else 1
    signal.signal(signal.SIGTERM, lambda *_: sys.exit(0))
    log("开始：每 %g 秒一轮，每小时一次全量" % interval)
    while True:
        loop.one_round(args)
        time.sleep(interval)


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
