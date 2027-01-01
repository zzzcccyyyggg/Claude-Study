"""微信桥入口（设计 24 D3-5）：把已经写好的界面、调度、后端接起来，一直跑。

配置在 ~/.wxbridge/config.json（设计 23 第 3.6 节）。没有目标表时，用通讯区里唯一的那个 Orca 环境
（orcalink pair 起的名字，就是目标工作区的编号）生成两项目标：claude、codex。主控名优先用配置里的，
没有就用 D0 诊断记下的那个（~/.wxbridge/diag/config.json），再没有就是「主控」。

这个模块不自己看组件开关的目录约定以外的东西。开关文件由入口脚本和 control_off 一起看：
启动时在，入口直接以 3 退出；跑起来以后每一轮再看，看到就退出。看守脚本在关着的时候不把它拉起来。

配置不够（还没有 Orca 环境、配置读不懂……）时不退出：主循环照样跑，状态写成 not-ready，主控发话就回原因，
隔半分钟再看一次，能连上了以退出码 4 退出，看守脚本用新配置重新拉起。wxbridge status 把状态说成人话。
"""
import json
import os
import re
import subprocess
import sys
import time

from . import dispatch, orca_client, yieldlock
from .backend import OrcaBackend
from .bridge import STATES, Bridge, Peer
from .common import Fail, load_json, setup_env
from .inbound import Inbound
from .outfiles import OutFiles
from .store import Store
from .xfer_client import XferClient

ENV_NAME = re.compile(r"ws0[1-8]\Z")
TARGET_NAME = re.compile(r"[A-Za-z][A-Za-z0-9-]{0,31}\Z")
LOG_WORD = re.compile(r"[A-Za-z0-9-]{1,32}\Z")
# 设计 24 D3-6：开专用终端用的词，只来自配置；和 orca_client 里拦的是同一套规则
COMMAND_RE = orca_client.COMMAND_RE
TITLE_RE = orca_client.TITLE_RE
SELECTOR_RE = orca_client.SELECTOR_RE
# 终端标题要中性：ws01 里的智能体能列出终端，不能让它从标题里看出微信的存在
NEUTRAL_BAD = ("wxbridge", "weixin", "wechat", "微信")


# 没连上工作区的原因：固定英文词（写进 status.json 和日志）→ 给人看的话（回到微信、wxbridge status）。不含路径和凭据
WHY = {
    "no-orca": "通讯区里还没有 Orca 环境。到管理页面打开这个通讯区的「Orca 通道」开关，等它显示「已连到」目标工作区；"
               "之后半分钟内微信桥自己接上，不用重新登录桌面",
    "many-orca": "通讯区里的 Orca 环境不止一个，微信桥不知道该连哪一个",
    "bad-config": "微信桥的配置文件 config.json 读不懂",
    "bad-worktree": "微信桥配置里的 worktree 不对。用 wxbridge worktree path:/目标家目录 重新设置",
    "bad-targets": "微信桥配置里的目标表（config.json 的 targets）不对",
    "no-peers": "名单里一个微信号、一个群都没有（这台服务器的通讯区没开私聊时，要在管理页面「高级 → 微信群」里配群）",
}


class ConfigError(Exception):
    """配置或环境不够，连不上工作区。why 是 WHY 里的词；话是给管理员看的，不含路径和凭据。"""

    def __init__(self, why):
        super().__init__(WHY[why])
        self.why = why


def _diag_contact(store):
    path = os.path.join(store.root, "diag", "config.json")
    try:
        with open(path, encoding="utf-8") as handle:
            data = json.load(handle)
    except (OSError, ValueError):
        return None
    name = data.get("contact") if isinstance(data, dict) else None
    if isinstance(name, str) and name.strip():
        return name.strip()
    return None


def _valid_targets(value):
    if not isinstance(value, dict) or not value:
        return False
    for name, spec in value.items():
        if not isinstance(name, str) or not TARGET_NAME.fullmatch(name):
            return False
        if not isinstance(spec, dict):
            return False
        if not isinstance(spec.get("environment"), str) or not ENV_NAME.fullmatch(spec["environment"]):
            return False
        terminal = spec.get("terminal", name)
        if not isinstance(terminal, str) or not terminal.strip() or len(terminal) > 80:
            return False
        agent = spec.get("agent", "claude")
        if agent not in ("claude", "codex"):
            return False
        if spec.get("mode", "own") not in ("own", "attach"):
            return False
        if "command" in spec and not (isinstance(spec["command"], str) and COMMAND_RE.fullmatch(spec["command"])):
            return False
        if "title" in spec:
            title = spec["title"]
            if not (isinstance(title, str) and TITLE_RE.fullmatch(title)) or any(w in title.lower() for w in NEUTRAL_BAD):
                return False
        if "worktree" in spec and not (isinstance(spec["worktree"], str) and SELECTOR_RE.fullmatch(spec["worktree"])):
            return False
    return True


TARGET_HOME_RE = re.compile(r"/home/[a-z][a-z0-9_-]{1,15}")


def target_home():
    """控制目录里 workspace-ctl 写的目标工作区的家目录（root 写，这里只读）。2026-11-20 起用户名可以自己指定，
    家目录不再一定是 /home/<编号>。没有（老服务器）、读不了、写法不对返回 None，就按编号算。"""
    try:
        with open(os.path.join(control_dir(), "target-home"), encoding="ascii") as handle:
            text = handle.read(64).strip()
    except (OSError, UnicodeError):
        return None
    return text if TARGET_HOME_RE.fullmatch(text) else None


def default_targets(environment, worktree=None, suffix="", home=None):
    """一个 Orca 环境上的两个目标：微信桥自己在目标工作区里开一个专用终端（设计 24 D3-6）。
    worktree 是 orca 的工作树选择器（wxbridge worktree 设置的）；没设置就用目标工作区的家目录：home（控制目录里
    workspace-ctl 写的 target-home），没有就是 path:/home/<编号>（环境名就是目标工作区的编号）。以前没设置就不开终端、回一句说明，
    每装一个通讯区都要管理员进去手敲 wxbridge worktree（2026-11-17：「客户很多，安装时能做的都要做好」）。
    terminal 只在 mode 为 attach（按标题找已经在跑的终端）时用。"""
    if not worktree and ENV_NAME.fullmatch(environment or ""):
        worktree = "path:" + (home or "/home/" + environment)
    out = {}
    for name in ("claude", "codex"):
        # 第二个及以后的微信号（设计 24 D5）各开各的终端：标题 ext-claude-2 …，记录也各存各的
        spec = {"environment": environment, "terminal": name + suffix, "agent": name, "mode": "own", "command": name,
                "title": "ext-" + name + suffix}
        if worktree:
            spec["worktree"] = worktree
        out[name] = spec
    return out


def list_environments(run=None):
    """通讯区里 orca environment list 的名字。只认 ws0[1-8]。读失败当没有，不把输出带出来。"""
    cli = os.path.join(os.path.expanduser("~"), ".orca", "cli", "bin", "orca")
    if not os.access(cli, os.X_OK):
        return []
    run = run or subprocess.run
    try:
        proc = run([cli, "environment", "list", "--json"], capture_output=True, text=True, timeout=20)
    except (OSError, subprocess.TimeoutExpired):
        return []
    if proc.returncode != 0:
        return []
    try:
        data = json.loads(proc.stdout or "")
    except ValueError:
        return []
    envs = data.get("result", {}).get("environments") if isinstance(data, dict) else None
    if not isinstance(envs, list):
        return []
    names = []
    for item in envs:
        name = item.get("name") if isinstance(item, dict) else None
        if isinstance(name, str) and ENV_NAME.fullmatch(name) and name not in names:
            names.append(name)
    return names


CONTACTS_MAX = 5   # 微信号最多 5 个，群另外最多 5 个（管理员 2026-11-19，以前是合计 4 个）
GROUPS_MAX = 5
AGENTS = ("claude", "codex")
GROUP_MEMBERS_MAX = 10
BRACKETS = "()（）[]【】"


def _contact_ok(name):
    return (isinstance(name, str) and 1 <= len(name) <= 32 and name == name.strip()
            and not any(ord(ch) < 32 or ord(ch) == 127 or ch in "/\\" for ch in name))


def _plain_ok(name):
    """群名、成员名、小号在群里的名字：和微信号一样，再加上不许有括号（群的标题是「群名(人数)」）。"""
    return _contact_ok(name) and not any(ch in BRACKETS for ch in name)


def _no_at(name):
    """「@静默」→「静默」：别人 @ 小号时显示的是 @ 后面的名字，管理页面上照着抄容易把 @ 也带上。不是字符串原样返回。"""
    return name.lstrip("@＠").strip() if isinstance(name, str) else name


def contacts_text():
    """控制目录里管理页面写的名单（root 写，这里只读）。没有、读不了返回 None。"""
    try:
        with open(os.path.join(control_dir(), "contacts.json"), encoding="utf-8") as handle:
            return handle.read(16384)
    except (OSError, UnicodeError):
        return None


def features(text):
    """装机时选的功能（设计 28）：名单里写了 "private": false 就是没开私聊，"group": false 就是没开群聊。
    没写（以前的名单、都开着）都是开着。返回 (私聊, 群聊)。"""
    try:
        data = json.loads(text or "")
    except ValueError:
        return True, True
    if not isinstance(data, dict):
        return True, True
    return data.get("private") is not False, data.get("group") is not False


def parse_contacts(text):
    """名单 → [{"name", "agent", 可选 "model"、"effort"}]，1 到 5 个、名字不重复。
    不对返回 None（当作没有，用老办法的主控名）。模型和强度要能拼进启动命令：模型只许字母、数字、点、下划线、连字符，
    强度要是这个智能体认的。空的模型、强度当作没配。
    没开私聊（设计 28，名单里 "private": false）返回 []：一个号也不认，**也不退回老办法认「主控」**。"""
    try:
        data = json.loads(text or "")
    except ValueError:
        return None
    if isinstance(data, dict) and data.get("private") is False:
        return []
    items = data.get("contacts") if isinstance(data, dict) else None
    if not isinstance(items, list) or not 1 <= len(items) <= CONTACTS_MAX:
        return None
    out, seen = [], set()
    for item in items:
        if not isinstance(item, dict):
            return None
        name, agent = item.get("name"), item.get("agent", "claude")
        if not _contact_ok(name) or agent not in AGENTS or name.lower() in seen:
            return None
        model, effort = item.get("model") or None, item.get("effort") or None
        if model is not None and not (isinstance(model, str) and orca_client.MODEL_RE.fullmatch(model)):
            return None
        if effort is not None and effort not in orca_client.EFFORTS[agent]:
            return None
        seen.add(name.lower())
        entry = {"name": name, "agent": agent}
        if model:
            entry["model"] = model
        if effort:
            entry["effort"] = effort
        out.append(entry)
    return out


def parse_groups(text, contacts):
    """名单里的群（设计 27 D6-2）→ [{"name", "self", "members", "agent", 可选 "model"、"effort"}]。没有群是 []。
    读不懂（格式不对、和微信号重名、超过 5 个群……）返回 None：群一个也不认，状态里报 contactsBad。
    规矩和 workspace-ctl 的 check_groups 一样（这里再查一遍：文件是 root 写的，但微信桥不该因为它不对就乱认）。"""
    try:
        data = json.loads(text or "")
    except ValueError:
        return None
    if isinstance(data, dict) and data.get("group") is False:
        return []   # 没开群聊（设计 28）：名单里就算有群也不认
    items = data.get("groups", []) if isinstance(data, dict) else None
    if not isinstance(items, list) or contacts is None or len(items) > GROUPS_MAX:
        return None
    taken = {c["name"].lower() for c in contacts}
    out = []
    for item in items:
        if not isinstance(item, dict):
            return None
        name, me, members, agent = item.get("name"), item.get("self"), item.get("members"), item.get("agent", "claude")
        # 名字前面多写的 @ 去掉（2026-11-19 真机：小号在第二个群里填成了「@静默」，群里每句「@静默 …」都按「没 @ 小号」扔了，
        # 日志全是 drop no-at）。名单是 root 写的，这里只认，不改文件
        me = _no_at(me)
        members = [_no_at(m) for m in members] if isinstance(members, list) else members
        if not _plain_ok(name) or name.lower() in taken or not _plain_ok(me) or agent not in AGENTS:
            return None
        if not isinstance(members, list) or not 1 <= len(members) <= GROUP_MEMBERS_MAX:
            return None
        if not all(_plain_ok(m) for m in members) or len({m.lower() for m in members}) != len(members):
            return None
        model, effort = item.get("model") or None, item.get("effort") or None
        if model is not None and not (isinstance(model, str) and orca_client.MODEL_RE.fullmatch(model)):
            return None
        if effort is not None and effort not in orca_client.EFFORTS[agent]:
            return None
        taken.add(name.lower())
        entry = {"name": name, "self": me, "members": list(members), "agent": agent}
        if model:
            entry["model"] = model
        if effort:
            entry["effort"] = effort
        out.append(entry)
    return out


def apply_launch(targets, contact):
    """管理页面给这个号配的模型和强度，写进它那个智能体的启动命令。没配就不改（还是 claude / codex）。"""
    if not isinstance(targets, dict) or not isinstance(contact, dict):
        return
    agent = contact.get("agent")
    spec = targets.get(agent)
    if not isinstance(spec, dict) or not (contact.get("model") or contact.get("effort")):
        return
    spec["command"] = orca_client.agent_command(agent, contact.get("model"), contact.get("effort"))


SLOTS_KEEP = 64   # peers.json 里最多记这么多个名字（删掉的号也记着：加回来时接着用它自己的会话）


def assign_slots(store, names, file="peers.json"):
    """每个微信号一个固定的编号（peers.json），名单怎么排、删了谁、加了谁都不变。
    编号决定这个号的状态放在哪（1 是根目录，别的是 peers/<编号>/：看过的气泡、队列、记住的终端）和它的终端标题
    （ext-codex、ext-codex-<编号>）。

    2026-11-18 真机：以前按名单里的**位置**排（第一个用根目录、第二个用 peers/2 ……），管理页面上加了第三个号又删掉、
    顺序一变，号和状态就串了：一个号接着用了另一个号的「看过的气泡」，把它早就处理过的「44」又交给了智能体一遍；
    终端也认领了别的号的（智能体答复里提到了另一个号发的图）。编号从来不复用：删掉的号的编号留着，新名字拿新的编号。
    没有 peers.json 时（升级上来的第一次）按现在的顺序 1、2、3……，和以前按位置放的一样，升级不丢状态。"""
    data = store.load(file, default=None)
    slots = data.get("slots") if isinstance(data, dict) else None
    slots = {k: v for k, v in (slots if isinstance(slots, dict) else {}).items()
             if isinstance(k, str) and isinstance(v, int) and not isinstance(v, bool) and v >= 1}
    used = set()
    for k in list(slots):
        if slots[k] in used:   # 文件被改坏、两个名字同一个编号：后一个当作没记过，拿新的编号
            del slots[k]
        else:
            used.add(slots[k])
    nxt = data.get("next") if isinstance(data, dict) else None
    nxt = nxt if isinstance(nxt, int) and not isinstance(nxt, bool) else 1
    top = max([nxt - 1] + list(slots.values()))
    changed = False
    for name in names:
        if name not in slots:
            top += 1
            slots[name] = top
            changed = True
    if len(slots) > SLOTS_KEEP:
        # 只丢不在名单里、编号最小的（最早的）；编号本身不复用（next 只增不减）
        for old in sorted((k for k in slots if k not in names), key=lambda k: slots[k]):
            if len(slots) <= SLOTS_KEEP:
                break
            del slots[old]
            changed = True
    if changed or not isinstance(data, dict):
        store.save(file, data={"slots": slots, "next": top + 1})
    return {name: slots[name] for name in names}


def assign_group_slots(store, names):
    """每个群一个固定的编号（group-slots.json，和微信号的分开数）：状态在 peers/g<编号>/，终端是 ext-claude-g<编号>。
    规矩和 assign_slots 一样：跟着群名走，删了的编号不复用。返回 {群名: "g<编号>"}。"""
    return {name: "g%d" % n for name, n in assign_slots(store, names, file="group-slots.json").items()}


def basic_config(store):
    """不管目标表的那一半：认哪几个微信号、引用怎么处理。配置读不懂时也给得出来（没连上工作区时主循环照样要认主控）。
    目标表是空的。微信号先看管理页面写的名单（控制目录里的 contacts.json，设计 24 D5），没有再用老办法：
    config.json 里的 contact，再没有就是诊断记下的，再没有是「主控」。
    contactsBad：控制目录里有名单、但读不懂（以前不声不响地退回「主控」一个号，管理页面上配的号发话没人理）。"""
    saved = store.load("config.json", default=None) or {}
    saved = saved if isinstance(saved, dict) else {}
    text = contacts_text()
    contacts = parse_contacts(text)
    groups = parse_groups(text, contacts) if contacts is not None else []
    bad = text is not None and (contacts is None or groups is None)
    groups = groups or []
    if contacts is None:
        contact = saved.get("contact")
        if not isinstance(contact, str) or not contact.strip():
            contact = _diag_contact(store) or "主控"
        else:
            contact = contact.strip()
        contacts = [{"name": contact, "agent": "claude"}]
    quote = saved.get("quote")
    if quote not in ("drop", "inline"):
        quote = "drop"
    slots = assign_slots(store, [c["name"] for c in contacts]) if contacts else {}
    gslots = assign_group_slots(store, [g["name"] for g in groups]) if groups else {}
    # 没开私聊时（设计 28）没有主控：contact 是 None，群的提醒没处发就不发
    return {"contact": contacts[0]["name"] if contacts else None, "contacts": contacts, "groups": groups, "quote": quote, "targets": {},
            "defaultTarget": None, "contactsBad": bad,
            "peers": [{"name": c["name"], "agent": c["agent"], "slot": slots[c["name"]], "targets": {},
                       "defaultTarget": None} for c in contacts]
            + [{"name": g["name"], "agent": g["agent"], "slot": gslots[g["name"]], "targets": {}, "defaultTarget": None,
                "kind": "group", "members": g["members"], "self": g["self"]} for g in groups]}


def load_config(store, environments):
    """读配置。没有目标表时用 environments() 的结果。返回 bridge 要的 cfg；连不上工作区抛 ConfigError。"""
    saved = store.load("config.json", default=None) or {}
    if not isinstance(saved, dict):
        raise ConfigError("bad-config")
    base = basic_config(store)
    worktree = saved.get("worktree")
    if worktree is not None and not (isinstance(worktree, str) and SELECTOR_RE.fullmatch(worktree)):
        raise ConfigError("bad-worktree")
    targets = saved.get("targets")
    if targets is None:
        found = list(environments())
        if len(found) != 1:
            raise ConfigError("many-orca" if found else "no-orca")
        targets = default_targets(found[0], worktree, home=target_home())
    elif not _valid_targets(targets):
        raise ConfigError("bad-targets")
    else:
        targets = {name: dict(spec) for name, spec in targets.items()}
        for spec in targets.values():
            if worktree and spec.get("mode", "own") == "own" and "worktree" not in spec:
                spec["worktree"] = worktree
    default = saved.get("defaultTarget")
    if not isinstance(default, str) or default not in targets:
        default = "claude" if "claude" in targets else next(iter(targets))
    listed = parse_contacts(contacts_text()) is not None
    environment = next(iter(targets.values()))["environment"]
    peers = []
    for c, spec in zip(base["contacts"] + base["groups"], base["peers"]):
        slot = spec["slot"]
        if spec.get("kind") == "group":
            # 每个群自己的会话（设计 27）：终端 ext-claude-g1 …，和私聊的分开；智能体、模型、强度照管理页面
            mine = default_targets(environment, worktree, suffix="-" + slot, home=target_home())
            apply_launch(mine, c)
            peers.append(dict(spec, targets=mine, defaultTarget=c["agent"]))
            continue
        if slot == 1:
            # 编号 1 用 config.json 里的目标表（手写的启动命令、attach 模式……），和只认一个号时一样
            mine = {name: dict(t) for name, t in targets.items()}
            # 管理页面给这个号选的智能体，比 config.json 里的 defaultTarget 优先
            pick = c["agent"] if listed and c["agent"] in mine else default
        else:
            mine = default_targets(environment, worktree, suffix="-%d" % slot, home=target_home())
            pick = c["agent"] if c["agent"] in mine else "claude"
        apply_launch(mine, c)
        peers.append({"name": c["name"], "agent": c["agent"], "slot": slot, "targets": mine, "defaultTarget": pick})
    if not peers:
        # 一个号、一个群都没有（设计 28：没开私聊、群还没配）：main 不起主循环，只报 no-peers
        return dict(base, targets=targets, defaultTarget=default, peers=[])
    first = peers[0]
    return dict(base, targets=first["targets"], defaultTarget=first["defaultTarget"], peers=peers)


def control_dir():
    chosen = os.environ.get("WXBRIDGE_CONTROL_DIR")
    if chosen:
        return chosen
    if os.path.isdir("/tmp/.wxbridge-control"):
        return "/tmp/.wxbridge-control"
    return "/run/wxbridge-control"


def control_off():
    return os.path.exists(os.path.join(control_dir(), "off"))


def control_mode():
    """管理页面上「人工模式 / 自动模式」开关写的请求（控制目录里的 mode.json）；没有或读不懂是 None。"""
    try:
        with open(os.path.join(control_dir(), "mode.json"), encoding="utf-8") as handle:
            data = json.load(handle)
    except (OSError, ValueError):
        return None
    return data if isinstance(data, dict) else None


LOG_MAX = 1024 * 1024   # 日志超过 1 MB 就改名成 log.1（只留一份旧的），不会一直长下去


def make_log(store):
    """只追加固定的英文词。正文、路径、命令输出都不进这个文件。"""
    def log(*parts):
        if not parts or any(not isinstance(part, str) or not LOG_WORD.fullmatch(part) for part in parts):
            return
        line = time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime()) + " " + " ".join(parts) + "\n"
        path = store.path("log")
        try:
            if os.path.getsize(path) > LOG_MAX:
                os.replace(path, path + ".1")
        except OSError:
            pass   # 还没有日志、或者别的线程刚改过名
        fd = os.open(path, os.O_WRONLY | os.O_CREAT | os.O_APPEND | os.O_NOFOLLOW, 0o600)
        try:
            os.write(fd, line.encode())
        finally:
            os.close(fd)
    return log


def peer_store(store, slot):
    """编号 1 用根目录（和以前只认一个号时一样）；别的用 peers/<编号>/（群是 peers/g<编号>/）。
    编号见 assign_slots：跟着名字走，不跟着名单里的位置。"""
    return store if slot == 1 else Store(os.path.join(store.root, "peers", str(slot)))


def build(store, cfg, off=None, blocked=None, recheck=None, yield_check=None):
    from .ui import WeChatUi
    outbox = dispatch.Outbox(store)
    specs = cfg.get("peers")
    if specs is None:
        specs = [{"name": cfg["contact"], "agent": "claude", "slot": 1, "targets": cfg["targets"], "defaultTarget": cfg["defaultTarget"]}]
    if not specs:
        raise ValueError("no peers")   # main 先看过了：一个号一个群都没有时不建主循环（idle）
    peers = []
    log = make_log(store)
    # 主控（第一个微信号）：群的进度和提醒发给它。没开私聊（设计 28）就没有主控：这些提醒不发，绝不发进群里
    first_contact = next((spec for spec in specs if spec.get("kind") != "group"), None)
    admin = dispatch.PeerOutbox(outbox, first_contact["name"]) if first_contact else None
    for i, spec in enumerate(specs, 1):
        ps = peer_store(store, spec.get("slot") or i)
        # 每条要发回微信的话都写明发给谁：只剩一个号时也写，免得名单改了以后把给别人的话发进这个号的对话
        box = dispatch.PeerOutbox(outbox, spec["name"])
        backend = OrcaBackend(spec["targets"], store=ps)
        group = spec.get("kind") == "group"
        dispatcher = dispatch.Dispatcher(ps, list(spec["targets"]), backend, box, log=log,
                                         group=spec["name"] if group else None, admin=admin if group else None)
        peers.append(Peer(spec["name"], ps, spec["targets"], spec["defaultTarget"], dispatcher, box, time.time,
                          kind="group" if group else "contact", members=spec.get("members") or (),
                          self_name=spec.get("self")))
    signature = contacts_text()
    saved = store.load("config.json", default=None)
    # 智能体放进工作区 out/ 的文件自动发回来（设计 26 D4-3）；config.json 里 outAuto 为 false 时只有 /取 才发
    auto = not (isinstance(saved, dict) and saved.get("outAuto") is False)
    # 群的文件和图片默认关（设计 27 已定的第 6 条）：发文件只管微信号，群的答复里写了 out/ 的文件也不发
    contacts = [p for p in peers if not p.is_group]
    out_files = OutFiles(XferClient(), store, contacts, log=log, auto=auto)
    out_files.watch_answers()   # 答复里写了 data/transfer/out/<名> 的，把文件发给收这条答复的人
    ui = WeChatUi(store, [p.name for p in contacts], groups=[p.name for p in peers if p.is_group])
    return Bridge(ui=ui, store=store, cfg=cfg, out_files=out_files,
                  dispatcher=peers[0].dispatcher, outbox=outbox, control_off=off or control_off, control_mode=control_mode,
                  log=log, blocked=blocked, recheck=recheck,
                  yield_check=yield_check or (lambda: yieldlock.holder(store) is not None),
                  files=Inbound(XferClient()), peers=peers,
                  config_changed=lambda: contacts_text() != signature)


IDLE_EVERY = 5          # 秒：一个号一个群都没有时，多久看一次名单和组件开关
IDLE_STATUS_EVERY = 10  # 秒：那时多久写一次 status.json（和主循环一样，免得 wxbridge status 说它没在跑）


def idle(store, off=None, changed=None, sleep=time.sleep, wall=time.time):
    """名单里一个微信号、一个群都没有（设计 28：这台服务器没开私聊，管理页面上还没配群；或者开了群聊、关了私聊之后群也删了）。
    不碰微信，不加载认字程序，只写状态 not-ready / no-peers；名单变了以 RELOAD 退出（看守脚本用新名单重新拉起），
    组件开关关了以 3 退出。"""
    from .bridge import RELOAD, VERSION
    off = off or control_off
    if changed is None:
        signature = contacts_text()
        changed = lambda: contacts_text() != signature  # noqa: E731
    written = None
    while True:
        if off():
            return 3
        if changed():
            return RELOAD
        now = int(wall())
        if written is None or now - written >= IDLE_STATUS_EVERY:
            store.save("status.json", data={
                "version": VERSION, "state": "not-ready", "updatedAt": now, "why": "no-peers", "lastIn": None, "lastOut": None,
                "current": None, "queued": 0, "sendq": 0, "notes": [], "contacts": 0, "groups": 0, "contactsBad": False,
                "manual": store.exists("pause"), "timing": None})
            written = now
        sleep(IDLE_EVERY)


def connect(store, environments=None):
    """(cfg, blocked)：连得上就是 (完整配置, None)；连不上是 (只有主控名的配置, {"why", "text"})。"""
    try:
        return load_config(store, environments or list_environments), None
    except ConfigError as exc:
        return basic_config(store), {"why": exc.why, "text": str(exc)}


def main(argv=None):
    if argv:
        print("微信桥 run 不接受参数", file=sys.stderr)
        return 2
    store = Store()
    if yieldlock.holder(store) is not None:
        # 诊断或校准正在用（拿着锁）：不起来，不加载任何东西；看守脚本等锁没了再拉起
        print("诊断或校准正在用微信和内存，微信桥先不起来，做完会自己回来", file=sys.stderr)
        return yieldlock.YIELD
    cfg, blocked = connect(store)
    if not cfg["peers"]:
        print("名单里一个微信号、一个群都没有，微信桥先不动微信；名单有了会自己重新起来", file=sys.stderr)
        return idle(store)
    if blocked:
        print("微信桥还没连上工作区：%s。先照样运行，主控发话会回这个原因" % blocked["text"], file=sys.stderr)
    setup_env()
    from . import x11
    x11.guard_wechat()   # 只点微信、只往微信里按键（见 x11.guard_wechat）
    bridge = build(store, cfg, blocked=blocked, recheck=(lambda: connect(store)[1]) if blocked else None)
    try:
        return bridge.run()
    except KeyboardInterrupt:
        return 0
    except Fail as exc:
        print("微信桥停了：%s" % exc, file=sys.stderr)
        return 1


def worktree_main(argv=None, store=None):
    """wxbridge worktree [选择器]：看或设置「在目标工作区的哪个工作树里开专用终端」（设计 24 D3-6）。
    选择器是 orca 的写法，例如 path:/home/ws01。不带参数只显示现在的设置。"""
    store = store or Store()
    argv = list(argv or [])
    saved = store.load("config.json", default=None)
    saved = saved if isinstance(saved, dict) else {}
    if not argv:
        current = saved.get("worktree")
        if current:
            print("现在的设置：%s" % current)
        else:
            print("没有另外指定：用目标工作区的家目录（path:/home/<目标编号>）。要换的写法：wxbridge worktree path:/家目录路径")
        return 0
    if len(argv) != 1 or not SELECTOR_RE.fullmatch(argv[0]):
        print("选择器不合规。写法：path:/绝对路径，或 name:显示名，或 branch:分支名（不能有空格以外的特殊符号）", file=sys.stderr)
        return 2
    saved["worktree"] = argv[0]
    store.save("config.json", data=saved)
    print("已记下：%s。微信桥下次要开终端时用它" % argv[0])
    return 0


PAUSED_NOW = "现在是：已暂停（人工模式）。微信桥只看不动。\n要恢复：再点一次这个图标，或执行  wxbridge pause off"
RUNNING_NOW = "现在是：运行中。微信桥接着工作。\n要暂停：再点一次这个图标，或执行  wxbridge pause on"


YES = ("y", "yes", "是", "好")


def confirmed(answer):
    """桌面图标开的窗口里，只有明明白白输入 y（或「是」）再回车才算同意。单按回车、粘进来的一句话都不算
    （2026-11-19 真机：图标被误运行，窗口里又被按了回车，微信桥就被停下、切到人工模式）。"""
    return (answer or "").strip().lower() in YES


def _ask(prompt, input_fn=input):
    try:
        return input_fn(prompt)
    except EOFError:
        return ""


def pause_main(argv=(), input_fn=input):
    """桌面图标「暂停/恢复微信桥」：拨 ~/.wxbridge/pause，正在跑的主循环下一轮就看得到。
    不带参数是切换（图标用）；on = 暂停，off = 恢复，status = 只看现在是哪个。on、off 是幂等的，说不清现在是哪个状态时用它们。
    每次都把「现在是什么状态」打印出来（图标开的窗口里能看到）。"""
    args = [a for a in argv if a != "--here"]
    mode = args[0] if args else "toggle"
    if len(args) > 1 or mode not in ("toggle", "on", "off", "status"):
        print("用法：wxbridge pause [on|off|status]（不带参数是切换）")
        return 2
    store = Store()
    paused = store.exists("pause")
    if mode == "toggle" and "--here" in argv:
        # 桌面图标点开的：先说现在是什么、点了会怎样，输入 y 才切（防止图标被误运行、窗口里被误按回车）
        print(PAUSED_NOW if paused else RUNNING_NOW)
        want = "自动（微信桥接着自动收发）" if paused else "人工（微信桥只看不动，不收不发）"
        if not confirmed(_ask("\n要切到%s吗？输入 y 再回车就切；直接关掉这个窗口就是不改：" % want, input_fn)):
            print("没有改。" + ("还是人工模式。" if paused else "微信桥照常自动工作。") + "这个窗口可以关掉了")
            return 0
    if mode == "on" or (mode == "toggle" and not paused):
        if not paused:
            store.touch("pause")
        paused = True
    elif mode == "off" or (mode == "toggle" and paused):
        if paused:
            store.remove("pause")
        paused = False
    print(PAUSED_NOW if paused else RUNNING_NOW)
    return 0


ENTRY = os.path.join(os.path.dirname(os.path.dirname(os.path.abspath(__file__))), "wxbridge")
STALE = 90  # 秒：状态文件这么久没更新，主循环就是没在跑（正常每 10 秒左右写一次）
TO_SWITCH = "管理页面 → 这个通讯区 → 高级 → 服务状态 → 「微信桥」开关"


def fresh_status(store, now, since=None):
    """主循环最近写的状态；没写过、太久没更新（或早于 since）返回 None。"""
    data = store.load("status.json", default=None)
    if not isinstance(data, dict) or not isinstance(data.get("updatedAt"), int):
        return None
    if now - data["updatedAt"] > STALE or (since is not None and data["updatedAt"] < since):
        return None
    return data


def describe(store=None, now=None, off=None):
    """微信桥现在怎么样、要做什么，几行人话（wxbridge status、校准结束时用）。只读，不改任何东西。"""
    store = store or Store()
    now = time.time() if now is None else now
    off = control_off() if off is None else off
    if off:
        return ["微信桥：已被管理员关闭。要打开：" + TO_SWITCH]
    data = fresh_status(store, now)
    if data is None:
        old = store.load("status.json", default=None)
        if isinstance(old, dict) and isinstance(old.get("updatedAt"), int):
            head = "微信桥：没在跑（状态停在 %d 分钟前，当时是「%s」）。" % (
                int(now - old["updatedAt"]) // 60, STATES.get(old.get("state"), old.get("state")))
        else:
            head = "微信桥：没在跑（从没写过状态）。正常是登录通讯区桌面时自动拉起的。"
        return [head, "要拉起它（已经在跑的话什么也不做）：", "%s start" % ENTRY]
    state = data.get("state")
    hint = {
        "running": "主控发 /桥 应回状态",
        "starting": "刚起来，十几秒后再看",
        "paused": "只看不动。要恢复：%s pause off" % ENTRY,
        "not-ready": WHY.get(data.get("why"), "原因不明"),
        "diag": "诊断或校准正在用鼠标和内存，做完会自己回来",
        "no-window": "微信没在运行：双击桌面上的「微信」图标",
        "logged-out": "在浏览器桌面里用小号手机扫码登录微信",
        "needs-calibration": "微信窗口放不到固定的位置和大小：多半是被最大化了、被拖动了，或者开着别的微信窗口（看图、搜一搜）。把多余的微信窗口关掉、微信窗口还原，半分钟内自己好；一直这样再双击「校准微信桥」（装好以后一般只做一次）",
        "wrong-chat": "微信里切不到主控那个对话：确认小号的对话列表里有主控（名字要对得上）",
        "off": TO_SWITCH,
    }.get(state, "")
    lines = ["微信桥：%s。%s" % (STATES.get(state, state), hint)]
    if state != "not-ready" and data.get("why") in WHY:
        # 界面上的问题（掉线、找不到窗口）比「没连上工作区」先报；两个都有时一起说，省得解决一个又冒出一个
        lines.append("另外还没连上工作区：" + WHY[data["why"]])
    if isinstance(data.get("timing"), dict) and all(isinstance(v, int) for v in data["timing"].values()):
        from .bridge import timing_text
        lines.append(timing_text(data["timing"]))
    if state == "wrong-chat":
        seen = store.load("title.json", default=None)
        names = [c["name"] for c in (parse_contacts(contacts_text()) or [])]
        if isinstance(seen, dict) and isinstance(seen.get("title"), str):
            shown = " / ".join(p for p in seen["title"].split("\n") if p.strip()) or "（什么字也没认出来）"
            lines.append("最近一次认出来的对话标题是「%s」%s。标题要和名单里的名字整个对上（两头的符号不算）；"
                         "对不上就截图微信窗口顶上标题那一块发给开发" % (shown, "，名单里是：" + "、".join(names) if names else ""))
    if data.get("contactsBad") is True:
        lines.append("另外：管理页面写的微信号名单读不懂，微信桥只认了一个号。在管理页面「高级 → 微信号」里重新保存一次")
    return lines


def status_main():
    """wxbridge status：把 status.json 说成人话。"""
    for line in describe():
        print(line)
    return 0


def start_bridge(popen=subprocess.Popen):
    """在后台拉起看守脚本，和桌面自启动拉起的一样（新会话：关掉终端它也不停）。
    已经有看守在跑时，新的拿不到锁（watch.lock）自己退出，所以重复执行无害。"""
    popen([ENTRY], stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
          start_new_session=True, close_fds=True)


def start_main():
    """wxbridge start：微信桥没在跑时（桌面自启动没拉起来）手动拉起。组件开关关着时入口已经拦下了。"""
    start_bridge()
    print("已在后台拉起微信桥（已经在跑的话什么也没做）。十几秒后执行  %s status  看它的状态" % ENTRY)
    return 0


def wait_started(store, since, clock=time.time, sleep=time.sleep, limit=30):
    """等主循环写出 since 之后的状态，最多 limit 秒。写出来了返回 True。"""
    deadline = clock() + limit
    while clock() < deadline:
        if fresh_status(store, clock(), since=since) is not None:
            return True
        sleep(1)
    return False


def calibrate_main():
    """桌面图标「校准微信桥」：走 D0 的人工指位置，记完抄到微信桥自己读的 layout.json。"""
    from .diag import UI, step_calibrate
    setup_env()
    ui = UI()
    store = Store()
    now = fresh_status(store, time.time())
    ok_now = now is not None and now.get("state") in ("running", "paused", "not-ready")
    ui.say("校准只要在装好以后做一次；微信升级了、界面变了，或者微信窗口还原了、多余的窗口关了，微信桥还一直说「微信窗口不在原位」时才要再做。" +
           ("微信桥现在工作正常，不用校准。" if ok_now else ""))
    if not confirmed(ui.ask("校准时微信桥会先停下，做完自己回来。要现在校准吗？输入 y 再回车开始；直接关掉这个窗口就是不校准：")):
        ui.say("没有校准，微信桥照常工作。这个窗口可以关掉了")
        return 0
    try:
        # 校准也要加载认字程序、动鼠标：先让微信桥退出（见 yieldlock.py），做完放开锁，微信桥几秒后自己回来
        with yieldlock.hold(say=ui.say):
            step_calibrate(ui, None)
    except Fail as exc:
        ui.say("失败：%s" % exc)
        return 1
    saved = load_json("layout.json")
    if not isinstance(saved, dict) or not isinstance(saved.get("window"), dict) or not isinstance(saved.get("points"), dict):
        ui.say("失败：没有记下位置")
        return 1
    store = Store()
    store.save("layout.json", data=saved)
    ui.say("校准完成，位置已交给微信桥")
    finish_calibrate(ui, store)
    return 0


def finish_calibrate(ui, store, start=start_bridge, clock=time.time, sleep=time.sleep):
    """校准完说清楚微信桥现在怎么样。没在跑（新装的通讯区、自启动没拉起来……）就把它拉起来，等它报状态。
    以前这里只说「正在运行的话半分钟内会用上」，没在跑时人就停在这个窗口不知道下一步。"""
    now_status = fresh_status(store, clock())
    if not control_off() and (now_status is None or now_status.get("state") == "diag"):
        # 没在跑；或者刚才为校准让出来了（看守脚本几秒后会拉起，拉起也无害：只会有一个看守）
        ui.say("等微信桥回来，等它报状态（最多 30 秒）……" if now_status else "微信桥没在跑，现在把它拉起来，等它报状态（最多 30 秒）……")
        since = int(clock())
        start()
        if not wait_started(store, since, clock=clock, sleep=sleep):
            ui.say("30 秒内没等到它报状态。下面是现在看到的：")
    data = fresh_status(store, clock())
    if data is not None and data.get("state") in ("running", "needs-calibration", "starting"):
        lines = ["微信桥：在跑，半分钟内会用上新位置。之后主控发 /桥 应回状态"]
    else:
        lines = describe(store, clock())
    for line in lines:
        ui.say(line)
    ui.say("这个窗口可以关掉了")
