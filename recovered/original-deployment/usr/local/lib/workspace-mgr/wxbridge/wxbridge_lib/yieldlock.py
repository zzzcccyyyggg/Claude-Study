"""诊断和校准运行时，微信桥让出来（2026-11-17 真机：通讯区整个桌面卡死）。

原因：诊断（以及「校准微信桥」）一开始就加载一套认字程序（RapidOCR，约 300 MB），微信桥常驻的主循环手里已经有一套，
暂停了也还占着。两套加上微信、桌面、Orca，超过通讯区 2 GB 的软上限（1706M），内核把整个通讯区压慢，桌面看起来就卡死了
（测试机实测：当前 1730M、memory.pressure some avg10 97.85）。两个程序还会抢同一个鼠标。

做法：诊断开始时写 ~/.wxbridge/diag.lock（内容是自己的进程号）。
- 正在跑的微信桥每一轮都看它，看到就把状态写成 diag 并退出（退出码 YIELD），手里的认字程序随进程一起释放；
- 看守脚本和 run 启动时也看它：锁还在、持有它的进程还活着（/proc/<pid>/cmdline 里有 wxbridge_lib），就不拉起；
- 诊断结束（正常结束、出错、Ctrl+C）时删掉锁；被直接杀掉没来得及删，锁里的进程已经不在，也当没有锁；
- 微信桥是升级前的老版本、不认这把锁时，等一会儿还没让出来，诊断就自己结束它（只认同一个用户、命令行是微信桥主循环的进程）。
  先发 SIGTERM；还不退出就 SIGKILL。结束之后仍在，诊断就停，不再加载第二套认字程序。
所以不用再先手动暂停微信桥（暂停也不放认字程序）。诊断做完它自己回来（人工模式的 pause 文件不动，原来暂停着的还是暂停着）。
"""
import contextlib
import os
import signal
import time

from .common import Fail
from .store import Store

LOCK = "diag.lock"
YIELD = 5                 # run() 的退出码：让给诊断了（和 3「被关掉」、4「配置能用了」区分）
WAIT_SECONDS = 15         # 等微信桥自己让出来多久，超过就结束它
STALE = 90                # status.json 这么久没更新，就是微信桥没在跑
RUN_MARK = b"wxbridge_lib.run import main"


def _cmdline(pid):
    try:
        with open("/proc/%d/cmdline" % pid, "rb") as handle:
            return handle.read(4096)
    except (OSError, ValueError):
        return b""


def holder(store=None):
    """持有锁的诊断进程号；没有锁、锁里的进程已经不在、或者不是微信桥的程序，返回 None。"""
    store = store or Store()
    try:
        with open(store.path(LOCK), "rb") as handle:
            text = handle.read(32).decode("ascii", "replace").strip()
    except OSError:
        return None
    if not text.isdigit():
        return None
    pid = int(text)
    if pid <= 1 or b"wxbridge_lib" not in _cmdline(pid):
        return None
    return pid


def bridge_pids(uid=None, proc="/proc"):
    """同一个用户的微信桥主循环进程（命令行里有 RUN_MARK）。不含自己。"""
    uid = os.getuid() if uid is None else uid
    out = []
    try:
        names = os.listdir(proc)
    except OSError:
        return out
    for name in names:
        if not name.isdigit() or int(name) == os.getpid():
            continue
        try:
            if os.stat(os.path.join(proc, name)).st_uid != uid:
                continue
        except OSError:
            continue
        if RUN_MARK in _cmdline(int(name)):
            out.append(int(name))
    return out


def _bridge_busy(store, now):
    """微信桥是不是还在跑（最近写过状态、而且不是已经让出来的 diag）"""
    data = store.load("status.json", default=None)
    if not isinstance(data, dict) or not isinstance(data.get("updatedAt"), int):
        return False
    return now - data["updatedAt"] <= STALE and data.get("state") != "diag"


def _mark_yielded(store, clock):
    """被我们结束的老版本不会自己把状态写成 diag。补上，页面才不会还显示「运行中」。"""
    data = store.load("status.json", default=None)
    if not isinstance(data, dict) or data.get("state") == "diag":
        return
    data["state"] = "diag"
    data["updatedAt"] = int(clock())
    store.save("status.json", data=data)


def _signal_until_gone(pids, kill, sleep, sig):
    left = pids()
    if not left:
        return
    for pid in left:
        try:
            kill(pid, sig)
        except OSError:
            pass
    for _ in range(20):
        if not pids():
            return
        sleep(0.25)


@contextlib.contextmanager
def hold(say=print, store=None, clock=time.time, sleep=time.sleep, pids=bridge_pids, kill=os.kill):
    """诊断、校准期间拿着锁。进来时等微信桥让出来（最多 WAIT_SECONDS 秒，还不让就结束它），出去时把锁删掉。"""
    store = store or Store()
    path = store.path(LOCK)
    fd = os.open(path + ".tmp", os.O_WRONLY | os.O_CREAT | os.O_TRUNC | os.O_NOFOLLOW, 0o600)
    with os.fdopen(fd, "w") as handle:
        handle.write(str(os.getpid()))
    os.replace(path + ".tmp", path)
    try:
        running = pids()
        if running or _bridge_busy(store, clock()):
            say("先让微信桥退出，腾出内存和鼠标（做完会自己回来）……")
            deadline = clock() + WAIT_SECONDS
            while clock() < deadline and pids():
                sleep(0.5)
            # 老版本的微信桥不认这把锁：结束它。还不退出就 SIGKILL。
            # 看守脚本（不管新老）拉起的新进程会先看锁，不会再占着
            _signal_until_gone(pids, kill, sleep, signal.SIGTERM)
            if pids():
                _signal_until_gone(pids, kill, sleep, signal.SIGKILL)
            if pids():
                raise Fail("微信桥没有让出来，诊断先停，免得两套认字程序把通讯区挤卡")
            _mark_yielded(store, clock)
            say("微信桥已经让出来了")
        yield
    finally:
        try:
            with open(path, "rb") as handle:
                mine = handle.read(32).decode("ascii", "replace").strip() == str(os.getpid())
            if mine:
                os.remove(path)
        except OSError:
            pass
