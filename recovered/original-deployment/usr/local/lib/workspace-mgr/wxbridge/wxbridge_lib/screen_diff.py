"""后端层：从发送前后两张终端画面里取出这一次的答复（设计 23 第 9.2 节：从外面读，不请智能体配合）。纯函数。

**这是第一版的通用规则，只用一张真画面校过一点**：Claude Code、Codex 的界面（输入框、状态栏、提示行）要在真 ws01 上
各取几张画面再定（设计 23 P0 第 8 条，设计 24 D3-3）。规则表按智能体分开，校的时候只改表。
2026-11-16 第一次真机（Claude Code）：提示符是 ❯、状态行是「⏵⏵ auto mode on (shift+tab to cycle)」、后台更新有一行
「✔ Update installed · Restart to apply」，都已进 claude 的规则表；Codex 的那张表还一张真画面都没校过。

做法：
1. 在发送后的画面里从下往上找你发的那句话（智能体会把它回显在对话里，前面常带 `>` `›` 之类的提示符）；
   找到了，答复就是它下面的内容；找不到（话太长被顶出画面了），就取「发送后有、发送前没有」的那些行；
2. 去掉界面：整行只有框线和空白的、输入框和状态栏那几行（按规则表）；行首行尾的框线去掉；
3. 去掉智能体干活的记录，只留它说的话（管理员 2026-11-18：「能否干净的回答内容」）：
   圆点（Codex 是 •，Claude Code 是 ●）开头的一段是工具记录（读文件、跑命令、改文件、搜网页）就整段去掉，
   是它说的话就去掉圆点和续行的两格缩进；Claude Code 收起来的「Searched for 1 pattern, read 1 file」那种一行也去掉。
   规则按 2026-11-18 在开发机上真跑的 codex-cli 0.167.1、Claude Code 2.1.322 的画面定（模型换成本机的假服务，
   让它们真的读文件、跑命令、改文件、搜网页），画面在 tests/test_clean.py；
4. 去掉首尾空行，连续空行并成一行。
"""
import re

from .common import squash

_BOX = "─━│┃┌┐└┘├┤┬┴┼╭╮╯╰═║╔╗╚╝╠╣╦╩╬▌▐▀▄█░▒▓"
_ONLY_BOX = re.compile(r"^[\s%s]*$" % re.escape(_BOX))
_EDGE = re.compile(r"^[%s]\s?|\s?[%s]$" % (re.escape(_BOX), re.escape(_BOX)))
_SPINNER = re.compile(r"^\s*[⠋⠙⠹⠸⠼⠴⠦⠧⠇⠏✻✽✶✳✢·*]\s")

# 每种智能体界面上要去掉的行（正则，整行匹配其一就去掉）。第一版是按公开的界面写的，待真画面校
CHROME = {
    "claude": [
        r"^\s*[>❯]\s*$",                                # 空的输入框（真机：Claude Code 的提示符是 ❯）
        r"(?i)^\s*\?\s*for shortcuts",                   # 输入框下面的提示
        r"(?i)shift\+tab to cycle",                      # 状态行（真机：⏵⏵ auto mode on (shift+tab to cycle)；别的模式同一句）
        r"^\s*[⏵⏸]+\s",
        r"(?i)^\s*[✔✓]\s*update installed|restart to apply",   # 后台自动更新的提示（真机）
        r"(?i)esc to interrupt",
        r"(?i)^\s*(auto-accept edits|plan mode|bypass permissions)\b",
        r"(?i)tokens?\b.*\b(remaining|used|context)",
        r"(?i)^\s*(context left|approaching .*limit)",
    ],
    "codex": [
        r"^\s*›\s*$",
        r"^\s*›\s*Ask Codex to do anything\s*$",       # 空的输入框（真机 codex-cli 0.167）
        r"(?i)esc to interrupt",
        r"(?i)^\s*(⏎|enter) (send|to send)",
        r"(?i)context left",
        r"(?i)^\s*ctrl\+[a-z] ",
        r"(?i)for agents\s*·\s*\?\s*for shortcuts",       # 底部提示行：← for agents · ? for shortcuts … f2 to view
        r"(?i)\bf2 to view\b",
        r"(?i)^\s*(─+\s*)?worked for\s*[<\d]",             # • 你好 下面的「Worked for 22s • 11:00 PM」「Worked for <1s • 02:11」
        r"(?i)^\s*•?\s*working \(\d+s",                    # 正在干活的那一行
        r"^\s*\S.*\s·\s(~|/)\S*",                         # 状态行：<模型> default · ~/data · <会话名>
    ],
}
CHROME["default"] = CHROME["claude"] + CHROME["codex"]

# 发送前核对（设计 24 D3-6 第 5 条）：终端最后几行里要有这个智能体界面才有的字，才把微信里的话敲进去。
# 只有 claude 的「shift+tab to cycle」在真机上见过（状态行 ⏵⏵ auto mode on (shift+tab to cycle)）；
# 其余是按公开界面写的，没有真画面校过；codex 一张真画面都没有。
SIGNATURE = {
    "claude": [r"(?i)shift\+tab to cycle", r"(?i)\?\s*for shortcuts", r"(?i)esc to interrupt"],
    "codex": [r"(?i)context left", r"(?i)esc to interrupt", r"(?i)ask codex to do anything", r"(?i)for agents\s*·",
              r"(?i)\?\s*for shortcuts"],
}
# 智能体停在要人确认的画面上（信任目录、权限）：不往里敲，等人在 Orca 里处理
WAITING = [
    r"(?i)do you trust", r"(?i)trust (the files in )?this (folder|directory)", r"(?i)one you trust",
    r"(?i)would you like to run", r"(?i)allow (this )?command", r"(?i)update available",
    r"(?i)do you want to (proceed|make this edit|create|run)", r"(?i)esc to cancel", r"(?i)enter to (confirm|select)",
]
SCREEN_TAIL = 15

# 智能体刚启动时的确认（管理员 2026-11-17：开新会话不要再弹确认）。2026-11-17 在 ws01 里真跑过的画面：
# - Claude Code 在家目录：「Quick safety check: Is this a project you created or one you trust? … This is your home folder,
#   so Yes lasts for this session only.」选项「❯ No, exit / Yes, I trust this folder」，默认选中的是 No（直接回车会退出）；
# - Codex 0.167：「Update available · 0.167.0 → 0.170.0 … 1. Update now 2. Skip 3. Skip until next version  enter continue · esc skip」。
# - Claude Code 2.1.332 第一次用「跳过权限」启动（Orca 开 Claude 时自己带 --dangerously-skip-permissions）：
#   「WARNING: Claude Code running in Bypass Permissions mode … ❯ No, exit / Yes, I accept」，每台机器问一次，
#   2026-12-01 客户机上信任确认过了以后停在这里。管理员 2026-12-01 定：微信桥自己开的终端里也替你选 Yes。
#   要同时有「Bypass Permissions mode」和「Yes, I accept」这个选项才算（正文里的「you accept all responsibility」不算选项）
_TRUST = [r"(?i)one you trust", r"(?i)do you trust", r"(?i)trust (the files in |the contents of )?this (folder|directory)"]
_BYPASS = [r"(?i)bypass permissions mode", r"(?i)^\s*[❯›>]?\s*(\d+\.\s*)?yes,? i accept\b"]
_UPDATE = [r"(?i)update available", r"(?i)esc skip"]
_OPTION = re.compile(r"^\s*(?P<sel>[❯›>])?\s*(\d+\.\s*)?(?P<word>yes|no)\b", re.I)
DOWN, UP, ENTER, ESC = "\x1b[B", "\x1b[A", "\r", "\x1b"


def _tail(lines):
    shown = [l for l in (lines or []) if isinstance(l, str) and l.strip()]
    return shown[-SCREEN_TAIL:]


def looks_like_agent(agent, lines):
    """最后 15 行里有没有这个智能体界面的特征。不认识的智能体一律不像。"""
    rules = SIGNATURE.get(agent, [])
    return any(re.search(r, l) for l in _tail(lines) for r in rules)


def asks_human(lines):
    """画面是不是停在要人确认的地方（信任目录、权限）。"""
    return any(re.search(r, l) for l in _tail(lines) for r in WAITING)


_PROMPT = re.compile(r"^\s*[>›❯$#]\s*")


def _clean_line(line):
    return _EDGE.sub("", line.rstrip())


def _is_chrome(line, rules):
    if _ONLY_BOX.match(line):
        return True
    if _SPINNER.match(line):
        return True
    return any(re.search(r, line) for r in rules)


def _find_prompt(lines, sent):
    """从下往上找回显的那句话的第一行。返回下标或 None。

    回显前面有提示符（真机：Claude Code 是「❯ 你好」，Codex 0.167 是「› 你好」），答复前面是 ● 或 •。**先找带提示符的**：
    2026-11-18 真机，发「你好」，Codex 答「• 你好！……」——以前从下往上第一个包含「你好」的就是答复那一行，把它当成了回显，
    取它下面的内容，只剩界面，微信里收到「（没有可读的答复）」。Claude 答「● 你好」也一样。
    画面上找不到带提示符的回显，才退回原来的办法（包含就算）。"""
    first = squash(next((l for l in sent.split("\n") if l.strip()), ""))
    if not first:
        return None
    key = first[:40]
    loose = None
    for i in range(len(lines) - 1, -1, -1):
        line = _clean_line(lines[i])
        got = squash(_PROMPT.sub("", line))
        if not (got and (key in got or (len(got) >= 6 and got in key))):
            continue
        if _PROMPT.match(line):
            return i
        if loose is None:
            loose = i
    return loose


def _new_lines(before, after):
    """发送后有、发送前没有的行（按出现顺序；同样的行按个数抵消）。"""
    left = {}
    for l in before:
        left[l] = left.get(l, 0) + 1
    out = []
    for l in after:
        if left.get(l):
            left[l] -= 1
        else:
            out.append(l)
    return out


def extract(before, after, sent, agent="default"):
    """返回答复文字（可能是空串）。before、after 是 terminal read --screen 的行。"""
    rules = CHROME.get(agent, CHROME["default"])
    i = _find_prompt(after, sent)
    if i is not None:
        body = after[i + 1:]
        # 回显可能是多行的：跳过和你发的话后面几行一样的
        rest = [squash(l) for l in sent.split("\n")[1:] if l.strip()]
        while body and rest and squash(_PROMPT.sub("", _clean_line(body[0]))) == rest[0]:
            body, rest = body[1:], rest[1:]
    else:
        body = _new_lines(before, after)
    out = []
    for line in body:
        line = _clean_line(line)
        if _is_chrome(line, rules):
            if not line.strip() and out and out[-1] != "":
                out.append("")
            continue
        out.append(line)
    text = "\n".join(_only_words(out, agent)).strip("\n")
    return re.sub(r"\n{3,}", "\n\n", text)


# ---------- 只留智能体说的话（第 3 步） ----------
# 每一段从顶格的「圆点 + 空格」开始，到下一个顶格、不空的行为止（中间的空行、缩进的行都算这一段：
# Codex「Edited 2 files」两个文件之间隔着空行）。真画面（2026-11-18）：
#   Codex 0.167.1：「• Explored」「  └ List ls -la」「    Read README.md」「    + Show details」；
#                  「• Ran <命令>」「  └ <输出>」「    + 27 lines (^t to expand)」；「• Exited (status 1) false」「  └ (no output)」；
#                  「• Edited 2 files (+2 -1)」「  └ new.txt (+1 -0)」「    1 +hello」；「• Browsing the web」「• Searched the web for …」；
#                  它说的话是「• 改好了。」续行缩进两格，话里的列表画成「  • …」。
#   Claude Code 2.1.322：「● Update(README.md)」「  ⎿  Added 2 lines, removed 1 line」「      1 -# demo」；
#                  读文件、搜索、跑命令收成一行、没有圆点、缩进两格，跟在上一段话下面：「  Searched for 1 pattern, read 1 file」「  Ran 1 shell command」。
# 真机微信里（2026-11-18，Codex）：「• 你好！今天想聊点什么？」下面一行「  └ Tip: Use /archive to archive the current session.」。
BULLETS = {"codex": "•", "claude": "●"}
# 不论有没有「└」「⎿」这一行，都是工具记录的段头
_TOOL_HEAD = {
    "codex": [
        r"^Explor(ed|ing)$",
        r"^Exited \(status -?\d+\)",
        r"^(Edited|Added|Deleted|Editing|Adding|Deleting) .*\(\+\d+ -\d+\)$",
        r"^(Browsing|Searching) the web$",
        r"^Searched the web\b",
        r"^(Waited|Waiting) for background terminal",
        r"^Interacted with background terminal",
        r"^Viewed [Ii]mage\b",
        r"^Updated Plan$",
    ],
    "claude": [],
}
# 下面要有「└」（Codex）或「⎿」（Claude）开头的一行才算工具记录的段头：只看段头，可能是一句话的开头（「Ran the tests …」）
_TOOL_HEAD_WITH_RESULT = {
    "codex": [r"^(Ran|Running|Called|Calling) \S"],
    "claude": [r"^[A-Z][\w ]{0,40}\("],          # Update(README.md)、Bash(…)、Web Search(…)、Fetch(…)
}
_RESULT_MARK = {"codex": "└", "claude": "⎿"}
# Claude Code 收起来的工具记录（一整行，可能带「(ctrl+o to expand)」）
_CLAUSE = (r"(?:searched for|searching for|read|reading|listed|listing|ran|running|wrote|writing|fetched|fetching|did)"
           r" \d+ [a-z]+(?: [a-z]+)?")
_COLLAPSED = re.compile(r"^\s*%s(?:, %s)*(?:…|\.\.\.)?\s*(?:\(ctrl\+o to expand\))?\s*$" % (_CLAUSE, _CLAUSE), re.I)
_TIP = re.compile(r"^\s*└\s*Tip: ")


def _indent(line):
    return len(line) - len(line.lstrip(" "))


def _segments(lines, bullets):
    """按顶格的行切段。返回 [(段头, 这一段的行)]：段头是圆点；顶格但不是圆点的是 None；
    第一段可能是 ""：回显被顶出画面时，画面最上面是上一段的续行，段头不在画面上。"""
    segs = [("", [])]
    for line in lines:
        if line.strip() and _indent(line) == 0:
            segs.append((next((b for b in bullets if line.startswith(b + " ")), None), [line]))
        else:
            segs[-1][1].append(line)
    return [s for s in segs if s[1]]


def _dedent(lines):
    return [l[2:] if l.startswith("  ") else l for l in lines]


def _is_tool(head_text, rest, agent):
    names = [agent] if agent in BULLETS else list(BULLETS)
    if _COLLAPSED.match(head_text):
        return True
    for name in names:
        if any(re.search(r, head_text) for r in _TOOL_HEAD[name]):
            return True
        mark = _RESULT_MARK[name]
        if any(re.search(r, head_text) for r in _TOOL_HEAD_WITH_RESULT[name]) and \
                any(l.strip().startswith(mark) for l in rest):
            return True
    return False


def _drop_lines(lines):
    """段里面要去掉的行：Claude 收起来的工具记录；Codex 的「└ Tip: …」和它折行出来的、缩进更深的几行。"""
    out, tip = [], None
    for line in lines:
        if tip is not None:
            if line.strip() and _indent(line) > tip:
                continue
            tip = None
        if _TIP.match(line):
            tip = _indent(line)
            continue
        if line.strip() and _COLLAPSED.match(line):
            continue
        out.append(line)
    return out


def _only_words(lines, agent):
    """去掉工具记录，留下的每段去掉圆点、续行去掉两格缩进。没有圆点的段（别的程序、顶格的「■ 出错」）原样留着。"""
    bullets = [BULLETS[agent]] if agent in BULLETS else list(BULLETS.values())
    out = []
    for head, seg in _segments(lines, bullets):
        if head is None:
            out.extend(_drop_lines(seg))
            continue
        if head == "":
            out.extend(_dedent(_drop_lines(seg)))
            continue
        first, rest = seg[0][len(head) + 1:], seg[1:]
        if _is_tool(first.strip(), rest, agent):
            # 段后的空行留一个，免得前后两段话贴在一起
            if out and out[-1] != "":
                out.append("")
            continue
        out.append(first)
        out.extend(_dedent(_drop_lines(rest)))
    return out


def startup_answer(lines):
    """启动时停在信任目录、跳过权限模式的警告或有新版本的画面上：返回替你选「信任」「同意」「跳过」要敲的键；
    不是这几种（或看不清）返回 None。
    信任、跳过权限：在选项里找带 Yes 的那一行，从选中的那一行（❯ 或 › 开头）往上或往下挪过去再回车；没有 Yes 选项就不碰。
    更新：按 Esc（画面上写着 esc skip）。别的确认（权限、要不要执行命令）一律不替你回答。"""
    tail = _tail(lines)
    if all(any(re.search(r, l) for l in tail) for r in _UPDATE):
        return ESC
    trust = any(re.search(r, l) for l in tail for r in _TRUST)
    bypass = all(any(re.search(r, _clean_line(l)) for l in tail) for r in _BYPASS)
    if not (trust or bypass):
        return None
    options = [m for m in (_OPTION.match(_clean_line(l)) for l in tail) if m]
    yes = next((i for i, m in enumerate(options) if m.group("word").lower() == "yes"), None)
    if yes is None:
        return None
    sel = next((i for i, m in enumerate(options) if m.group("sel")), 0)
    step = DOWN if yes > sel else UP
    return step * abs(yes - sel) + ENTER
