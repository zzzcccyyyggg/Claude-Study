"""内存：本用户各组件的 PSS（共享页按比例分摊，加起来不重复算），以及所在 cgroup 的用量和上限。"""
import os
import re

GROUPS = [
    ("微信", re.compile(r"(/\.local/opt/wechat/|^\./wechat|WeChatAppEx|/wechat($|\s))")),
    ("OCR 和本程序", re.compile(r"wxbridge")),
    ("Orca", re.compile(r"orca|orcad")),
    ("Chrome", re.compile(r"chrome")),
    ("桌面", re.compile(r"Xvnc|xfce|xfwm|xfdesktop|xfsettings|fcitx|dbus|panel|Thunar|tumbler|at-spi|xclip|gvfs")),
]


def _pss_kb(pid):
    try:
        with open("/proc/%s/smaps_rollup" % pid) as f:
            for line in f:
                if line.startswith("Pss:"):
                    return int(line.split()[1])
    except OSError:
        pass
    return 0


def _cmdline(pid):
    try:
        with open("/proc/%s/cmdline" % pid, "rb") as f:
            return f.read().replace(b"\0", b" ").decode(errors="replace").strip()
    except OSError:
        return ""


def by_group():
    uid = os.getuid()
    totals = {name: 0 for name, _ in GROUPS}
    totals["其他"] = 0
    for pid in filter(str.isdigit, os.listdir("/proc")):
        try:
            if os.stat("/proc/" + pid).st_uid != uid:
                continue
        except OSError:
            continue
        cmd = _cmdline(pid)
        if not cmd:
            continue
        kb = _pss_kb(pid)
        for name, pattern in GROUPS:
            if pattern.search(cmd):
                totals[name] += kb
                break
        else:
            totals["其他"] += kb
    return {k: v // 1024 for k, v in totals.items()}


def cgroup():
    """本进程所在 slice 的 memory.current / memory.max / anon（MB）。读不到返回空字典。"""
    try:
        with open("/proc/self/cgroup") as f:
            path = f.read().strip().split("::", 1)[1]
    except (OSError, IndexError):
        return {}
    parts = path.strip("/").split("/")
    slice_dir = "/sys/fs/cgroup/" + parts[0] if parts and parts[0].endswith(".slice") else "/sys/fs/cgroup" + path
    out = {"slice": parts[0] if parts else path}

    def read(name):
        try:
            with open(os.path.join(slice_dir, name)) as f:
                return f.read().strip()
        except OSError:
            return None

    cur, mx, stat = read("memory.current"), read("memory.max"), read("memory.stat") or ""
    if cur:
        out["current"] = int(cur) // 1048576
    if mx:
        out["max"] = None if mx == "max" else int(mx) // 1048576
    for line in stat.splitlines():
        k, _, v = line.partition(" ")
        if k in ("anon", "file"):
            out[k] = int(v) // 1048576
    return out
