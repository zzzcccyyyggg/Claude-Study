"""命令行参数校验。sudoers 已经限定了参数格式，这里按同样的规则再校验一次。"""

import re
from dataclasses import dataclass
from typing import Optional

from .errors import UsageError

ID_RE = re.compile(r"ws0[1-8]", re.ASCII)
# 任何一个端口组的工作区端口（6768 到 6775、7768 到 7775、8768 到 8775、9768 到 9775）。
# 是不是这台服务器所在的那一组，要等读出端口组之后由 set-port 自己判断。
PORT_RE = re.compile(r"[6-9]7(?:6[89]|7[0-5])", re.ASCII)

NO_ARG = ("host-status", "allocate", "host-packages", "comm-packages", "fw-compat", "files-list", "port-group", "open-ports-list")
ID_ONLY = ("provision", "setup", "start", "stop", "status", "link", "pair-offer", "rdp-password", "wxbridge-status", "set-egress", "clear-egress", "test-egress",
           "set-identity", "clear-identity", "set-resources", "set-contacts", "set-sshkey", "clear-sshkey", "files-info",
           "repair-agents", "set-open-ports")
DESTROY_OPTIONS = ("--keep-home", "--delete-home")
# set-component 编号 组件 on|off（设计 19）。组件和开关都是固定的词，sudoers 里逐条列出
COMPONENT_NAMES = ("desktop", "rdp", "files", "wxbridge")
COMPONENT_SWITCHES = ("on", "off")
# wxbridge-mode 编号 manual|auto：微信桥的人工模式 / 自动模式（管理页面详情里的开关）
WXBRIDGE_MODES = ("manual", "auto")
# orcalink 动作 通讯区编号（设计 25）。动作是固定的词；目标不在命令里，只认记录里通讯区创建时选定的那一个
ORCALINK_ACTIONS = ("add", "remove", "pair")
# agent 编号 动作 智能体：页面上每个智能体的安装、更新、卸载；agent 编号 check all：「检查新版本」。都是固定的词，sudoers 里逐条列出
AGENT_ACTIONS = ("install", "update", "uninstall", "check")
AGENT_NAMES = ("codex", "claude", "grok", "antigravity")
# orca-runtime 动作：整机共用的 Orca 运行程序（管理页面的「更新 Orca」）。run 只由 workspace-orca-update.service 执行，
# restart-stale 只由 setup.sh 以 root 执行（换过 Orca 之后重启还在跑旧版的套），这两个 sudoers 里都没有
ORCA_RUNTIME_ACTIONS = ("status", "update", "run", "restart-stale")
# host-clean 动作：根分区清理（设计 32）。scan、run 在 sudoers 里（run 的清理项从标准输入读）；auto 只由 setup.sh 以 root 执行
HOST_CLEAN_ACTIONS = ("scan", "run", "auto")
# mihomo 动作：Mihomo 代理出口的来源和服务器默认出口（设计 33）。除了 list，请求都是一行 JSON，走标准输入
MIHOMO_ACTIONS = ("list", "add", "update", "refresh", "remove", "default", "test")
# filelink 动作 通讯区编号（设计 26）：文件互传通道。同样，目标只认记录里的那一个
FILELINK_ACTIONS = ("add", "remove", "key")
# compute 动作 编号（设计 29）：本地算力站。pair-file 和 set 的内容从标准输入读（一行 JSON）。
# register-key 只由 root 的 workspace-compute-register@wsNN.service 调用（读网关写的配对请求），sudoers 里没有它
# renew 只由安装面板（root 的 SSH）调用；stations 改模式、备注（设计 29 十六）
COMPUTE_ACTIONS = ("pair-file", "set", "remove", "revoke-pair", "status", "register-key", "renew", "stations")


@dataclass(frozen=True)
class Command:
    name: str
    ws_id: Optional[str] = None
    option: Optional[str] = None
    port: Optional[int] = None
    component: Optional[str] = None


def parse_id(text):
    if not isinstance(text, str) or not ID_RE.fullmatch(text):
        raise UsageError("编号必须是 ws01 到 ws08")
    return text


def parse_port(text):
    if not isinstance(text, str) or not PORT_RE.fullmatch(text):
        raise UsageError("端口不对：只能是 6768 到 6775，换了端口组的是 7768 到 7775 这样的")
    return int(text)


def parse_args(argv):
    if not argv:
        raise UsageError("缺少子命令")
    name, rest = argv[0], list(argv[1:])

    if name in NO_ARG:
        if rest:
            raise UsageError("该子命令不接受参数")
        return Command(name)

    if name in ID_ONLY:
        if len(rest) != 1:
            raise UsageError("该子命令只接受一个编号")
        return Command(name, parse_id(rest[0]))

    if name == "destroy":
        if len(rest) != 2 or rest[1] not in DESTROY_OPTIONS:
            raise UsageError("destroy 需要编号和 --keep-home 或 --delete-home 之一")
        return Command(name, parse_id(rest[0]), option=rest[1])

    if name == "set-port":
        if len(rest) != 2:
            raise UsageError("set-port 需要编号和端口")
        return Command(name, parse_id(rest[0]), port=parse_port(rest[1]))

    if name == "set-component":
        if len(rest) != 3 or rest[1] not in COMPONENT_NAMES or rest[2] not in COMPONENT_SWITCHES:
            raise UsageError("set-component 需要编号、desktop|rdp|files|wxbridge 之一、on|off 之一")
        return Command(name, parse_id(rest[0]), option=rest[2], component=rest[1])

    if name == "wxbridge-mode":
        if len(rest) != 2 or rest[1] not in WXBRIDGE_MODES:
            raise UsageError("wxbridge-mode 需要编号和 manual|auto 之一")
        return Command(name, parse_id(rest[0]), option=rest[1])

    if name == "orca-runtime":
        if len(rest) != 1 or rest[0] not in ORCA_RUNTIME_ACTIONS:
            raise UsageError("orca-runtime 需要 status|update|run|restart-stale 之一")
        return Command(name, option=rest[0])

    if name == "host-clean":
        if len(rest) != 1 or rest[0] not in HOST_CLEAN_ACTIONS:
            raise UsageError("host-clean 需要 scan|run|auto 之一")
        return Command(name, option=rest[0])

    if name == "mihomo":
        if len(rest) == 1 and rest[0] == "reconcile":  # 专用定时器，不放进 sudoers
            return Command(name, option="reconcile")
        if len(rest) == 2 and rest[0] in ("verify", "ready"):  # 只给单元的前后检查，不放进 sudoers
            return Command(name, parse_id(rest[1]), option=rest[0])
        if len(rest) != 1 or rest[0] not in MIHOMO_ACTIONS:
            raise UsageError("mihomo 需要 list|add|update|refresh|remove|default|test 之一")
        return Command(name, option=rest[0])

    if name == "agent":
        # check 只跟 all（一次查所有智能体的版本），别的动作只跟一个智能体
        if len(rest) != 3 or rest[1] not in AGENT_ACTIONS or (
                rest[2] != "all" if rest[1] == "check" else rest[2] not in AGENT_NAMES):
            raise UsageError("agent 需要编号、install|update|uninstall 之一和 codex|claude|grok|antigravity 之一，或者 check all")
        return Command(name, parse_id(rest[0]), option=rest[1], component=rest[2])

    if name == "orcalink":
        if len(rest) != 2 or rest[0] not in ORCALINK_ACTIONS:
            raise UsageError("orcalink 需要 add|remove|pair 之一和一个通讯区编号")
        return Command(name, parse_id(rest[1]), option=rest[0])

    if name == "filelink":
        if len(rest) != 2 or rest[0] not in FILELINK_ACTIONS:
            raise UsageError("filelink 需要 add|remove|key 之一和一个通讯区编号")
        return Command(name, parse_id(rest[1]), option=rest[0])

    if name == "compute":
        if len(rest) != 2 or rest[0] not in COMPUTE_ACTIONS:
            raise UsageError("compute 需要 pair-file|set|remove|revoke-pair|status|register-key|renew|stations 之一和一个工作区编号")
        return Command(name, parse_id(rest[1]), option=rest[0])

    raise UsageError("未知子命令")
