"""host-clean：根分区清理（设计 32，管理员 2026-12-09）。

安装面板检测到根分区可用不足 4000 MB 时报「根分区可用空间不足 4 GB」。这里给出能清的东西，并按管理员勾选的去清：

- host-clean scan：只读。根分区的可用量、每一项能腾出多少、每套家目录的总占用和里面最大的几个目录、没用上的数据盘。
- host-clean run：标准输入一行 JSON {"items": [...]}，编号只能是 scan 给出的那几种形状。逐项清，回报每一项的结果。
- host-clean auto：只由 setup.sh 以 root 执行（sudoers 里没有）：第一组（系统）全做，再加上两个上限。

第二组在工作区的家目录和私有 /tmp 里删东西，那里的内容是工作区自己能控制的（能把任何一级换成符号链接），所以：
- 从可信的起点（/home、/tmp、/var/tmp）开始，每一级都用 O_NOFOLLOW 打开，删除用目录描述符逐级做，从不跟随符号链接；
- 只删属主是这一套的东西（家目录的属主就是这一套的 uid，工作区改不了它）；
- 输出里只有固定的说明文字、编号、字节数、家目录里的相对路径（只给第三组的大目录），不放文件内容。
"""

import json
import os
import re
import sqlite3
import stat
import time
from dataclasses import dataclass

from . import config, errors
from .errors import CtlError

THRESHOLD_MB = 4000
TMP_AGE_SECONDS = 3 * 24 * 3600
JOURNAL_KEEP = "200M"
JOURNAL_KEEP_BYTES = 200 * 1024 * 1024
JOURNALD_TEXT = (config.MANAGED_MARKER + "\n"
                 "# 设计 32：系统日志最多 300 MB（workspace-ctl host-clean 写的）\n"
                 "[Journal]\nSystemMaxUse=300M\n")
SNAP_RETAIN = "2"
ORCA_UPDATE_UNIT = "workspace-orca-update.service"
BIG_MIN_BYTES = 100 * 1024 * 1024
BIG_MAX = 5
WALK_BUDGET = 3_000_000
SCAN_SECONDS = 90
MAX_ITEMS = 64
LOCK_NAME = "host-clean.lock"

# 第二组：能自动重新生成的下载缓存（家目录里的相对路径）
CACHE_DIRS = ((".cache", "pip"), (".npm", "_cacache"), (".cache", "go-build"), ("go", "pkg", "mod"))
ORCA_ARTIFACTS = (".orca", "orcad-artifacts")
ORCA_PLATFORMS = ("linux-x64-glibc", "linux-arm64-glibc")
ORCA_RUNTIMES = "runtimes"
ORCA_JOURNAL = "agent-session-journal.db"
ORCA_DOMAIN = "agent-session-domain.db"
ORCA_COPY_KEY = "journal.legacy-source-copy.v1"
ORCA_CONVERTED_KEY = "journal.legacy-converted-by.v1"

OLD_BIN_RE = re.compile(r"[A-Za-z0-9._+-]{1,120}\.old\Z")
ORCA_DEB_RE = re.compile(r"orca-ide_[0-9A-Za-z.+~-]{1,60}_(?:amd64|arm64)\.deb\Z")
# 这一套各单元的私有 /tmp：/tmp/systemd-private-<启动号>-ws01.service-<随机>、…-ws01-desktop.service-…
PRIVATE_TMP_RE = re.compile(r"systemd-private-[0-9a-f]{32}-(ws0[1-8])(?:-[A-Za-z0-9_.@:\\-]{1,80})?\.service-[A-Za-z0-9]{1,16}\Z")
# 私有 /tmp 里不动的：图形界面的套接字目录和显示锁
TMP_KEEP_RE = re.compile(r"\.(?:X11|ICE|XIM|font|Test)-unix\Z|\.X[0-9]{1,4}-lock\Z")
SNAP_NAME_RE = re.compile(r"[a-z0-9][a-z0-9-]{0,39}\Z")
SNAP_REV_RE = re.compile(r"[0-9]{1,12}\Z")
SYSTEM_ITEMS = ("apt-cache", "snap-old", "journal", "orca-debs")
WS_KINDS = ("caches", "old-bins", "orca-old", "orca-journal", "tmp")
ITEM_RE = re.compile(r"(?:apt-cache|snap-old|journal|orca-debs|(ws0[1-8]):(caches|old-bins|orca-old|orca-journal|tmp))\Z")
WHOLE_DISK_RE = re.compile(r"(?:sd[a-z]{1,2}|vd[a-z]{1,2}|xvd[a-z]{1,2}|nvme[0-9]{1,2}n[0-9]{1,2})\Z")

_DIR = os.O_RDONLY | os.O_DIRECTORY | os.O_NOFOLLOW | os.O_CLOEXEC


@dataclass
class Paths:
    """主机上的位置。只有测试会换。"""
    root_mount: str = "/"
    homes: str = config.HOMES_ROOT
    tmp_dirs: tuple = ("/tmp", "/var/tmp")
    proc: str = "/proc"
    apt_archives: str = "/var/cache/apt/archives"
    snaps: str = "/var/lib/snapd/snaps"
    var_tmp: str = "/var/tmp"
    journald_dir: str = "/etc/systemd/journald.conf.d"
    journald_name: str = "50-workspace-mgr.conf"
    partitions: str = "/proc/partitions"
    mounts: str = "/proc/self/mounts"
    swaps: str = "/proc/swaps"
    lock_dir: str = config.STATE_DIR


class _OutOfBudget(Exception):
    pass


class _Budget:
    """一次扫描最多看多少项、最多多久。用完了就停，结果里标 partial。"""

    def __init__(self, entries, seconds, monotonic=time.monotonic):
        self.left = entries
        self.deadline = monotonic() + seconds
        self.monotonic = monotonic
        self.exhausted = False

    def spend(self, n=1):
        self.left -= n
        if self.left < 0 or self.monotonic() > self.deadline:
            self.exhausted = True
            raise _OutOfBudget()


# ---------------------------------------------------------------- 不跟随链接的文件操作

def _close(fd):
    if fd is not None:
        try:
            os.close(fd)
        except OSError:
            pass


def _open_chain(start, parts):
    """从可信的起点 start（绝对路径）开始，逐级用 O_NOFOLLOW 打开目录。返回最后一级的描述符（调用方关）。"""
    fd = os.open(start, _DIR)
    try:
        for part in parts:
            nfd = os.open(part, _DIR, dir_fd=fd)
            os.close(fd)
            fd = nfd
        return fd
    except BaseException:
        _close(fd)
        raise


def _size_of(st):
    return st.st_blocks * 512


def _counted(st, seen):
    """要不要把这一项的占用算进去：硬链接（同一个 inode 有好几个名字）只算第一次见到的那个（复审 R07，和 du 一样）。
    seen 是 None 时不去重。"""
    if seen is None or stat.S_ISDIR(st.st_mode) or st.st_nlink < 2:
        return True
    key = (st.st_dev, st.st_ino)
    if key in seen:
        return False
    seen.add(key)
    return True


def _root_dev(paths):
    """根分区的设备号。家目录、目录是不是在根分区上，都和它比（复审 R07：以前和家目录所在的盘比）。"""
    return os.stat(paths.root_mount).st_dev


def _walk(dir_fd, budget, inodes=frozenset(), seen=None):
    """目录里（不含它自己）的总占用、最新的修改时间、有没有哪一项的 (设备号, inode) 在 inodes 里。
    不跟随链接，不跨到别的文件系统（挂进来的数据盘不算根分区的，也不碰）。seen：硬链接去重用，见 _counted。"""
    total, newest, hit = 0, 0.0, False
    dev = os.fstat(dir_fd).st_dev
    with os.scandir(dir_fd) as it:
        for entry in it:
            budget.spend()
            try:
                st = entry.stat(follow_symlinks=False)
            except OSError:
                continue
            if st.st_dev != dev:
                continue
            if _counted(st, seen):
                total += _size_of(st)
            newest = max(newest, st.st_mtime)
            if (st.st_dev, st.st_ino) in inodes:
                hit = True
            if stat.S_ISDIR(st.st_mode):
                try:
                    fd = os.open(entry.name, _DIR, dir_fd=dir_fd)
                except OSError:
                    continue
                try:
                    sub_total, sub_newest, sub_hit = _walk(fd, budget, inodes, seen)
                finally:
                    os.close(fd)
                total += sub_total
                newest = max(newest, sub_newest)
                hit = hit or sub_hit
    return total, newest, hit


def _measure(parent_fd, name, budget, inodes=frozenset(), seen=None):
    """parent 里的 name（不跟随链接）：(lstat, 总占用, 最新修改时间, 在不在用)。不存在抛 FileNotFoundError。"""
    st = os.stat(name, dir_fd=parent_fd, follow_symlinks=False)
    if st.st_dev != os.fstat(parent_fd).st_dev:
        return st, 0, st.st_mtime, False  # 别的文件系统挂在这里：不算、不看
    total = _size_of(st) if _counted(st, seen) else 0
    newest, hit = st.st_mtime, (st.st_dev, st.st_ino) in inodes
    if stat.S_ISDIR(st.st_mode):
        fd = os.open(name, _DIR, dir_fd=parent_fd)
        try:
            sub_total, sub_newest, sub_hit = _walk(fd, budget, inodes, seen)
        finally:
            os.close(fd)
        total += sub_total
        newest = max(newest, sub_newest)
        hit = hit or sub_hit
    return st, total, newest, hit


def _empty_dir(dir_fd, uid):
    """把目录里属主是 uid 的东西都删掉（不跟随链接）。返回 (腾出的字节, 有没有删不掉的)。"""
    freed, left = 0, False
    with os.scandir(dir_fd) as it:
        names = [entry.name for entry in it]
    for name in names:
        got, stuck = _remove(dir_fd, name, uid)
        freed += got
        left = left or stuck
    return freed, left


def _remove(parent_fd, name, uid):
    """删 parent 里的 name：属主不是 uid 的不动。目录先清空再删。返回 (腾出的字节, 有没有删不掉的)。"""
    try:
        st = os.stat(name, dir_fd=parent_fd, follow_symlinks=False)
    except FileNotFoundError:
        return 0, False
    except OSError:
        return 0, True
    if st.st_uid != uid:
        return 0, True
    try:
        if st.st_dev != os.fstat(parent_fd).st_dev:
            return 0, True  # 挂载点（别的文件系统）：不删
    except OSError:
        return 0, True
    if stat.S_ISDIR(st.st_mode):
        try:
            fd = os.open(name, _DIR, dir_fd=parent_fd)
        except OSError:
            return 0, True
        try:
            freed, left = _empty_dir(fd, uid)
        finally:
            os.close(fd)
        if left:
            return freed, True
        try:
            os.rmdir(name, dir_fd=parent_fd)
        except OSError:
            return freed, True
        return freed + _size_of(st), False
    try:
        os.unlink(name, dir_fd=parent_fd)
    except FileNotFoundError:
        return 0, False
    except OSError:
        return 0, True
    return _size_of(st), False


# ---------------------------------------------------------------- 进程在用什么

def _proc_inodes(proc):
    """所有进程的 (可执行文件), (可执行文件、工作目录、打开的文件) 的 (设备号, inode)。
    按 inode 比，不按路径：工作区的进程在自己的挂载空间里，路径和主机上看到的不一样（私有 /tmp 尤其如此）。"""
    exes, used = set(), set()
    try:
        pids = [name for name in os.listdir(proc) if name.isdigit()]
    except OSError:
        return frozenset(), frozenset()
    for pid in pids:
        base = proc + "/" + pid
        for link in ("exe", "cwd"):
            try:
                st = os.stat(base + "/" + link)
            except OSError:
                continue
            used.add((st.st_dev, st.st_ino))
            if link == "exe":
                exes.add((st.st_dev, st.st_ino))
        try:
            fds = os.listdir(base + "/fd")
        except OSError:
            continue
        for fd in fds:
            try:
                st = os.stat(base + "/fd/" + fd)
            except OSError:
                continue
            used.add((st.st_dev, st.st_ino))
    return frozenset(exes), frozenset(used)


# ---------------------------------------------------------------- 根分区、数据盘

def _disk(paths):
    try:
        v = os.statvfs(paths.root_mount)
    except OSError:
        return {"freeMB": None, "totalMB": None, "thresholdMB": THRESHOLD_MB}
    mb = 1024 * 1024
    return {"freeMB": v.f_bavail * v.f_frsize // mb, "totalMB": v.f_blocks * v.f_frsize // mb, "thresholdMB": THRESHOLD_MB}


def root_disk():
    """根分区的可用、总量（MB）和门槛：host-status 用。"""
    return _disk(Paths())


def _read_text(path, limit=1 << 20):
    try:
        fd = os.open(path, os.O_RDONLY | os.O_NOFOLLOW | os.O_CLOEXEC | os.O_NONBLOCK)
    except OSError:
        return ""
    try:
        return os.read(fd, limit).decode("utf-8", "replace")
    except OSError:
        return ""
    finally:
        os.close(fd)


def unused_disks(paths):
    """整块的盘（vdb、sdb、nvme1n1……）：它和它的分区都没有挂载、也不是交换区。只报 1 GB 以上的。
    第三组的提示用（「这台有一块没用上的数据盘」），只读 /proc，不碰盘。"""
    disks, parts = {}, {}
    for line in _read_text(paths.partitions).splitlines()[2:]:
        cols = line.split()
        if len(cols) != 4 or not cols[2].isdigit():
            continue
        name, blocks = cols[3], int(cols[2])
        if WHOLE_DISK_RE.match(name):
            disks[name] = blocks
        else:
            parts[name] = blocks
    used = set()
    for line in _read_text(paths.mounts).splitlines() + _read_text(paths.swaps).splitlines():
        dev = line.split(" ", 1)[0]
        if dev.startswith("/dev/"):
            used.add(dev[5:])
    found = []
    for name, blocks in sorted(disks.items()):
        mine = [p for p in parts if p.startswith(name) and p != name]
        if name in used or any(p in used for p in mine):
            continue
        size_mb = blocks // 1024
        if size_mb >= 1024:
            found.append({"name": name, "sizeMB": size_mb})
    return found


# ---------------------------------------------------------------- 第一组：系统

def _parse_size(text):
    """journalctl --disk-usage 的「take up 1.2G」。认不出返回 None。"""
    m = re.search(r"take up ([0-9]+(?:\.[0-9]+)?)([BKMGTP]?)", text or "")
    if not m:
        return None
    scale = {"": 1, "B": 1, "K": 1024, "M": 1024 ** 2, "G": 1024 ** 3, "T": 1024 ** 4, "P": 1024 ** 5}[m.group(2)]
    return int(float(m.group(1)) * scale)


def _apt_cache_bytes(paths, budget):
    try:
        fd = os.open(paths.apt_archives, _DIR)
    except OSError:
        return 0
    try:
        total, _newest, _hit = _walk(fd, budget)
        return total
    finally:
        os.close(fd)


def _snap_disabled(ctx):
    """snap list --all 里停用的旧版本：[(名字, 版本号)]。没有 snap 返回空。"""
    res = ctx.runner.run([config.BIN["snap"], "list", "--all"], timeout=60)
    if res.returncode != 0:
        return []
    found = []
    for line in res.stdout.splitlines()[1:]:
        cols = line.split()
        if len(cols) < 4 or "disabled" not in cols[-1].split(","):
            continue
        name, rev = cols[0], cols[2]
        if SNAP_NAME_RE.match(name) and SNAP_REV_RE.match(rev):
            found.append((name, rev))
    return found


def _snap_bytes(paths, found):
    total = 0
    for name, rev in found:
        try:
            st = os.stat("%s/%s_%s.snap" % (paths.snaps, name, rev), follow_symlinks=False)
        except OSError:
            continue
        if stat.S_ISREG(st.st_mode):
            total += _size_of(st)
    return total


def _journal_bytes(ctx):
    res = ctx.runner.run([config.BIN["journalctl"], "--disk-usage"], timeout=60)
    usage = _parse_size(res.stdout) if res.returncode == 0 else None
    if usage is None:
        return None
    return max(0, usage - JOURNAL_KEEP_BYTES)


def _orca_update_running(ctx):
    res = ctx.runner.run([config.BIN["systemctl"], "is-active", ORCA_UPDATE_UNIT], timeout=30)
    return res.stdout.strip() in ("active", "activating")


def _orca_debs(paths):
    """/var/tmp 里「更新 Orca」留下的 orca-ide_*.deb：只认 root 的普通文件。[(名字, 字节)]"""
    try:
        fd = os.open(paths.var_tmp, _DIR)
    except OSError:
        return []
    found = []
    try:
        with os.scandir(fd) as it:
            for entry in it:
                if not ORCA_DEB_RE.match(entry.name):
                    continue
                try:
                    st = entry.stat(follow_symlinks=False)
                except OSError:
                    continue
                if stat.S_ISREG(st.st_mode) and st.st_uid == 0:
                    found.append((entry.name, _size_of(st)))
    finally:
        os.close(fd)
    return found


def _system_items(ctx, paths, budget):
    items = []
    try:
        apt = _apt_cache_bytes(paths, budget)
    except _OutOfBudget:
        apt = 0
    if apt > 0:
        items.append(_item("apt-cache", "system", "apt 下载的安装包缓存", apt))
    snaps = _snap_disabled(ctx)
    if snaps:
        names = "、".join(sorted({name for name, _rev in snaps}))
        items.append(_item("snap-old", "system", "snap 停用的旧版本（%s），以后只留 2 份" % names, _snap_bytes(paths, snaps)))
    journal = _journal_bytes(ctx)
    if journal:
        items.append(_item("journal", "system", "系统日志（压到 200 MB，以后最多 300 MB）", journal))
    debs = _orca_debs(paths)
    if debs:
        item = _item("orca-debs", "system", "「更新 Orca」下载的安装包（已经装好了）", sum(b for _n, b in debs))
        if _orca_update_running(ctx):
            item.update(checked=False, skipped="Orca 正在更新，等它装完再清")
        items.append(item)
    return items


def _write_journald_cap(ctx, paths):
    """系统日志的上限（SystemMaxUse=300M）。内容变了才重启 journald（重启时日志经套接字缓着，不丢）。"""
    path = paths.journald_dir + "/" + paths.journald_name
    try:
        ctx.files.ensure_dir(paths.journald_dir, 0o755)
        if ctx.files.read_text(path) == JOURNALD_TEXT:
            return True
        ctx.files.write_managed(path, JOURNALD_TEXT, 0o644)
    except Exception:  # noqa: BLE001 —— 上限写不进去不影响这次清理
        return False
    ctx.runner.run([config.BIN["systemctl"], "restart", "systemd-journald.service"], timeout=60)
    return True


def _clean_system(item_id, ctx, paths):
    budget = _Budget(WALK_BUDGET, SCAN_SECONDS, ctx.monotonic)
    if item_id == "apt-cache":
        try:
            before = _apt_cache_bytes(paths, budget)
        except _OutOfBudget:
            before = 0
        res = ctx.runner.run([config.BIN["apt-get"], "clean"], timeout=300)
        if res.returncode != 0:
            return _fail(item_id, "apt 正被别的程序使用（或出错），这次没清")
        return _ok(item_id, before)
    if item_id == "snap-old":
        found = _snap_disabled(ctx)
        freed, failed = 0, 0
        for name, rev in found:
            size = _snap_bytes(paths, [(name, rev)])
            res = ctx.runner.run([config.BIN["snap"], "remove", name, "--revision=" + rev], timeout=300)
            if res.returncode == 0:
                freed += size
            else:
                failed += 1
        ctx.runner.run([config.BIN["snap"], "set", "system", "refresh.retain=" + SNAP_RETAIN], timeout=60)
        if failed:
            return _fail(item_id, "有 %d 个旧版本没删掉（snap 可能正在更新）" % failed, freed)
        return _ok(item_id, freed)
    if item_id == "journal":
        before = _journal_bytes(ctx) or 0
        res = ctx.runner.run([config.BIN["journalctl"], "--vacuum-size=" + JOURNAL_KEEP], timeout=300)
        _write_journald_cap(ctx, paths)
        if res.returncode != 0:
            return _fail(item_id, "系统日志没压下来")
        after = _journal_bytes(ctx) or 0
        return _ok(item_id, max(0, before - after))
    if item_id == "orca-debs":
        if _orca_update_running(ctx):
            return _fail(item_id, "Orca 正在更新，等它装完再清")
        freed, left = 0, False
        try:
            fd = os.open(paths.var_tmp, _DIR)
        except OSError:
            return _fail(item_id, "读不了 /var/tmp")
        try:
            for name, _size in _orca_debs(paths):
                got, stuck = _remove(fd, name, 0)
                freed += got
                left = left or stuck
        finally:
            os.close(fd)
        return _fail(item_id, "有的安装包没删掉", freed) if left else _ok(item_id, freed)
    raise CtlError(errors.USAGE, "参数校验", "清理项不对")


# ---------------------------------------------------------------- 第二组：每套工作区

def _home_fd(paths, home_name):
    """这一套的家目录（不跟随链接）和它的属主 uid。属主是 root 的不算（不该发生）。"""
    if not home_name or "/" in home_name or home_name in (".", ".."):
        raise FileNotFoundError(home_name)
    fd = _open_chain(paths.homes, (home_name,))
    uid = os.fstat(fd).st_uid
    if uid == 0:
        os.close(fd)
        raise PermissionError(home_name)
    return fd, uid


def _cache_parts(home_fd, uid, budget):
    """下载缓存：[(上一级的相对路径, 名字, 字节)]，只算属主是这一套的目录。"""
    found = []
    for parts in CACHE_DIRS:
        try:
            parent = _open_chain_from(home_fd, parts[:-1])
        except OSError:
            continue
        try:
            st, total, _newest, _hit = _measure(parent, parts[-1], budget)
        except OSError:
            continue
        finally:
            os.close(parent)
        if stat.S_ISDIR(st.st_mode) and st.st_uid == uid and total > 0:
            found.append((parts[:-1], parts[-1], total))
    return found


def _open_chain_from(fd, parts):
    """从一个已打开的目录开始逐级打开（不跟随链接）；parts 为空时复制一份描述符。"""
    cur = os.dup(fd)
    try:
        for part in parts:
            nfd = os.open(part, _DIR, dir_fd=cur)
            os.close(cur)
            cur = nfd
        return cur
    except BaseException:
        _close(cur)
        raise


def _old_bins(home_fd, uid, exes, used):
    """~/.local/bin/*.old：属主是这一套的普通文件，没有进程在跑它。[(名字, 字节)]"""
    try:
        fd = _open_chain_from(home_fd, (".local", "bin"))
    except OSError:
        return []
    found = []
    try:
        with os.scandir(fd) as it:
            for entry in it:
                if not OLD_BIN_RE.match(entry.name):
                    continue
                try:
                    st = entry.stat(follow_symlinks=False)
                except OSError:
                    continue
                key = (st.st_dev, st.st_ino)
                if stat.S_ISREG(st.st_mode) and st.st_uid == uid and key not in exes and key not in used:
                    found.append((entry.name, _size_of(st)))
    finally:
        os.close(fd)
    return found


def _orca_old(home_fd, uid, used, budget):
    """~/.orca/orcad-artifacts/<平台>/ 下不再用的旧版本目录和 runtimes/node-*。每一种都留最新的一个；
    整棵里有进程在用的（可执行文件、工作目录、打开的文件）不删。[(相对路径的片段, 名字, 字节)]"""
    found = []
    for platform in ORCA_PLATFORMS:
        for sub in ((), (ORCA_RUNTIMES,)):
            parts = ORCA_ARTIFACTS + (platform,) + sub
            try:
                fd = _open_chain_from(home_fd, parts)
            except OSError:
                continue
            try:
                entries = []
                with os.scandir(fd) as it:
                    for entry in it:
                        if entry.name == ORCA_RUNTIMES or entry.name.startswith("."):
                            continue
                        try:
                            st = entry.stat(follow_symlinks=False)
                        except OSError:
                            continue
                        if stat.S_ISDIR(st.st_mode) and st.st_uid == uid:
                            entries.append((st.st_mtime, entry.name))
                entries.sort(reverse=True)
                for _mtime, name in entries[1:]:  # 最新的一个留着
                    try:
                        _st, total, _newest, hit = _measure(fd, name, budget, used)
                    except OSError:
                        continue
                    if not hit:
                        found.append((parts, name, total))
            finally:
                os.close(fd)
    return found


def _orca_journal(home_fd, uid, used):
    """Orca 旧的会话库。返回 (字节, 跳过的原因或 None)；没有这个文件返回 (0, None)。

    只有同时满足才删（设计 32 第二节）：新库里记着「已整份转入」（copied-source）并且记的设备号、inode、大小、修改时间
    和现在的文件一致；有 converted-by；没有进程打开它。只读新库里的两个键，用 /proc/self/fd 只读打开（打开时不跟随链接）。"""
    try:
        orca = _open_chain_from(home_fd, (".orca",))
    except OSError:
        return 0, None
    try:
        try:
            st = os.stat(ORCA_JOURNAL, dir_fd=orca, follow_symlinks=False)
        except OSError:
            return 0, None
        if not stat.S_ISREG(st.st_mode) or st.st_uid != uid:
            return 0, None
        size = _size_of(st) + sum(_sidecar_size(orca, ORCA_JOURNAL + s, uid) for s in ("-wal", "-shm"))
        if (st.st_dev, st.st_ino) in used:
            return size, "Orca 还开着这个旧库"
        try:
            db = os.open(ORCA_DOMAIN, os.O_RDONLY | os.O_NOFOLLOW | os.O_CLOEXEC | os.O_NONBLOCK, dir_fd=orca)
        except OSError:
            return size, "没有 Orca 的新库，确认不了已经转过去"
        try:
            dst = os.fstat(db)
            if not stat.S_ISREG(dst.st_mode) or dst.st_uid != uid:
                return size, "确认不了已经转过去"
            meta = _orca_meta(db)
        finally:
            os.close(db)
        if meta is None:
            return size, "新库里没有转换记录，确认不了已经转过去"
        copy, converted = meta
        main = copy.get("main") if isinstance(copy, dict) else None
        if not isinstance(copy, dict) or copy.get("disposition") != "copied-source" or not isinstance(main, dict) or not converted:
            return size, "新库里的记录不是「已整份转入」"
        if (str(main.get("dev")), str(main.get("ino")), str(main.get("size")), str(main.get("mtimeNs"))) != (
                str(st.st_dev), str(st.st_ino), str(st.st_size), str(st.st_mtime_ns)):
            return size, "旧库在转换之后又变过，先不删"
        return size, None
    finally:
        os.close(orca)


def _sidecar_size(dir_fd, name, uid):
    try:
        st = os.stat(name, dir_fd=dir_fd, follow_symlinks=False)
    except OSError:
        return 0
    return _size_of(st) if stat.S_ISREG(st.st_mode) and st.st_uid == uid else 0


def _orca_meta(fd):
    """新库里的两个键。读不出来返回 None。immutable：不加锁、不建 -wal/-shm，只读主文件（转换是早就写进去的）。"""
    try:
        conn = sqlite3.connect("file:/proc/self/fd/%d?mode=ro&immutable=1" % fd, uri=True, timeout=5)
    except sqlite3.Error:
        return None
    try:
        rows = dict(conn.execute(
            "SELECT key, value FROM agent_session_store_meta WHERE key IN (?, ?)", (ORCA_COPY_KEY, ORCA_CONVERTED_KEY)).fetchall())
    except sqlite3.Error:
        return None
    finally:
        conn.close()
    if ORCA_COPY_KEY not in rows:
        return None
    try:
        copy = json.loads(rows[ORCA_COPY_KEY])
    except (TypeError, ValueError):
        return None
    converted = rows.get(ORCA_CONVERTED_KEY)
    return copy, converted if isinstance(converted, str) and converted.strip() else None


def _private_tmps(paths, ws_id):
    """这一套各单元的私有 tmp：[(上一级的绝对路径, systemd-private-… 的名字)]。"""
    found = []
    for top in paths.tmp_dirs:
        try:
            names = os.listdir(top)
        except OSError:
            continue
        for name in names:
            m = PRIVATE_TMP_RE.match(name)
            if m and m.group(1) == ws_id:
                found.append((top, name))
    return found


def _stale_tmp(paths, ws_id, uid, used, now, budget):
    """私有 /tmp、/var/tmp 里 3 天以上没动过的顶层项：[(上一级, systemd-private 名, 名字, 字节)]。"""
    found = []
    for top, private in _private_tmps(paths, ws_id):
        try:
            fd = _open_chain(top, (private, "tmp"))
        except OSError:
            continue
        try:
            with os.scandir(fd) as it:
                names = [entry.name for entry in it]
            for name in names:
                if TMP_KEEP_RE.match(name):
                    continue
                try:
                    st, total, newest, hit = _measure(fd, name, budget, used)
                except OSError:
                    continue
                if st.st_uid != uid or not (stat.S_ISDIR(st.st_mode) or stat.S_ISREG(st.st_mode)):
                    continue
                if hit or newest > now - TMP_AGE_SECONDS:
                    continue
                found.append((top, private, name, total))
        finally:
            os.close(fd)
    return found


def _big_dirs(home_fd, budget, root_dev):
    """家目录里最大的几个目录（第三组，只列不删）：第二层 ≥ 100 MB 的；某个顶层目录本身够大、下面又没有够大的，就报它自己。
    顺带算出整个家目录在根分区上占了多少（第二个返回值，技术评估 R07：磁盘没有按套配额，先让管理员看到每套用了多少）。
    只算根分区上的（复审 R07）：家目录整个不在根分区上（/home 单独挂了一块盘）就什么都不列，第二个返回值是 None；
    挂在家目录里的别的文件系统（数据盘）不算。同一个文件的几个硬链接只算一次。"""
    sizes = []
    home_st = os.fstat(home_fd)
    if home_st.st_dev != root_dev:
        return [], None
    seen = set()
    home_total = _size_of(home_st)
    with os.scandir(home_fd) as it:
        tops = [entry.name for entry in it]
    for top in tops:
        try:
            st = os.stat(top, dir_fd=home_fd, follow_symlinks=False)
        except OSError:
            continue
        if st.st_dev != root_dev:
            continue
        if _counted(st, seen):
            home_total += _size_of(st)
        if not stat.S_ISDIR(st.st_mode):
            continue
        try:
            fd = os.open(top, _DIR, dir_fd=home_fd)
        except OSError:
            continue
        try:
            with os.scandir(fd) as it:
                children = [entry.name for entry in it]
            top_total, big_child = 0, False
            for child in children:
                try:
                    _cst, total, _n, _h = _measure(fd, child, budget, seen=seen)
                except OSError:
                    continue
                home_total += total
                # 下载缓存已经是第二组的一项，不再算进「大目录」
                if (top, child) in CACHE_DIRS or (top, child) == ("go", "pkg"):
                    continue
                top_total += total
                if total >= BIG_MIN_BYTES:
                    sizes.append((total, top + "/" + child))
                    big_child = True
            if top_total >= BIG_MIN_BYTES and not big_child:
                sizes.append((top_total, top))
        finally:
            os.close(fd)
    sizes.sort(reverse=True)
    return sizes[:BIG_MAX], home_total


def _workspaces(ctx):
    """记录里还在的套：[(编号, 家目录名)]"""
    out = []
    for ws_id, rec in sorted(ctx.store.records().items()):
        if rec.get("state") == "destroyed" or ws_id not in config.IDS:
            continue
        out.append((ws_id, rec.get("user") or ws_id))
    return out


def _ws_items(ws_id, home, ctx, paths, budget, exes, used, big, homes, root_dev):
    items = []
    try:
        hfd, uid = _home_fd(paths, home)
    except OSError:
        return items
    try:
        caches = _cache_parts(hfd, uid, budget)
        if caches:
            items.append(_item(ws_id + ":caches", "workspace", "下载缓存（pip、npm、Go），下次用到时重新下载",
                               sum(b for _p, _n, b in caches), ws_id))
        bins = _old_bins(hfd, uid, exes, used)
        if bins:
            items.append(_item(ws_id + ":old-bins", "workspace",
                               "智能体自动升级留下的旧程序（%s）" % "、".join(sorted(n.split(".", 1)[0] for n, _b in bins)),
                               sum(b for _n, b in bins), ws_id))
        olds = _orca_old(hfd, uid, used, budget)
        if olds:
            items.append(_item(ws_id + ":orca-old", "workspace", "Orca 不再用的旧版本文件", sum(b for _p, _n, b in olds), ws_id))
        size, why = _orca_journal(hfd, uid, used)
        if size:
            item = _item(ws_id + ":orca-journal", "workspace", "Orca 旧的会话库（已整份转入新库）", size, ws_id)
            if why:
                item.update(checked=False, skipped=why)
            items.append(item)
        stale = _stale_tmp(paths, ws_id, uid, used, ctx.clock(), budget)
        if stale:
            items.append(_item(ws_id + ":tmp", "workspace", "私有 /tmp 里 3 天以上没动过的东西（%d 项）" % len(stale),
                               sum(b for *_x, b in stale), ws_id))
        found, home_total = _big_dirs(hfd, budget, root_dev)
        for total, rel in found:
            big.append({"ws": ws_id, "path": rel, "bytes": total})
        if home_total is not None:
            homes.append({"ws": ws_id, "bytes": home_total})
    except _OutOfBudget:
        pass
    finally:
        os.close(hfd)
    return items


def _clean_ws(ws_id, kind, ctx, paths):
    home = dict(_workspaces(ctx)).get(ws_id)
    item_id = ws_id + ":" + kind
    if home is None:
        return _fail(item_id, "没有这一套")
    budget = _Budget(WALK_BUDGET, SCAN_SECONDS, ctx.monotonic)
    try:
        hfd, uid = _home_fd(paths, home)
    except OSError:
        return _fail(item_id, "读不了这一套的家目录")
    try:
        exes, used = _proc_inodes(paths.proc) if kind in ("old-bins", "orca-old", "orca-journal", "tmp") else (frozenset(), frozenset())
        freed, left = 0, False

        def drop(parent_parts, name, start_fd=hfd):
            nonlocal freed, left
            try:
                parent = _open_chain_from(start_fd, parent_parts)
            except OSError:
                left = True
                return
            try:
                got, stuck = _remove(parent, name, uid)
            finally:
                os.close(parent)
            freed += got
            left = left or stuck

        try:
            if kind == "caches":
                for parts, name, _size in _cache_parts(hfd, uid, budget):
                    drop(parts, name)
            elif kind == "old-bins":
                for name, _size in _old_bins(hfd, uid, exes, used):
                    drop((".local", "bin"), name)
            elif kind == "orca-old":
                for parts, name, _size in _orca_old(hfd, uid, used, budget):
                    drop(parts, name)
            elif kind == "orca-journal":
                size, why = _orca_journal(hfd, uid, used)
                if not size:
                    return _ok(item_id, 0)
                if why:
                    return _fail(item_id, why)
                for name in (ORCA_JOURNAL + "-wal", ORCA_JOURNAL + "-shm", ORCA_JOURNAL):
                    drop((".orca",), name)
            elif kind == "tmp":
                for top, private, name, _size in _stale_tmp(paths, ws_id, uid, used, ctx.clock(), budget):
                    try:
                        tfd = _open_chain(top, (private,))
                    except OSError:
                        left = True
                        continue
                    try:
                        drop(("tmp",), name, tfd)
                    finally:
                        os.close(tfd)
            else:
                raise CtlError(errors.USAGE, "参数校验", "清理项不对")
        except _OutOfBudget:
            return _fail(item_id, "东西太多，这次没清完，可以再点一次", freed)
        return _fail(item_id, "有的东西没删掉（属主不对，或者正在被用）", freed) if left else _ok(item_id, freed)
    finally:
        os.close(hfd)


# ---------------------------------------------------------------- 输出

def _item(item_id, group, label, size, ws_id=None):
    item = {"id": item_id, "group": group, "label": label, "bytes": int(size), "checked": True}
    if ws_id:
        item["ws"] = ws_id
    return item


def _ok(item_id, freed):
    return {"id": item_id, "ok": True, "bytes": int(freed)}


def _fail(item_id, reason, freed=0):
    return {"id": item_id, "ok": False, "bytes": int(freed), "reason": reason}


# ---------------------------------------------------------------- 子命令

def scan(cmd, ctx, paths=None):
    paths = paths or Paths()
    budget = _Budget(WALK_BUDGET, SCAN_SECONDS, ctx.monotonic)
    exes, used = _proc_inodes(paths.proc)
    items = _system_items(ctx, paths, budget)
    big, homes = [], []
    root_dev = _root_dev(paths)
    for ws_id, home in _workspaces(ctx):
        items += _ws_items(ws_id, home, ctx, paths, budget, exes, used, big, homes, root_dev)
    big.sort(key=lambda b: -b["bytes"])
    homes.sort(key=lambda h: -h["bytes"])
    return {
        "disk": _disk(paths),
        "items": [i for i in items if i["bytes"] > 0],
        "big": big[:BIG_MAX * 2],
        # 每套家目录在根分区上的总占用，从大到小。没看完（partial）的那套和它后面的不列；不在根分区上的不列
        "homes": homes,
        "dataDisks": unused_disks(paths),
        "partial": budget.exhausted,
    }


def parse_items(raw, known_ws):
    """run 的请求：一行 JSON {"items": [...]}。编号只认固定的形状；工作区编号必须是记录里有的；不重复，最多 64 项。"""
    try:
        req = json.loads(raw or "")
    except (TypeError, ValueError):
        raise CtlError(errors.USAGE, "参数校验", "清理请求不合法")
    if not isinstance(req, dict) or set(req) != {"items"} or not isinstance(req["items"], list):
        raise CtlError(errors.USAGE, "参数校验", "清理请求不合法")
    items = req["items"]
    if not items or len(items) > MAX_ITEMS or len(set(map(str, items))) != len(items):
        raise CtlError(errors.USAGE, "参数校验", "清理请求不合法")
    for item in items:
        m = ITEM_RE.match(item) if isinstance(item, str) else None
        if not m or (m.group(1) and m.group(1) not in known_ws):
            raise CtlError(errors.USAGE, "参数校验", "清理项不对")
    return items


def run(cmd, ctx, paths=None):
    paths = paths or Paths()
    raw = ctx.read_request(limit=4096)
    if raw is not None and len(raw) > 4096:
        raise CtlError(errors.USAGE, "参数校验", "清理请求不合法")
    items = parse_items(raw, {ws for ws, _h in _workspaces(ctx)})
    try:
        with ctx.files.exclusive_lock(paths.lock_dir + "/" + LOCK_NAME, blocking=False):
            before = _disk(paths)
            results = []
            for item in items:
                if item in SYSTEM_ITEMS:
                    results.append(_clean_system(item, ctx, paths))
                else:
                    ws_id, kind = item.split(":", 1)
                    results.append(_clean_ws(ws_id, kind, ctx, paths))
            return {"before": before, "after": _disk(paths), "results": results}
    except BlockingIOError:
        raise CtlError(errors.BUSY, "根分区清理", "已经有一次清理在进行")


def auto(cmd, ctx, paths=None):
    """setup.sh 在安装、升级的最后调：第一组全做，加上两个上限（管理员 2026-12-09 同意的第二点）。尽力而为，不让安装失败。"""
    paths = paths or Paths()
    before = _disk(paths)
    results = []
    try:
        with ctx.files.exclusive_lock(paths.lock_dir + "/" + LOCK_NAME, blocking=False):
            for item in SYSTEM_ITEMS:
                results.append(_clean_system(item, ctx, paths))
            if config.BIN.get("snap") and ctx.files.exists(config.BIN["snap"]):
                ctx.runner.run([config.BIN["snap"], "set", "system", "refresh.retain=" + SNAP_RETAIN], timeout=60)
            _write_journald_cap(ctx, paths)
    except BlockingIOError:
        return {"before": before, "after": before, "results": [], "skipped": "已经有一次清理在进行"}
    return {"before": before, "after": _disk(paths), "results": results}
