"""公共：路径、配置、文字规整与相似度、运行外部命令、桌面环境发现。只用标准库。

本目录是设计 24 D0 的诊断代码（由 P0 的 wxp0 工具搬进来），D3 的微信桥本体会在这个包上长出来。
结果文件都在通讯区自己的 ~/.wxbridge/diag/（0700），只有结论和数字的汇总才可以发出去。"""
import json
import os
import re
import subprocess
import sys
import time
import unicodedata

HOME = os.path.expanduser("~")
OUT = os.environ.get("WXBRIDGE_DIAG_DIR") or os.path.join(HOME, ".wxbridge", "diag")
PYLIB = os.environ.get("WXBRIDGE_PYLIB") or os.path.join(HOME, ".local", "share", "wxbridge", "pylib")

DEFAULT_CONFIG = {
    # 小号里给大号设的备注名：只认标题是它的对话
    "contact": "主控",
    # 每次操作前把微信主窗口放到这里、调成这个大小，校准出来的坐标才一直有效。
    # 屏幕 1600x900：窗口放左边，右边 580 像素留给诊断窗口（它的提示要一直看得见）
    "window": {"x": 10, "y": 40, "w": 1000, "h": 800},
}


class Fail(Exception):
    """可以预期的失败：打印中文原因，退出码 1，不打印堆栈。"""


def say(msg):
    print(time.strftime("%H:%M:%S"), msg, flush=True)


def out_path(name):
    # makedirs 的 mode 只管最后一层；~/.wxbridge 本身由通讯区的 setup 建成 0700，这里再兜一次底
    os.makedirs(OUT, mode=0o700, exist_ok=True)
    os.chmod(OUT, 0o700)
    return os.path.join(OUT, name)


def save_json(name, data):
    path = out_path(name)
    tmp = path + ".tmp"
    with open(tmp, "w", encoding="utf-8") as f:
        json.dump(data, f, ensure_ascii=False, indent=1)
    os.replace(tmp, path)
    return path


def load_json(name, default=None):
    try:
        with open(out_path(name), encoding="utf-8") as f:
            return json.load(f)
    except (OSError, ValueError):
        return default


def config():
    cfg = json.loads(json.dumps(DEFAULT_CONFIG))
    saved = load_json("config.json", {}) or {}
    cfg.update({k: v for k, v in saved.items() if k in cfg})
    return cfg


def save_config(cfg):
    save_json("config.json", cfg)


# ---------- 文字 ----------

_ZERO_WIDTH = re.compile("[​‌‍⁠﻿]")


def norm(text):
    """比较原文用：统一换行、去掉零宽字符、每行去掉行尾空白、整体去掉首尾空白。不改全角半角（原文要逐字一致）。"""
    if text is None:
        return None
    text = _ZERO_WIDTH.sub("", text.replace("\r\n", "\n").replace("\r", "\n"))
    return "\n".join(line.rstrip() for line in text.split("\n")).strip()


def squash(text):
    """比较 OCR 用：NFKC（全角转半角）、去掉所有空白、转小写。OCR 常吞空格，这样比才公平。"""
    if text is None:
        return ""
    text = unicodedata.normalize("NFKC", _ZERO_WIDTH.sub("", text))
    return re.sub(r"\s+", "", text).lower()


def levenshtein(a, b):
    if a == b:
        return 0
    if len(a) < len(b):
        a, b = b, a
    prev = list(range(len(b) + 1))
    for i, ca in enumerate(a, 1):
        cur = [i]
        for j, cb in enumerate(b, 1):
            cur.append(min(prev[j] + 1, cur[j - 1] + 1, prev[j - 1] + (ca != cb)))
        prev = cur
    return prev[-1]


def similarity(a, b):
    """0 到 1。两边先 squash。"""
    a, b = squash(a), squash(b)
    if not a and not b:
        return 1.0
    return 1.0 - levenshtein(a, b) / max(len(a), len(b))


# 会话列表一行的右边可能连着时间（03:52、昨天、Yesterday、星期三、11/17）：认名字前去掉
_TRAILING_TIME = re.compile(r"\s*(\d{1,2}:\d{2}|昨天|前天|yesterday|星期[一二三四五六日天]|周[一二三四五六日天]"
                            r"|mon|tue|wed|thu|fri|sat|sun|\d{2,4}/\d{1,2}(/\d{1,2})?)\s*$", re.I)


def _label(text):
    text = (text or "").strip()
    for _ in range(2):
        text = _TRAILING_TIME.sub("", text)
    return text


def _core(text):
    """比名字用的核心：去掉右边连着的时间、空白、全角半角、大小写，再去掉两头不是字母数字汉字的符号
    （真机标题认出过「主控 QSearch ?」：「?」是标题右边的图标）。"""
    got = squash(_label(text))
    start, end = 0, len(got)
    while start < end and unicodedata.category(got[start])[0] not in "LN":
        start += 1
    while end > start and unicodedata.category(got[end - 1])[0] not in "LN":
        end -= 1
    return got[start:end]


def _pieces(text):
    """标题里认出来的几段（chat.title_text 用换行隔开 OCR 的每一段），每段各自去掉两头的符号；整个合起来也算一段。"""
    parts = [_core(p) for p in (text or "").split("\n")]
    parts = [p for p in parts if p]
    whole = _core((text or "").replace("\n", " "))
    return parts + ([whole] if whole and whole not in parts else [])


def _close(want, got):
    """认错字的容忍：只给带汉字的名字，长度一样，2～5 个字错 1 个、6 个字以上错 2 个。"""
    if len(want) < 2 or len(got) != len(want) or not any(ord(ch) > 127 for ch in want):
        return False
    limit = 1 if len(want) <= 5 else 2
    return sum(1 for a, b in zip(want, got) if a != b) <= limit


def title_matches(name, text):
    """对话标题（或会话列表里的名字那一行）**整个**是不是 name。管理员 2026-11-18：「不要出现找错人」。

    以前用 name_matches（包含就算、在标题里滑窗口允许错一个字），名单里有个两个字母的「Me」时，几乎任何带 e 或 m 的标题
    都对得上（「Ajoker」里的 ke 和 me 只差一个字），别人的消息会交给 Me 的智能体、答复会发进别人的对话。现在：
    - 去掉空白、全角半角、大小写以后**逐字一样**就是；
    - 不一样时只容忍**带汉字**的名字认错字（真机：「主控」被认成「王控」）：长度要一样、只是个别字不同，
      2～5 个字最多错 1 个，6 个字以上最多错 2 个。纯字母数字的名字（OCR 在标题字号上认得准）必须一模一样；
    - 多一个字、少一个字都不算（「主控」不是「主控2」）。
    代价：只差一个汉字的两个人（「主控」「主人」）会被当成同一个；管理页面上的备注名请起得不一样（见设计 24 D5）。
    标题里认出来的几段（换行隔开）各自比：标题右边的图标会被认成「?」之类的一段，名字那一段对上就行；
    每段两头的符号去掉（「Arra ?」也算 Arra）。搜索框的字由 chat.title_text 去掉。"""
    want = _core(name)
    if not want:
        return False
    # 标题末尾带「(人数)」的是群（设计 27 D6-1）：群名可以被群里任何人改成「主控」，不能因此当成主控的私聊
    if split_group_title(text) is not None:
        return False
    pieces = _pieces(text)
    return want in pieces or any(_close(want, p) for p in pieces)


# 群的标题是「群名(人数)」，人数括号可能是半角或全角，OCR 也可能把括号认成方括号
_GROUP_COUNT = re.compile(r"^(?P<name>.*?)[\s]*[(（\[]\s*(?P<n>\d{1,4})\s*[)）\]]$")


def split_group_title(text):
    """标题（或标题里的一段）→ (群名, 人数)。只有末尾带「(数字)」的才算群；私聊标题没有，返回 None。
    标题几段之间用换行隔开（chat.title_text），哪一段带人数就用哪一段。"""
    for piece in (text or "").split("\n"):
        m = _GROUP_COUNT.match(piece.strip())
        if m and _core(m.group("name")):
            return m.group("name").strip(), int(m.group("n"))
    return None


def group_title_matches(name, text):
    """这个标题是不是群 name：带人数后缀、去掉后的群名和 name 按 title_matches 的规矩一样。是，返回人数；不是，返回 None。
    私聊对话里有人叫「项目群」时没有人数后缀，不会被当成群。"""
    got = split_group_title(text)
    if got is None or not title_matches(name, got[0]):
        return None
    return got[1]


def best_group(names, text):
    """几个群时（设计 27 D6-2）：标题 text 是哪一个群（带人数后缀、群名按 title_matches 的规矩对上）。和 best_name 一样：
    逐字一样的优先；对上不止一个又没有逐字一样的，返回 None。"""
    got = split_group_title(text)
    if got is None:
        return None
    hits = [n for n in names if title_matches(n, got[0])]
    exact = [n for n in hits if _core(n) == _core(got[0])]
    if exact:
        return exact[0]
    return hits[0] if len(hits) == 1 else None


def same_name(want, got):
    """群里发话人的名字是不是名单上的这个人（设计 27 D6-2）：去掉空白、全角半角、大小写以后**一字不差**。
    不像 title_matches 那样容忍认错字：群昵称谁都能改，差一个字的（「张三」「张王」）可能就是冒充的；
    真机上发话人的名字 OCR 一字不差（Arra 3/3、云端之灵-小梁 2/2）。也不去掉两头的符号：名单上的「😑小王」
    不能让叫「小王」的人顶替（表情 OCR 认不出来，这种人认不出是他，宁可不放行）。"""
    a, b = squash(want), squash(got)
    return bool(a) and a == b


def best_name(names, text):
    """几个号时（设计 24 D5）：text（对话标题、会话列表里名字那一行）是哪一个号。逐字一样的优先；
    没有逐字一样的，按认错字对上的只有一个才算；对上不止一个（分不清）返回 None——宁可不认，不认错人。"""
    hits = [n for n in names if title_matches(n, text)]
    if not hits:
        return None
    pieces = _pieces(text)
    exact = [n for n in hits if _core(n) in pieces]
    if exact:
        return exact[0]
    return hits[0] if len(hits) == 1 else None


def name_matches(name, text):
    """识别到的标题 text 是不是对话名 name。

    不要求逐字一致：真微信上小字号的汉字会被 OCR 认错（2026-11-16 实测「主控」被认成「王控」）。
    先看是否包含；不包含就在识别出的文字里滑一个和名字等长的窗口，编辑距离不超过 max(1, 字数 // 3)
    （两三个字的名字允许错一个字，六个字允许错两个）算同一个。名字只有 1 个字时不放宽，识别出的文字比名字短也不算。
    代价：和名字只差一个字的另一个对话也会被认成它（「主控」和「主人」）。D0 的小号只有大号一个好友，可以接受；
    D3 的名单判定不能只靠这个。"""
    want, got = squash(name), squash(text)
    if not want:
        return False
    if want in got:
        return True
    n = len(want)
    if n < 2:
        return False
    limit = max(1, n // 3)
    return any(levenshtein(got[i:i + n], want) <= limit for i in range(len(got) - n + 1))


def char_accuracy(ocr_text, truth):
    """逐字准确率：1 - 编辑距离 / 原文长度（都先 squash），下限 0。"""
    a, b = squash(ocr_text), squash(truth)
    if not b:
        return 1.0 if not a else 0.0
    return max(0.0, 1.0 - levenshtein(a, b) / len(b))


# ---------- 外部命令 ----------

def run(cmd, data=None, timeout=10, capture=True):
    """参数数组，不经 shell。返回 (退出码, 标准输出字节)。超时返回 (None, b"")。
    capture=False 用于会留下后台子进程的命令（xclip -i 会 fork 一个进程守着剪贴板，抓输出会一直等到超时）。"""
    try:
        p = subprocess.run(cmd, input=data, stdout=subprocess.PIPE if capture else subprocess.DEVNULL,
                           stderr=subprocess.DEVNULL, timeout=timeout)
        return p.returncode, p.stdout or b""
    except subprocess.TimeoutExpired:
        return None, b""
    except FileNotFoundError:
        raise Fail("找不到命令：%s" % cmd[0])


# ---------- 桌面环境 ----------

def _session_env():
    """从同一用户的 xfce4-session 进程里取桌面会话的环境（会话总线地址）。Orca 终端里没有这些。"""
    code, out = run(["pgrep", "-u", str(os.getuid()), "-x", "xfce4-session"], timeout=5)
    for pid in out.decode().split():
        try:
            with open("/proc/%s/environ" % pid, "rb") as f:
                pairs = f.read().split(b"\0")
        except OSError:
            continue
        env = {}
        for item in pairs:
            if b"=" in item:
                k, v = item.split(b"=", 1)
                env[k.decode(errors="replace")] = v.decode(errors="replace")
        return env
    return {}


def setup_env():
    """补齐 DISPLAY、会话总线、XDG_RUNTIME_DIR。已经有的不覆盖。"""
    sess = _session_env()
    os.environ.setdefault("DISPLAY", sess.get("DISPLAY", ":1"))
    if not os.environ.get("DBUS_SESSION_BUS_ADDRESS") and sess.get("DBUS_SESSION_BUS_ADDRESS"):
        os.environ["DBUS_SESSION_BUS_ADDRESS"] = sess["DBUS_SESSION_BUS_ADDRESS"]
    if not os.environ.get("XDG_RUNTIME_DIR"):
        path = os.path.join(HOME, ".cache", "xdg-run")
        os.makedirs(path, mode=0o700, exist_ok=True)
        os.environ["XDG_RUNTIME_DIR"] = path


def use_pylib():
    if PYLIB not in sys.path:
        sys.path.insert(0, PYLIB)
