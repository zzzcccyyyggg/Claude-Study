"""Mihomo 代理出口（设计 33，2026-12-12）。

一句话：配了 Mihomo 出口的套，转发程序（设计 11）的上游不再是管理员填的 SOCKS5/HTTP，而是服务器本机**这一套自己的 Mihomo**
（wsNN-mihomo.service，以专用的 wsNNm 运行，入口在 127.0.0.1:(17880+编号)，有口令）。Mihomo 只负责「说节点的协议」：
订阅、手动添加、Clash 文件里的节点（ss、vmess、trojan、hysteria2……）。工作区那一侧什么都不变：命名空间里的规则、
套接字、转发程序、断网保护、健康探测都是设计 11 的。

这里做这些事：
- 来源（sources.json，root 专用）：手动添加、订阅链接、Clash 文件三种，可以同时有好几个。订阅和文件的节点、代理组
  存在 nodes/<编号>.<版本>.json（最近一次有效的；刷新失败不清空）。订阅链接、手动节点的账号口令只在这两个 root 专用的文件里，
  不进 state.json、日志、命令行、接口返回。
- 解析：Clash 格式（YAML）只取 proxies 和 proxy-groups；分流规则、DNS、tun、入口、控制接口、节点集一律不取，列出来告诉
  管理员。组里的直连成员（DIRECT 等）去掉、列出来；去掉以后空了的组不能选。链接列表（ss://、trojan://、vless://、
  vmess://、hysteria2://）转成同样的节点。
- 每套的 Mihomo 配置（wsNN-mihomo.yaml）：只放这一套选的那个节点或代理组（展开组里的成员）；先拒绝节点自身地址，其他目标交给选定的出口；没有 DNS：节点的域名由 workspace-ctl 先解析，写进 hosts。
  解析出来的地址和端口同时钉进服务器这边的表（inet wsegress_host 里 wsNNm 的那一段，TCP 和 UDP）和单元的
  IPAddressAllow：Mihomo 只连得到选中的节点，配置写错、订阅里藏着直连，也走不出服务器自己的地址。
- 选择：跟随服务器默认出口（持续跟随，换默认时跟着换）、单独指定、停用（断网，不回直连）。选的出口不可用
  （来源删了、节点没了、订阅到期、地址解析不到）也是断网：入口交给 REJECT。
- 生效：提交之前先用 `mihomo -t` 检查选择，授权改变后无法应用则停止旧实例。切换时仅重启这一套的 Mihomo，
  没在跑就等下次启动。每套各报各的结果（applied / pending / unchanged / failed）。
"""

from contextlib import contextmanager

import base64
import errno
import queue
import threading
import hashlib
import http.client
import ipaddress
import json
import os
import re
import secrets
import socket
import ssl
import time
import urllib.parse

from . import config, errors
from .errors import CtlError, UsageError
from .runner import UnmanagedFile
from .state import derive, derive_for, shown_text, valid_pick, valid_pick_name

STEP = "Mihomo 出口"
_BAD = "Mihomo 出口参数不合法"

# Mihomo 内置的出口名：订阅里的节点、组不能叫这些（叫了就会被当成直连、拒绝）
RESERVED = frozenset(("DIRECT", "REJECT", "REJECT-DROP", "PASS", "COMPATIBLE", "GLOBAL", "WS-SELECTED"))
PROXY_TYPES = ("ss", "ssr", "vmess", "vless", "trojan", "hysteria", "hysteria2", "tuic", "socks5", "http", "snell", "anytls",
               "mieru", "ssh")
GROUP_TYPES = ("select", "url-test", "fallback", "load-balance")
_GROUP_FIELDS = {"url": str, "interval": int, "tolerance": int, "lazy": bool, "timeout": int, "max-failed-times": int,
                 "strategy": str, "expected-status": str, "disable-udp": bool}
_STRATEGIES = ("consistent-hashing", "round-robin", "sticky-sessions")
# 节点上这些选项去掉：指定网卡、路由标记（专用用户本来也没有权限，留着只会起不来）
_PROXY_DROP_KEYS = ("interface-name", "routing-mark")
# Clash 文件里不取的部分（名字给管理员看）
_IGNORED_TOP = {
    "rules": "分流规则（rules）", "rule-providers": "规则集（rule-providers）", "proxy-providers": "节点集（proxy-providers）",
    "sub-rules": "子规则（sub-rules）", "dns": "DNS 设置", "hosts": "hosts", "tun": "tun", "listeners": "入口（listeners）",
    "sniffer": "嗅探（sniffer）", "script": "脚本（script）", "external-controller": "控制接口", "mixed-port": "本机端口",
    "port": "本机端口", "socks-port": "本机端口", "redir-port": "本机端口", "tproxy-port": "本机端口",
}
_HOST_RE = re.compile(
    r"(?=.{1,253}\Z)[A-Za-z0-9_](?:[A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?(?:\.[A-Za-z0-9_](?:[A-Za-z0-9_-]{0,61}[A-Za-z0-9_])?)*\Z",
    re.ASCII,
)
_DIGITS_AND_DOTS = re.compile(r"[0-9.]+\Z", re.ASCII)
_SOURCE_KINDS = ("manual", "subscription", "file")
_MANUAL_TYPES = ("socks5", "http")
_MAX_INTERVAL_HOURS = 168
_DEFAULT_INTERVAL_HOURS = 24
_LISTENER_NAME = "ws"

# 一套用不了选的出口的原因（给页面按固定的话显示）
REASONS = {
    "disabled": "已停用：这一套断网，不会回到直连",
    "no-default": "服务器还没有设默认出口",
    "source-missing": "选的来源已经删除",
    "expired": "订阅已到期",
    "revoked": "订阅已撤权，请重新授权",
    "pick-missing": "选的节点或代理组已不在来源里",
    "unresolved": "节点的地址解析不到",
    "too-many": "选中的组展开后超过 512 个节点",
    "not-applied": "本次选择还未生效",
}
# 拉取、解析失败的类别（给页面按固定的话显示；不带订阅链接，也不带对方返回的内容）
FETCH_ERRORS = {
    "address": "订阅地址解析不到，或不是公网地址",
    "via": "更新线路不可用，请另选线路或改为由服务器直接获取",
    "start": "临时测试实例没有启动",
    "invalid-config": "所选出口未通过 Mihomo 配置检查，原配置已保留",
    "too-many": "选中的组超过 512 个节点",
    "connect": "连不上订阅地址",
    "tls": "订阅地址的证书不对",
    "timeout": "订阅地址超时",
    "http": "订阅地址返回了错误",
    "revoked": "订阅拒绝授权，已阻断相关出口",
    "redirect": "订阅地址跳转太多次",
    "size": "内容太大（最多 8 MiB）",
    "expanded": "展开后的节点或组太大，请减少成员后再试",
    "instance-size": "所选组展开后单套配置超过 1 MiB 或超过 4096 条地址端口规则，请改选较小的组或单个节点",
    "empty": "内容是空的",
    "format": "看不懂的格式",
    "no-nodes": "里面没有能用的节点",
    "yaml": "服务器缺少 python3-yaml，读不了 Clash 格式",
}


def _fail(message="这一步失败"):
    raise CtlError(errors.STEP_FAILED, STEP, message)


class ContentError(Exception):
    def __init__(self, kind):
        super().__init__(kind)
        self.kind = kind


# ---------------------------------------------------------------- 校验：节点和代理组

class _Budget:
    def __init__(self, n):
        self.n = n


def _plain(value, budget, depth=0):
    """不可信的解析结果 → 只含 JSON 类型的副本。限深度、限总数（YAML 的锚点能让一份很小的文件展开成巨大的结构）。"""
    budget.n -= 1
    if budget.n < 0 or depth > 6:
        raise ValueError("too big")
    if value is None or type(value) is bool:
        return value
    if type(value) is int:
        if abs(value) > 2 ** 53:
            raise ValueError("int")
        return value
    if type(value) is float:
        if value != value or value in (float("inf"), float("-inf")):
            raise ValueError("float")
        return value
    if type(value) is str:
        if len(value) > 4096:
            raise ValueError("str")
        return value
    if type(value) is list:
        return [_plain(item, budget, depth + 1) for item in value]
    if type(value) is dict:
        out = {}
        for key, item in value.items():
            if type(key) is not str or not (1 <= len(key) <= 64):
                raise ValueError("key")
            out[key] = _plain(item, budget, depth + 1)
        return out
    raise ValueError("type")


def check_server(server):
    """节点的地址：公网 IPv4，或主机名。返回 None 表示可以，否则是原因。"""
    if type(server) is not str or not server:
        return "没有地址"
    if ":" in server:
        return "IPv6 地址暂不支持"
    if _DIGITS_AND_DOTS.fullmatch(server):
        try:
            ipaddress.IPv4Address(server)
        except ValueError:
            return "地址不对"
        if not _public(server):
            return "不是公网地址"
        return None
    if not _HOST_RE.fullmatch(server) or server.lower() == "localhost" or server.lower().endswith(".localhost"):
        return "地址不对"
    return None


def port_ranges(value):
    """hysteria、hysteria2 的端口跳跃（ports: "443,20000-30000"）→ [(起, 止)]。不对返回 None。"""
    if type(value) is int:
        value = str(value)
    if type(value) is not str or not value or len(value) > 200:
        return None
    out = []
    for part in value.replace("/", ",").split(","):
        part = part.strip()
        low, sep, high = part.partition("-")
        if not part.isascii() or not low.isdigit() or (sep and not high.isdigit()):
            return None
        a, b = int(low), int(high) if sep else int(low)
        if not (1 <= a <= b <= 65535):
            return None
        out.append((a, b))
    return out if 1 <= len(out) <= 16 else None


def _unsafe_option(item, root=True):
    """供应方配置只允许描述该节点。嵌套的传输、插件字段也不能指定外部文件或前置出口。"""
    if isinstance(item, list):
        return any(_unsafe_option(v, False) for v in item)
    if not isinstance(item, dict):
        return False
    for key, value in item.items():
        k = key.lower().replace("_", "-").strip()
        if k in ("private-key", "private-key-path", "certificate", "certificate-path", "ca", "ca-str", "ca-file",
                 "client-key", "client-cert", "client-certificate", "ssh-key", "dialer-proxy", "proxy-provider",
                 "hosts-file", "key-file", "cert-file", "known-hosts", "known-hosts-file"):
            return True
        if k in _PROXY_DROP_KEYS and (not root or key != k):
            return True
        if root and k in ("name", "server", "type", "port", "ports") and k != key:
            return True
        if _unsafe_option(value, False):
            return True
    return False


def check_proxy(raw):
    """一个节点（来自订阅、文件，不可信）→ (节点, None, 说明) 或 (None, 原因, [])。说明是去掉了什么。"""
    if type(raw) is not dict:
        return None, "格式不对", []
    name = raw.get("name")
    if not valid_pick_name(name):
        return None, "名字不合格", []
    if name.upper() in RESERVED:
        return None, "名字和内置出口重名", []
    try:
        proxy = _plain(raw, _Budget(400))
    except (ValueError, RecursionError):
        return None, "内容太复杂或含不支持的值", []
    kind = proxy.get("type")
    if kind in ("direct", "dns", "reject"):
        return None, "直连、DNS、拒绝类型不能用作出口", []
    if kind == "wireguard":
        return None, "WireGuard 暂不支持", []
    if kind not in PROXY_TYPES:
        return None, "不支持的类型", []
    why = check_server(proxy.get("server"))
    if why:
        return None, why, []
    port = proxy.get("port")
    if type(port) is str and port.isascii() and port.isdigit() and len(port) <= 5:
        port = proxy["port"] = int(port)
    if type(port) is not int or not (1 <= port <= 65535):
        return None, "端口不对", []
    if "ports" in proxy and port_ranges(proxy["ports"]) is None:
        return None, "端口跳跃范围不对", []
    # 不接受引用主机文件、额外出口或覆盖关键字段的变体。不要把供应方的配置当作本机配置。
    if _unsafe_option(proxy):
        return None, "依赖本机文件或前置代理，暂不支持", []
    notes = []
    for key in _PROXY_DROP_KEYS:
        if key in proxy:
            del proxy[key]
            notes.append("去掉了 %s" % key)
    return proxy, None, notes


def _check_group_fields(raw):
    out = {}
    for key, kind in _GROUP_FIELDS.items():
        if key not in raw:
            continue
        value = raw[key]
        if type(value) is not kind or (kind is str and len(value) > 1024) or (kind is int and not (0 <= value <= 86400 * 7)):
            continue
        if key == "url" and not value.startswith(("http://", "https://")):
            continue
        if key == "strategy" and value not in _STRATEGIES:
            continue
        out[key] = value
    return out


def check_groups(raw_groups, proxy_names):
    """代理组 → (组列表, 丢掉的 [(名字, 原因)], 说明 [(名字, 说明)])。成员只能是这个来源里的节点和组；直连成员去掉；
    去掉以后空了的组、互相引用成环的组丢掉（一轮一轮来：丢掉一个组可能让引用它的组也空了）。"""
    groups, dropped, notes = [], [], []
    names = set(proxy_names)
    if type(raw_groups) is not list:
        return groups, dropped, notes
    if len(raw_groups) > config.MIHOMO_MAX_GROUPS:
        dropped.append(("…", "组太多，只取前 %d 个" % config.MIHOMO_MAX_GROUPS))
    membership_count = 0
    for raw in raw_groups[:config.MIHOMO_MAX_GROUPS]:
        if type(raw) is not dict or not valid_pick_name(raw.get("name")):
            dropped.append(("?", "格式不对"))
            continue
        name = raw["name"]
        if name.upper() in RESERVED:
            dropped.append((name, "名字和内置出口重名"))
            continue
        if name in names:
            dropped.append((name, "重名"))
            continue
        kind = raw.get("type")
        if kind == "relay":
            dropped.append((name, "relay 组暂不支持"))
            continue
        if kind not in GROUP_TYPES:
            dropped.append((name, "不支持的组类型"))
            continue
        members = []
        if raw.get("include-all") or raw.get("include-all-proxies"):
            if any(key in raw for key in ("filter", "exclude-filter", "exclude-type")):
                dropped.append((name, "带筛选条件的组暂不支持"))
                continue
            members.extend(proxy_names)
        listed = raw.get("proxies") or []
        if type(listed) is not list:
            dropped.append((name, "成员格式不对"))
            continue
        membership_count += len(members) + len(listed)
        if membership_count > 65536:
            raise ContentError("expanded")
        removed, seen = [], set(members)
        for member in listed:
            if type(member) is not str:
                continue
            if member.upper() in RESERVED:
                removed.append(member)
                continue
            if member not in seen:
                seen.add(member)
                members.append(member)
        if removed:
            notes.append((name, "去掉了直连／拒绝成员 %s" % "、".join(sorted(set(removed)))))
        if raw.get("use") or raw.get("include-all-providers"):
            notes.append((name, "去掉了引用的节点集（use）"))
        names.add(name)
        fields = _check_group_fields(raw)
        if "url" in raw or kind != "select":
            test_url = "https://www.gstatic.com/generate_204"
            if "url" in raw and raw["url"] != test_url:
                notes.append((name, "探测地址换用固定的 HTTPS 连通性测试，原地址不导入"))
                fields.pop("expected-status", None)
            fields["url"] = test_url
        if kind == "select":
            notes.append((name, "手选组使用第一位可用成员。要固定线路请直接选择节点"))
        if set(raw) - set(fields) - {"name", "type", "proxies", "include-all", "include-all-proxies", "use", "include-all-providers"}:
            notes.append((name, "有不支持的组参数，未导入这些参数"))
        groups.append({"name": name, "type": kind, "proxies": members, **fields})
    # 成员只认这个来源里有的；空了的组丢掉，直到不再变
    while True:
        known = set(proxy_names) | {g["name"] for g in groups}
        changed = False
        for group in list(groups):
            kept = [m for m in group["proxies"] if m in known and m != group["name"]]
            if len(kept) != len(group["proxies"]):
                missing = [m for m in group["proxies"] if m not in known]
                if missing:
                    notes.append((group["name"], "去掉了不存在的成员 %d 个" % len(missing)))
                group["proxies"] = kept
                changed = True
            if not kept:
                groups.remove(group)
                dropped.append((group["name"], "组里没有可用的节点"))
                changed = True
        cyclic = _cyclic_groups(groups)
        for group in list(groups):
            if group["name"] in cyclic:
                groups.remove(group)
                dropped.append((group["name"], "组之间互相引用"))
                changed = True
        if not changed:
            return groups, dropped, notes


def _cyclic_groups(groups):
    by_name = {g["name"]: g for g in groups}
    state, bad = {}, set()

    def visit(name, path):
        if state.get(name) == 2:
            return
        if state.get(name) == 1:
            bad.update(path[path.index(name):])
            return
        state[name] = 1
        for member in by_name[name]["proxies"]:
            if member in by_name:
                visit(member, path + [member])
        state[name] = 2

    for name in by_name:
        visit(name, [name])
    return bad


def _dedupe_proxies(raw_list):
    proxies, dropped, notes, seen = [], [], [], set()
    if type(raw_list) is not list:
        return proxies, dropped, notes
    expanded = 0
    for raw in raw_list:
        if len(dropped) > 10000:
            raise ContentError("expanded")
        if len(proxies) >= config.MIHOMO_MAX_PROXIES:
            dropped.append(("…", "节点太多，只取前 %d 个" % config.MIHOMO_MAX_PROXIES))
            break
        proxy, why, more = check_proxy(raw)
        name = raw.get("name") if type(raw) is dict and type(raw.get("name")) is str else "?"
        if proxy is None:
            dropped.append((name[:128], why))
            continue
        if proxy["name"] in seen:
            dropped.append((proxy["name"], "重名（同一个来源里只留第一个）"))
            continue
        expanded += len(json.dumps(proxy, ensure_ascii=False).encode("utf-8"))
        if expanded > config.MIHOMO_MAX_FILE_BYTES:
            raise ContentError("expanded")
        seen.add(proxy["name"])
        proxies.append(proxy)
        notes.extend((proxy["name"], note) for note in more)
    return proxies, dropped, notes


def _nodes(proxies, groups, dropped, notes, ignored):
    # 去掉的节点名和原因里有原样来自订阅的文字：处理成能给页面看的（shown_text）
    result = {
        "proxies": proxies,
        "groups": groups,
        "dropped": [{"name": shown_text(n), "reason": shown_text(r, 200)} for n, r in dropped][:500],
        "notes": [{"name": shown_text(n), "note": shown_text(t, 200)} for n, t in notes][:500],
        "ignored": sorted(set(ignored)),  # 只有 _IGNORED_TOP 里固定的说法
    }
    if (len(_dump(_preview(result)).encode("utf-8")) > config.MIHOMO_MAX_PREVIEW_BYTES
            or len(_dump(result).encode("utf-8")) > config.MIHOMO_MAX_FILE_BYTES):
        raise ContentError("expanded")
    return result


# ---------------------------------------------------------------- 解析：Clash 格式和链接列表

def _yaml_load(text):
    try:
        import yaml
    except ImportError:
        raise ContentError("yaml")
    loader = getattr(yaml, "CSafeLoader", None) or yaml.SafeLoader

    class BoundedLoader(loader):
        # SafeLoader 会在调用方检查预算前递归展开 YAML 合并键。只允许普通别名，不允许合并和重复键。
        def construct_mapping(self, node, deep=False):
            seen = set()
            for key, _ in node.value:
                if key.tag == "tag:yaml.org,2002:merge" or not isinstance(key, yaml.ScalarNode) or key.value in seen:
                    raise ContentError("format")
                seen.add(key.value)
            return super().construct_mapping(node, deep=deep)

    try:
        return yaml.load(text, Loader=BoundedLoader)  # noqa: S506  安全加载器：只构造普通类型
    except (yaml.YAMLError, ValueError, TypeError, OverflowError, RecursionError):
        raise ContentError("format")


def parse_content(text):
    """订阅返回的内容或 Clash 文件 → 节点和代理组（见 _nodes）。没有能用的节点抛 ContentError。"""
    if type(text) is not str:
        raise ContentError("format")
    if len(text.encode("utf-8", "replace")) > config.MIHOMO_MAX_CONTENT_BYTES:
        raise ContentError("size")
    text = text.lstrip("﻿")
    body = text.strip()
    if not body:
        raise ContentError("empty")
    if "://" not in body[:4096]:
        decoded = _b64(body)
        if decoded is not None and "://" in decoded:
            return _from_links(decoded)
        data = _yaml_load(body)
        if type(data) is not dict or ("proxies" not in data and "proxy-groups" not in data):
            raise ContentError("format")
        return _from_clash(data)
    if body.lstrip().startswith(("proxies:", "proxy-groups:", "{")) or "\nproxies:" in body:
        data = _yaml_load(body)
        if type(data) is dict:
            return _from_clash(data)
    return _from_links(body)


def _from_clash(data):
    proxies, dropped, notes = _dedupe_proxies(data.get("proxies") or [])
    groups, gdropped, gnotes = check_groups(data.get("proxy-groups") or [], [p["name"] for p in proxies])
    ignored = [label for key, label in _IGNORED_TOP.items() if key in data]
    out = _nodes(proxies, groups, dropped + gdropped, notes + gnotes, ignored)
    if not proxies:
        raise ContentError("no-nodes")
    return out


def _b64(text):
    compact = re.sub(r"\s+", "", text)
    if not compact or len(compact) % 4 == 1 or not re.fullmatch(r"[A-Za-z0-9+/=_-]+", compact):
        return None
    padded = compact + "=" * (-len(compact) % 4)
    try:
        raw = base64.b64decode(padded.replace("-", "+").replace("_", "/"), validate=True)
        return raw.decode("utf-8")
    except (ValueError, UnicodeDecodeError):
        return None


def _q(query, key, default=None):
    values = query.get(key)
    return values[0] if values else default


def _truthy(value):
    return str(value).lower() in ("1", "true", "yes")


def _transport(proxy, query, host_key="host"):
    net = _q(query, "type", "tcp") or "tcp"
    if net == "ws":
        proxy["network"] = "ws"
        opts = {"path": _q(query, "path", "/") or "/"}
        host = _q(query, host_key)
        if host:
            opts["headers"] = {"Host": host}
        proxy["ws-opts"] = opts
    elif net == "grpc":
        proxy["network"] = "grpc"
        proxy["grpc-opts"] = {"grpc-service-name": _q(query, "serviceName", "") or ""}
    elif net not in ("tcp", ""):
        raise ValueError("network")


def link_to_proxy(line):
    """一条分享链接 → Clash 格式的节点 dict（还没经过 check_proxy）。不认识抛 ValueError。"""
    scheme, sep, rest = line.partition("://")
    scheme = scheme.lower()
    if not sep:
        raise ValueError("scheme")
    if scheme == "vmess":
        decoded = _b64(rest.split("#", 1)[0])
        if decoded is None:
            raise ValueError("vmess")
        data = json.loads(decoded)
        if type(data) is not dict:
            raise ValueError("vmess")
        proxy = {"name": str(data.get("ps") or data.get("add")), "type": "vmess", "server": data.get("add"),
                 "port": int(data.get("port")), "uuid": data.get("id"), "alterId": int(data.get("aid") or 0),
                 "cipher": data.get("scy") or "auto"}
        if data.get("tls") == "tls":
            proxy["tls"] = True
            if data.get("sni"):
                proxy["servername"] = data["sni"]
        net = data.get("net") or "tcp"
        if net == "ws":
            proxy["network"] = "ws"
            proxy["ws-opts"] = {"path": data.get("path") or "/"}
            if data.get("host"):
                proxy["ws-opts"]["headers"] = {"Host": data["host"]}
        elif net == "grpc":
            proxy["network"] = "grpc"
            proxy["grpc-opts"] = {"grpc-service-name": data.get("path") or ""}
        elif net != "tcp":
            raise ValueError("network")
        return proxy
    url = urllib.parse.urlsplit(line)
    name = urllib.parse.unquote(url.fragment) if url.fragment else None
    query = urllib.parse.parse_qs(url.query)
    if scheme == "ss":
        userinfo, at, hostport = url.netloc.rpartition("@")
        if not at:  # ss://BASE64(method:password@host:port)
            decoded = _b64(urllib.parse.unquote(url.netloc))
            if decoded is None:
                raise ValueError("ss")
            userinfo, at, hostport = decoded.rpartition("@")
            if not at:
                raise ValueError("ss")
        else:
            userinfo = urllib.parse.unquote(userinfo)
            if ":" not in userinfo:
                userinfo = _b64(userinfo) or ""
        method, colon, password = userinfo.partition(":")
        host, _, port = hostport.rpartition(":")
        if not colon or not host or not port.isdigit():
            raise ValueError("ss")
        proxy = {"name": name or host, "type": "ss", "server": host, "port": int(port), "cipher": method, "password": password}
        plugin = _q(query, "plugin")
        if plugin:
            parts = plugin.split(";")
            opts = dict(item.partition("=")[::2] for item in parts[1:])
            if parts[0] in ("obfs-local", "simple-obfs"):
                proxy["plugin"] = "obfs"
                proxy["plugin-opts"] = {"mode": opts.get("obfs", "http"), "host": opts.get("obfs-host", "")}
            elif parts[0] == "v2ray-plugin":
                proxy["plugin"] = "v2ray-plugin"
                proxy["plugin-opts"] = {"mode": "websocket", "tls": "tls" in opts, "host": opts.get("host", ""),
                                        "path": opts.get("path", "/")}
            else:
                raise ValueError("plugin")
        return proxy
    host, port = url.hostname, url.port
    if not host or not port:
        raise ValueError("address")
    secret = urllib.parse.unquote(url.username or "")
    if scheme == "trojan":
        proxy = {"name": name or host, "type": "trojan", "server": host, "port": port, "password": secret}
        if _q(query, "sni"):
            proxy["sni"] = _q(query, "sni")
        if _truthy(_q(query, "allowInsecure", "0")):
            proxy["skip-cert-verify"] = True
        _transport(proxy, query)
        return proxy
    if scheme == "vless":
        proxy = {"name": name or host, "type": "vless", "server": host, "port": port, "uuid": secret}
        security = _q(query, "security", "none")
        if security in ("tls", "reality"):
            proxy["tls"] = True
            if _q(query, "sni"):
                proxy["servername"] = _q(query, "sni")
            if _q(query, "fp"):
                proxy["client-fingerprint"] = _q(query, "fp")
        if security == "reality":
            proxy["reality-opts"] = {"public-key": _q(query, "pbk", ""), "short-id": _q(query, "sid", "")}
        if _q(query, "flow"):
            proxy["flow"] = _q(query, "flow")
        _transport(proxy, query)
        return proxy
    if scheme in ("hysteria2", "hy2"):
        if url.password:  # hysteria2://user:pass@ 的写法，口令是整段
            secret = "%s:%s" % (secret, urllib.parse.unquote(url.password))
        proxy = {"name": name or host, "type": "hysteria2", "server": host, "port": port, "password": secret}
        if _q(query, "sni"):
            proxy["sni"] = _q(query, "sni")
        if _truthy(_q(query, "insecure", "0")):
            proxy["skip-cert-verify"] = True
        if _q(query, "obfs"):
            proxy["obfs"] = _q(query, "obfs")
            proxy["obfs-password"] = _q(query, "obfs-password", "")
        if _q(query, "mport"):
            proxy["ports"] = _q(query, "mport")
        return proxy
    raise ValueError("scheme")


def _from_links(text):
    raws, dropped = [], []
    for line in text.splitlines():
        line = line.strip()
        if not line or "://" not in line:
            continue
        if len(raws) + len(dropped) >= config.MIHOMO_MAX_PROXIES * 2:
            raise ContentError("expanded")
        scheme = line.partition("://")[0].lower()[:16]
        if not re.fullmatch(r"[a-z][a-z0-9+-]{0,15}", scheme):
            scheme = "未知"
        try:
            raws.append(link_to_proxy(line))
        except (ValueError, TypeError, KeyError, AttributeError):
            dropped.append(("%s 链接" % scheme, "这种链接暂不支持（%s），请改用 Clash 格式的订阅" % scheme
                            if scheme not in ("ss", "trojan", "vless", "vmess", "hysteria2", "hy2") else "链接写法看不懂"))
    proxies, pdropped, notes = _dedupe_proxies(raws)
    if not proxies:
        raise ContentError("no-nodes")
    return _nodes(proxies, [], dropped + pdropped, notes, [])


# ---------------------------------------------------------------- 拉取订阅

class _PinnedHTTPS(http.client.HTTPSConnection):
    """按事先查过的地址连，证书仍按域名核对。"""

    def __init__(self, host, port, ip, timeout, context):
        super().__init__(host, port, timeout=timeout, context=context)
        self._ip = ip

    def connect(self):
        sock = _dial(self._ip, self.port, self.timeout, self.via)
        self.sock = self._context.wrap_socket(sock, server_hostname=self.host)


class _PinnedHTTP(http.client.HTTPConnection):
    def __init__(self, host, port, ip, timeout):
        super().__init__(host, port, timeout=timeout)
        self._ip = ip

    def connect(self):
        self.sock = _dial(self._ip, self.port, self.timeout, self.via)


def resolve_ipv4(host):
    """主机名 → IPv4 地址（服务器自己的解析）。测试会换掉它。"""
    if _DIGITS_AND_DOTS.fullmatch(host):
        return [host]
    out = []
    try:
        for _f, _t, _p, _n, addr in socket.getaddrinfo(host, None, socket.AF_INET, socket.SOCK_STREAM):
            if addr[0] not in out:
                out.append(addr[0])
    except (OSError, UnicodeError):
        return []
    return out[:16]


def _resolve_batch(names, resolver, timeout=6.0):
    """每个域名只查一次，所有查询合用时间预算。阻塞在系统解析器里的线程不拖住控制程序退出。"""
    unique = sorted(set(names))
    if not unique or timeout <= 0:
        return {}
    deadline = time.monotonic() + timeout
    pending, done = queue.Queue(), queue.Queue()
    for name in unique:
        pending.put_nowait(name)

    def worker():
        while time.monotonic() < deadline:
            try:
                name = pending.get_nowait()
            except queue.Empty:
                break
            try:
                values = sorted({ip for ip in resolver(name) if _public(ip)})[:16]
            except (OSError, UnicodeError, ValueError):
                values = []
            done.put((name, values))

    for _ in range(min(8, len(unique))):
        threading.Thread(target=worker, daemon=True).start()
    answers = {}
    for _ in unique:
        try:
            name, values = done.get(timeout=max(0, deadline - time.monotonic()))
        except queue.Empty:
            break
        if values:
            answers[name] = values
    return answers


def _off_host(ip):
    """不发包，检查订阅目标是否正是本机绑定的公网地址。无法确定时拒绝。"""
    try:
        with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as sock:
            sock.bind((ip, 0))
    except OSError as exc:
        return exc.errno == errno.EADDRNOTAVAIL
    return False


def _public(ip):
    """公网 IPv4（节点地址、解析结果、订阅地址都按这一条判断）。测试会换掉它（测试用文档示例段 203.0.113.0/24）。"""
    try:
        addr = ipaddress.IPv4Address(ip)
    except ValueError:
        return False
    return addr.is_global and not addr.is_multicast


def check_url(url):
    if type(url) is not str or not (1 <= len(url) <= 2048) or any(ord(ch) <= 32 or ord(ch) == 127 for ch in url):
        raise UsageError(_BAD)
    try:
        parts = urllib.parse.urlsplit(url)
    except ValueError:
        raise UsageError(_BAD)
    if parts.scheme not in ("http", "https") or not parts.hostname or "\\" in parts.netloc:
        raise UsageError(_BAD)
    try:
        if parts.port == 0 or check_server(parts.hostname.encode("idna").decode("ascii")):
            raise UsageError(_BAD)
    except (ValueError, UnicodeError):
        raise UsageError(_BAD)
    return url


def fetch_url(url, resolve=None, timeout=config.MIHOMO_FETCH_TIMEOUT, via=None):
    """GET 订阅链接 → (正文, 响应头)。只连公网地址：先解析、查过是公网，再按这个地址连（防止被引去服务器本机、内网的服务）；
    最多跟 3 次跳转，每次都这样查。失败抛 ContentError(类别)。链接不进命令行、不进日志。"""
    resolve = resolve or resolve_ipv4
    deadline = time.monotonic() + timeout
    secure = bool(via)
    for _hop in range(4):
        try:
            parts = urllib.parse.urlsplit(check_url(url))
        except (ValueError, UsageError):
            raise ContentError("address")
        if secure and parts.scheme != "https":
            raise ContentError("address")
        secure = parts.scheme == "https"
        host = parts.hostname.encode("idna").decode("ascii")
        port = parts.port or (443 if parts.scheme == "https" else 80)
        answers = _resolve_batch([host], resolve, min(6.0, deadline - time.monotonic()))
        ips = [ip for ip in answers.get(host, []) if _off_host(ip)]
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            raise ContentError("timeout")
        if not ips:
            raise ContentError("address")
        target = parts.path or "/"
        if parts.query:
            target += "?" + parts.query
        if parts.scheme == "https":
            conn = _PinnedHTTPS(host, port, ips[0], remaining, ssl.create_default_context())
        else:
            conn = _PinnedHTTP(host, port, ips[0], remaining)
        conn.via = via
        headers = {"User-Agent": config.MIHOMO_FETCH_UA, "Accept": "*/*", "Accept-Encoding": "identity"}
        if parts.username or parts.password:
            token = "%s:%s" % (urllib.parse.unquote(parts.username or ""), urllib.parse.unquote(parts.password or ""))
            headers["Authorization"] = "Basic " + base64.b64encode(token.encode("utf-8")).decode("ascii")
        timer = None
        try:
            conn.request("GET", target, headers=headers)
            # 单次 socket 超时管不住每隔几秒只回一个字节的响应，头和正文也要服从同一截止时间。
            def interrupt(sock=conn.sock):
                try:
                    sock.shutdown(socket.SHUT_RDWR)
                except OSError:
                    pass
            timer = threading.Timer(max(0, deadline - time.monotonic()), interrupt)
            timer.daemon = True
            timer.start()
            resp = conn.getresponse()
            if resp.status in (301, 302, 303, 307, 308):
                location = resp.getheader("Location")
                conn.close()
                if not location:
                    raise ContentError("http")
                url = urllib.parse.urljoin(url, location)
                continue
            if resp.status in (401, 403, 410):
                raise ContentError("revoked")
            if resp.status != 200:
                raise ContentError("http")
            length = resp.length
            body = resp.read(config.MIHOMO_MAX_CONTENT_BYTES + 1)
            if time.monotonic() >= deadline:
                raise ContentError("timeout")
            if length is not None and len(body) < min(length, config.MIHOMO_MAX_CONTENT_BYTES + 1):
                raise ContentError("http")
            got = {key.lower(): value for key, value in resp.getheaders()}
        # 对端在握手中断开也会抛 SSLError，归入下面的连接错误。只有校验失败才提示证书有误。
        except ssl.SSLCertVerificationError:
            raise ContentError("tls")
        except socket.timeout:
            raise ContentError("timeout")
        except (OSError, http.client.HTTPException):
            raise ContentError("timeout" if time.monotonic() >= deadline else "connect")
        except (UnicodeError, ValueError):
            raise ContentError("address")
        finally:
            if timer:
                timer.cancel()
            conn.close()
        if len(body) > config.MIHOMO_MAX_CONTENT_BYTES:
            raise ContentError("size")
        try:
            return body.decode("utf-8"), got
        except UnicodeDecodeError:
            raise ContentError("format")
    raise ContentError("redirect")


def userinfo(header):
    """subscription-userinfo: upload=1; download=2; total=3; expire=4 → dict（只要这四个整数）。"""
    out = {}
    if type(header) is not str:
        return None
    for part in header.split(";"):
        key, _, value = part.strip().partition("=")
        if key in ("upload", "download", "total", "expire") and value.strip().isascii() and value.strip().isdigit() and len(value.strip()) <= 16:
            out[key] = int(value.strip())
    return out or None


# ---------------------------------------------------------------- 来源记录（root 专用）

def _empty_doc():
    return {"v": 1, "seq": 0, "sources": {}, "default": None}


def _body(text):
    lines = text.split("\n", 1)
    return lines[1] if lines and lines[0].strip() == config.MANAGED_MARKER and len(lines) > 1 else text


def _dump(obj):
    return config.MANAGED_MARKER + "\n" + json.dumps(obj, ensure_ascii=False, sort_keys=True, separators=(",", ":")) + "\n"


def _read(files, path):
    """通用 read_text 最大 1 MiB。节点文件和生成的配置更大，只读 root 的普通文件，超限时报错。"""
    try:
        data = files.read_owned(path, 0, config.MIHOMO_MAX_FILE_BYTES)
        return data.decode("utf-8") if data is not None else None
    except (OSError, UnicodeError):
        _fail("出口配置读取失败")


def _source_ok(src):
    if type(src) is not dict or src.get("kind") not in _SOURCE_KINDS or not valid_pick_name(src.get("name")):
        return False
    if src["kind"] == "manual":
        proxy = src.get("proxy")
        return type(proxy) is dict and proxy.get("type") in _MANUAL_TYPES and check_server(proxy.get("server")) is None
    if src["kind"] == "subscription":
        return type(src.get("url")) is str and type(src.get("interval")) is int
    return True


def load_doc(files):
    """sources.json → dict。没有就是空的。坏了抛 CtlError（不当成空的：那样会把所有套都当成没选出口）。"""
    text = _read(files, config.MIHOMO_SOURCES)
    if text is None:
        return _empty_doc()
    try:
        doc = json.loads(_body(text))
    except ValueError:
        _fail("来源记录读不出来")
    if (type(doc) is not dict or type(doc.get("sources")) is not dict or type(doc.get("seq")) is not int
            or not all(re.fullmatch(r"s[0-9]{1,6}", key) and _source_ok(src) and src.get("id") == key
                       for key, src in doc["sources"].items())):
        _fail("来源记录读不出来")
    if doc.get("default") is not None and not valid_pick(doc["default"]):
        _fail("来源记录读不出来")
    return doc


def _ensure_dirs(ctx):
    ctx.files.ensure_dir(config.MIHOMO_DIR, 0o700)
    ctx.files.ensure_dir(config.MIHOMO_NODES_DIR, 0o700)


def _write(ctx, path, text, mode=0o600):
    """内容变了才写。返回写没写。"""
    if len(text.encode("utf-8")) > config.MIHOMO_MAX_FILE_BYTES:
        _fail("出口配置超出限制")
    if _read(ctx.files, path) == text:
        return False
    try:
        ctx.files.write_managed(path, text, mode)
    except UnmanagedFile:
        raise CtlError(errors.STEP_FAILED, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖")
    except OSError:
        _fail()
    return True


def save_doc(ctx, doc):
    try:
        _ensure_dirs(ctx)
    except OSError:
        _fail()
    _write(ctx, config.MIHOMO_SOURCES, _dump(doc))


def _nodes_path(src):
    # 新内容先写到新文件。只有 sources.json 原子替换成功，新文件才会被读取。
    key = src.get("nodesKey")
    if key is not None and not re.fullmatch("[0-9a-f]{24}", str(key)):
        _fail("来源记录读不出来")
    name = src["id"] + ("." + str(key) if key else "")
    return "%s/%s.json" % (config.MIHOMO_NODES_DIR, name)


def load_nodes(files, src):
    """一个来源现在的节点和代理组。手动添加的就是它自己那一个节点。读不到当作没有节点。"""
    if src["kind"] == "manual":
        return {"proxies": [manual_proxy(src)], "groups": [], "dropped": [], "notes": [], "ignored": []}
    text = _read(files, _nodes_path(src))
    if text is None:
        return {"proxies": [], "groups": [], "dropped": [], "notes": [], "ignored": []}
    try:
        data = json.loads(_body(text))
    except ValueError:
        return {"proxies": [], "groups": [], "dropped": [], "notes": [], "ignored": []}
    if type(data) is not dict or type(data.get("proxies")) is not list or type(data.get("groups")) is not list:
        return {"proxies": [], "groups": [], "dropped": [], "notes": [], "ignored": []}
    return data


def manual_proxy(src):
    proxy = src["proxy"]
    out = {"name": src["name"], "type": proxy["type"], "server": proxy["server"], "port": proxy["port"]}
    if proxy.get("username") is not None:
        out["username"], out["password"] = proxy["username"], proxy["password"]
    if proxy.get("tls"):
        out["tls"] = True
    return out


def _now(ctx):
    return int(ctx.clock())


def expired(src, now):
    info = src.get("info") or {}
    expire = info.get("expire") if type(info) is dict else None
    return type(expire) is int and 0 < expire <= now


# ---------------------------------------------------------------- 一套用哪个出口

def mihomo_records(ctx):
    return {ws_id: rec for ws_id, rec in sorted(ctx.store.records().items())
            if rec["state"] != "destroyed" and rec.get("egressType") == config.EGRESS_MIHOMO}


def effective_ref(doc, rec, now):
    """这一套现在实际用的出口：(选的 {"source","name"}, None) 或 (None, 原因)。"""
    mode = rec.get("egressMode")
    if mode == "blocked":
        return None, "disabled"
    ref = doc.get("default") if mode == "follow" else rec.get("egressPick")
    if not ref:
        return None, "no-default" if mode == "follow" else "pick-missing"
    src = doc["sources"].get(ref["source"])
    if src is None:
        return None, "source-missing"
    if src.get("revoked"):
        return None, "revoked"
    if mode == "follow" and ref["name"] in src.get("withdrawn", []):
        return None, "pick-missing"
    if expired(src, now):
        return None, "expired"
    return ref, None


def closure(nodes, name):
    """选的节点或组 → 要放进这一套 Mihomo 的 (节点, 组)，按来源里的顺序。名字不在来源里返回 None。"""
    proxies = {p["name"]: p for p in nodes["proxies"]}
    groups = {g["name"]: g for g in nodes["groups"]}
    if name not in proxies and name not in groups:
        return None
    seen, stack = set(), [name]
    while stack:
        item = stack.pop()
        if item in seen:
            continue
        seen.add(item)
        if item in groups:
            stack.extend(groups[item]["proxies"])
        elif item in proxies and proxies[item].get("dialer-proxy"):
            stack.append(proxies[item]["dialer-proxy"])
    return ([p for p in nodes["proxies"] if p["name"] in seen], [g for g in nodes["groups"] if g["name"] in seen])


def plan(ctx, rec, doc, now, resolve=None):
    """这一套的 Mihomo 要放什么：{"target", "proxies", "groups", "hosts", "ref", "reason"}。
    节点的域名在这里解析（解析不到的节点拿掉，组里跟着拿掉；选的那个也没了就是 unresolved）。"""
    resolve = resolve or resolve_ipv4
    ref, reason = effective_ref(doc, rec, now)
    empty = {"target": "REJECT", "proxies": [], "groups": [], "hosts": {}, "ref": None, "reason": reason}
    if ref is None:
        return empty
    nodes = load_nodes(ctx.files, doc["sources"][ref["source"]])
    picked = closure(nodes, ref["name"])
    if picked is None:
        return {**empty, "reason": "pick-missing"}
    proxies, groups = picked
    if len(proxies) > config.MIHOMO_MAX_INSTANCE_PROXIES:
        return {**empty, "reason": "too-many"}
    hosts = _resolve_batch([p["server"] for p in proxies if not _DIGITS_AND_DOTS.fullmatch(p["server"])], resolve)
    usable = [p for p in proxies if _DIGITS_AND_DOTS.fullmatch(p["server"]) or p["server"] in hosts]
    names = {p["name"] for p in usable}
    kept = [dict(g) for g in groups]
    while True:
        known = names | {g["name"] for g in kept}
        changed = False
        for group in list(kept):
            members = [m for m in group["proxies"] if m in known]
            if members != group["proxies"]:
                group["proxies"] = members
                changed = True
            if not members:
                kept.remove(group)
                changed = True
        if not changed:
            break
    usable = [p for p in usable if not p.get("dialer-proxy") or p["dialer-proxy"] in names | {g["name"] for g in kept}]
    known = {p["name"] for p in usable} | {g["name"] for g in kept}
    if ref["name"] not in known:
        return {**empty, "reason": "unresolved"}
    return {"target": ref["name"], "proxies": usable, "groups": kept, "hosts": hosts, "ref": ref, "reason": None,
            "revision": doc["sources"][ref["source"]].get("revision")}


def config_text(info, secret, planned):
    """这一套 Mihomo 的配置（YAML；写成 JSON，JSON 本来就是 YAML）。第一行是管理标记（YAML 注释）。"""
    cfg = {
        "allow-lan": False,
        "bind-address": "127.0.0.1",
        "mode": "rule",
        "log-level": "silent",  # 日志里会有目标地址：一律不写（和转发程序一样，设计 11 第七节）
        "ipv6": False,
        "find-process-mode": "off",
        "geo-auto-update": False,
        "geodata-mode": False,
        "unified-delay": True,
        "tcp-concurrent": False,
        "profile": {"store-selected": False, "store-fake-ip": False},
        "dns": {"enable": False},
        "sniffer": {"enable": False},
        "tun": {"enable": False},
        "hosts": planned["hosts"],
        "external-controller-unix": info["mihomoRun"] + "/ctl.sock",
        "listeners": [{
            "name": _LISTENER_NAME, "type": "socks", "listen": "127.0.0.1", "port": info["mihomoPort"], "udp": False,
            "users": [{"username": config.MIHOMO_LISTENER_USER, "password": secret}],
        }],
        "proxies": planned["proxies"],
        "proxy-groups": planned["groups"],
        "rules": ["MATCH,REJECT"],
    }
    # 不能直接把不可信的节点名拼进规则。固定一个只有一个成员的组，规则里只使用固定名称。
    # 原来的单套代理会拒绝回连代理自己。转发程序现在只知道回环入口，实际节点地址在这里拒绝。
    cfg["x-workspace-target"] = planned["target"]
    cfg["x-workspace-ref"] = planned.get("ref")
    cfg["x-workspace-reason"] = planned.get("reason")
    cfg["x-workspace-revision"] = planned.get("revision")
    if planned["target"] != "REJECT":
        cfg["proxy-groups"] = [*planned["groups"], {"name": "WS-SELECTED", "type": "select", "proxies": [planned["target"]]}]
        cfg["rules"] = ["IP-CIDR,%s/32,REJECT,no-resolve" % ip for ip in sorted({ip for ip, _, _ in pins_of(cfg)})]
        cfg["rules"].append("MATCH,WS-SELECTED")
    return _dump(cfg)


def read_config(text):
    if text is None:
        return None
    try:
        data = json.loads(_body(text))
    except ValueError:
        return None
    return data if type(data) is dict else None


def pins_of(cfg):
    """配置里的节点 → 钉死的 [(地址, 起始端口, 结束端口)]（TCP 和 UDP 都放）。"""
    out = set()
    if not cfg:
        return []
    hosts = cfg.get("hosts") or {}
    for proxy in cfg.get("proxies") or []:
        if type(proxy) is not dict:
            continue
        server = proxy.get("server")
        if type(server) is not str:
            continue
        ips = [server] if _DIGITS_AND_DOTS.fullmatch(server) else hosts.get(server) or []
        if type(ips) is str:
            ips = [ips]
        ranges = [(proxy.get("port"), proxy.get("port"))] if type(proxy.get("port")) is int else []
        ranges += port_ranges(proxy["ports"]) or [] if "ports" in proxy else []
        for ip in ips:
            if type(ip) is str and _public(ip):
                for low, high in ranges:
                    if type(low) is int and 1 <= low <= high <= 65535:
                        out.add((ip, low, high))
    return sorted(out, key=lambda item: (tuple(int(x) for x in item[0].split(".")), item[1], item[2]))


def host_rules(info, cfg):
    """服务器这边钉死表里 wsNNm 这一段：只连得到配置里节点的地址和端口；入口回给转发程序的包放行（源端口是入口端口）。"""
    lines = ["ip daddr 127.0.0.1 tcp sport %d ct state established accept" % info["mihomoPort"],
             "fib daddr type local goto deny"]
    for ip, low, high in pins_of(cfg):
        port = str(low) if low == high else "%d-%d" % (low, high)
        lines.append("ip daddr %s meta l4proto { tcp, udp } th dport %s accept" % (ip, port))
    return lines


# ---------------------------------------------------------------- 文件、单元、账号

_IPACCESS_SLOT = "# @IPACCESS@"


def _unit_path(info):
    return os.path.join(config.SYSTEMD_DIR, info["mihomoUnit"])


def unit_text(ctx, ws_id, rec, cfg):
    """这一套 Mihomo 的单元。能连哪里（IPAddressAllow）按配置里的节点地址填；末尾带上 Mihomo 的版本（换了版本，fw-compat
    重启正在跑的）。"""
    from . import render, resources
    template = render._load(ctx.template_dir, "wsNN-mihomo.service")
    text = render.render_text(template, ws_id, rec["port"], resources.cpus_of(rec), resources.memory_of(rec), user=rec["user"])
    if text.count(_IPACCESS_SLOT) != 1:
        _fail()
    ips = sorted({ip for ip, _low, _high in pins_of(cfg)}, key=lambda ip: tuple(int(x) for x in ip.split(".")))
    lines = ["IPAddressAllow=127.0.0.1" + "".join(" " + ip for ip in ips), "IPAddressDeny=any"]
    text = text.replace(_IPACCESS_SLOT, "\n".join(lines))
    version = (ctx.files.read_text(config.MIHOMO_VERSION_FILE) or "").strip().splitlines()
    if version:
        text += "# mihomo %s\n" % version[0][:120]
    return text


def listener_secret(ctx, info):
    """入口的口令：在转发程序的配置 wsNN.conf 里（password=）。"""
    text = ctx.files.read_text(info["egressConf"]) or ""
    for line in text.splitlines():
        if line.startswith("password="):
            return line[len("password="):] or None
    return None


def new_secret():
    return secrets.token_urlsafe(24)


def forwarder_conf(info, secret):
    """转发程序的配置：上游是这一套 Mihomo 的入口。"""
    return "\n".join([config.MANAGED_MARKER, "type=socks5", "host=127.0.0.1", "port=%d" % info["mihomoPort"],
                      "user=%s" % config.MIHOMO_LISTENER_USER, "password=%s" % secret]) + "\n"


def _user_mark(ws_id):
    return config.MIHOMO_USER_MARK % ws_id


def account_uid(ctx, ws_id, create=False):
    """这一套 Mihomo 专用的系统用户 wsNNm 的 uid。没有就建（create=True）或返回 None；同名的不是本系统建的就失败。"""
    from .provision import _passwd
    user = derive_for(ctx, ws_id)["mihomoUser"]
    entry = _passwd(ctx.runner, user)
    if entry is None:
        if not create:
            return None
        ctx.runner.run([config.BIN["useradd"], "--system", "--user-group", "--no-create-home", "--home-dir", config.EGRESS_USER_HOME,
                        "--shell", config.EGRESS_USER_SHELL, "--comment", _user_mark(ws_id), user], timeout=30)
        entry = _passwd(ctx.runner, user)
        if entry is None:
            _fail()
    if not (entry[4] == _user_mark(ws_id) and entry[5] == config.EGRESS_USER_HOME and entry[6] == config.EGRESS_USER_SHELL
            and entry[2].isdigit() and int(entry[2]) != 0):
        raise CtlError(errors.STEP_FAILED, STEP, "已有同名用户 %s 不是本系统建的，不接管" % user)
    return int(entry[2])


def delete_account(ctx, ws_id):
    from .provision import _passwd
    user = derive_for(ctx, ws_id)["mihomoUser"]
    try:
        entry = _passwd(ctx.runner, user)
    except CtlError:
        return
    if entry is None or entry[4] != _user_mark(ws_id):
        return
    ctx.runner.run([config.BIN["userdel"], user], timeout=30)


def host_entry(ctx, ws_id, rec, create=False):
    """钉死表里这一套 Mihomo 的那一段：(链名, uid, 规则)。账号还没有（create=False）返回 None。"""
    info = derive_for(ctx, ws_id)
    uid = account_uid(ctx, ws_id, create=create)
    if uid is None:
        return None
    try:
        cfg = read_config(_read(ctx.files, info["mihomoConf"]))
        # 来源、默认或授权已变化时，旧配置只能保留拒绝链。即使旧进程暂时停不掉也不允许再发包。
        if not _authorized(load_doc(ctx.files), rec, _now(ctx), cfg):
            cfg = None
        lines = host_rules(info, cfg)
    except (CtlError, OSError, TypeError, ValueError, AttributeError):
        # 文件损坏也保留该账号的拒绝链，不能因读取失败放开所有目的地。
        lines = host_rules(info, None)
    return (ws_id + config.MIHOMO_USER_SUFFIX, uid, lines)


def _check_size(text):
    if len(text.encode("utf-8")) > config.MIHOMO_MAX_CREDENTIAL_BYTES:
        raise ContentError("instance-size")
    if len(pins_of(read_config(text))) > config.MIHOMO_MAX_PINS:
        raise ContentError("instance-size")


def _check(ctx, ws_id, text):
    """只检查生成的配置。独立临时账号，没有网络，无权读取其他来源。"""
    if not ctx.files.is_executable_file(config.MIHOMO_BIN):
        return False
    try:
        _check_size(text)
    except ContentError:
        return False
    unit = "ws-mh-check-" + secrets.token_hex(8)
    check_dir = config.MIHOMO_DIR + "/check"
    path = "%s/%s.yaml" % (check_dir, unit)
    props = ["DynamicUser=yes", "NoNewPrivileges=yes", "ProtectSystem=strict", "ProtectHome=yes",
             "PrivateNetwork=yes", "PrivateTmp=yes", "PrivateDevices=yes", "CapabilityBoundingSet=",
             "RestrictNamespaces=yes", "RuntimeMaxSec=15", "MemoryMax=256M", "TasksMax=128",
             "RuntimeDirectory=" + unit, "RuntimeDirectoryMode=0700", "LoadCredential=config:" + path,
             "StandardError=null", "StandardOutput=null"]
    argv = ["/usr/bin/systemd-run", "--quiet", "--wait", "--collect", "--unit=" + unit]
    argv += ["--property=" + p for p in props]
    argv += [config.MIHOMO_BIN, "-t", "-d", "/run/" + unit, "-f", "/run/credentials/" + unit + ".service/config"]
    try:
        _ensure_dirs(ctx)
        ctx.files.ensure_dir(check_dir, 0o700)
        ctx.files.write_managed(path, text, 0o600)
    except (OSError, UnmanagedFile):
        return False
    try:
        return ctx.runner.run(argv, timeout=config.MIHOMO_TEST_TIMEOUT).returncode == 0
    finally:
        try:
            ctx.files.remove_managed(path)
        except (OSError, UnmanagedFile):
            pass


def _active(ctx, unit):
    return ctx.runner.run([config.BIN["systemctl"], "is-active", "--quiet", unit], timeout=15).returncode == 0


def apply(ctx, ws_id, rec=None, doc=None, restart=True, resolve=None):
    """按现在的记录和选择重写这一套 Mihomo 的配置和单元，钉死表跟着换；在跑就重启（restart=False 时不重启）。
    返回 {"id", "result": applied|pending|unchanged|failed, "effective", "reason"}。失败时终止旧的外联。"""
    from . import egress
    rec = rec or ctx.store.get(ws_id)
    info = derive_for(ctx, ws_id)
    out = {"id": ws_id, "result": "failed", "effective": None, "reason": None}
    try:
        doc = doc or load_doc(ctx.files)
        planned = plan(ctx, rec, doc, _now(ctx), resolve)
        out["effective"] = _ref_view(doc, planned["ref"])
        out["reason"] = planned["reason"]
        secret = listener_secret(ctx, info)
        if not secret:
            _fail("转发程序的配置不在")
        text = config_text(info, secret, planned)
        old = _read(ctx.files, info["mihomoConf"])
        cfg = read_config(text)
        unit = unit_text(ctx, ws_id, rec, cfg)
        changed_unit = ctx.files.read_text(_unit_path(info)) != unit
        if old == text and not changed_unit:
            out["result"] = "unchanged"
            if restart and rec["state"] == "running" and not _active(ctx, info["mihomoUnit"]):
                if ctx.runner.run([config.BIN["systemctl"], "daemon-reload"], timeout=60).returncode:
                    _fail()
                egress.install_host_rules(ctx)
                if ctx.runner.run([config.BIN["systemctl"], "start", info["mihomoUnit"]], timeout=60).returncode:
                    _fail()
                out["result"] = "applied"
                _record_resolved(ctx, ws_id, changed=True)
                _probe_after_change(ctx, info)
            return out
        if old != text and not _check(ctx, ws_id, text):
            _fail("出口配置未通过检查")
        account_uid(ctx, ws_id, create=True)
        # 先结束旧实例再发布配置。即使在写文件与重启之间意外中止，同地址同端口的旧授权也不会继续生效。
        was_active = _active(ctx, info["mihomoUnit"])
        if was_active and ctx.runner.run([config.BIN["systemctl"], "stop", info["mihomoUnit"]], timeout=60).returncode:
            _fail()
        _write(ctx, info["mihomoConf"], text)
        _write(ctx, _unit_path(info), unit, 0o600)
        if changed_unit and ctx.runner.run([config.BIN["systemctl"], "daemon-reload"], timeout=60).returncode:
            _fail()
        egress.install_host_rules(ctx)
        _record_resolved(ctx, ws_id, changed=True)
        if restart and (rec["state"] == "running" or was_active):
            res = ctx.runner.run([config.BIN["systemctl"], "restart", info["mihomoUnit"]], timeout=60)
            out["result"] = "applied" if res.returncode == 0 else "failed"
            if res.returncode == 0:
                _probe_after_change(ctx, info)
        else:
            out["result"] = "pending"
    except (CtlError, OSError):
        out["result"] = "failed"
    if out["result"] == "failed":
        # 换线或撤销失败时，不能让旧进程继续发包。保留上次通过校验的文件，启动前再核对授权。
        stop(ctx, info)
        out["effective"] = None
        out["reason"] = "not-applied"
    return out


def _authorized(doc, rec, now, cfg):
    """开机、重启与后台对账都从来源记录重新核对。拒绝配置不需要旧授权。"""
    if not cfg or rec.get("egressType") != config.EGRESS_MIHOMO or rec["state"] in ("destroyed", "destroying"):
        return False
    if cfg.get("x-workspace-target") == "REJECT" and not cfg.get("proxies") and cfg.get("rules") == ["MATCH,REJECT"]:
        return True
    ref, _ = effective_ref(doc, rec, now)
    return bool(ref and ref == cfg.get("x-workspace-ref") and ref["name"] == cfg.get("x-workspace-target")
                and doc["sources"][ref["source"]].get("revision") == cfg.get("x-workspace-revision"))


def verify_boot(ctx, ws_id):
    rec = ctx.store.get(ws_id) or {}
    cfg = read_config(_read(ctx.files, derive(ws_id)["mihomoConf"]))
    if not _authorized(load_doc(ctx.files), rec, _now(ctx), cfg):
        _fail("出口授权已失效，请重新应用出口")
    # 开机时还没有巡检。写完配置后、重写主机规则之前中断，不能沿用上一次的地址或 UID。
    from . import dns, egress
    with ctx.store.egress_lock():
        entries = egress._host_entries(ctx)
        extra = egress._mihomo_entries(ctx)
        if not any(e[0] == ws_id for e in entries) or not any(e[0] == ws_id + config.MIHOMO_USER_SUFFIX for e in extra):
            _fail("出口账号未就绪")
        expected, _ = egress.host_rules_text(entries, dns.file_servers(ctx.files), extra)
        if _read(ctx.files, config.EGRESS_HOST_RULES) != expected:
            _fail("出口规则尚未同步")
    return {"id": ws_id, "valid": True}


def _owns_listener(files, uid, port):
    """核对本机 TCP 入口的地址、端口、监听状态与账号。仅检查本地内核记录，不向未知端口发送认证信息。"""
    if type(uid) is not int or uid <= 0:
        return False
    address = "0100007F:%04X" % port  # /proc/net/tcp 的 127.0.0.1，目标平台 amd64
    for line in (files.read_text("/proc/net/tcp") or "").splitlines():
        fields = line.split()
        if len(fields) >= 10 and fields[1] == address and fields[3] == "0A":
            return fields[7] == str(uid)
    return False


def _wait_ready(ctx, root, port=None, uid=None, timeout=10):
    # 控制套接字可能早于 TCP 入口就绪。只等 /version 会使换线后的第一次探测和订阅 CONNECT 偶发失败。
    deadline = time.monotonic() + timeout
    while True:
        owner = ctx.files.dir_owner(root) if port is not None else None
        if ((port is None or ((uid is None or owner == uid) and _owns_listener(ctx.files, owner, port)))
                and controller_get(root + "/ctl.sock", "/version", timeout=0.5)):
            return True
        if time.monotonic() >= deadline:
            return False
        time.sleep(0.1)


def ready(ctx, ws_id):
    """ExecStartPost 先确认所属账号确实在监听，再让 systemd 报启动成功。连通性由转发程序另行检测。"""
    info = derive_for(ctx, ws_id)
    uid = account_uid(ctx, ws_id)
    if uid is None or not _wait_ready(ctx, info["mihomoRun"], info["mihomoPort"], uid):
        _fail("Mihomo 本机入口没有就绪，请检查组件与端口占用")
    return {"id": ws_id, "ready": True}


def _resolved_path():
    return config.MIHOMO_DIR + "/resolved.json"


def _record_resolved(ctx, ws_id, changed=False):
    try:
        with ctx.store.egress_lock():
            data = read_config(ctx.files.read_text(_resolved_path())) or {}
            now = _now(ctx)
            data[ws_id] = now
            if changed:
                data[ws_id + "-changed"] = now
            _write(ctx, _resolved_path(), _dump(data))
    except (CtlError, OSError):
        pass


def current_health(ctx, ws_id, health):
    """换线后转发程序仍在，不能沿用上个出口报的正常结果。"""
    data = read_config(ctx.files.read_text(_resolved_path())) or {}
    changed = data.get(ws_id + "-changed", 0)
    return bool(health and type(changed) is int and changed <= health["at"] <= _now(ctx) + 5)


def _probe_after_change(ctx, info):
    # 换线时清空上次的 DNS 缓存和历史，提前探测。转发程序没启动时会自行首测。
    if _active(ctx, info["egressUnit"]):
        ctx.runner.run([config.BIN["systemctl"], "kill", "--kill-who=main", "--signal=SIGUSR2", info["egressUnit"]], timeout=5)


def teardown(ctx, info):
    """不再用 Mihomo（改回直连、改成单套代理、拆除）：停单元，删配置和单元。专用用户由调用方决定什么时候删。"""
    systemctl = config.BIN["systemctl"]
    ctx.runner.run([systemctl, "stop", info["mihomoUnit"]], timeout=60)
    if ctx.files.is_regular_file(_unit_path(info)):
        ctx.runner.run([systemctl, "disable", info["mihomoUnit"]], timeout=30)
    try:
        ctx.files.remove_managed(info["mihomoConf"])
        ctx.files.remove_managed(_unit_path(info))
    except UnmanagedFile:
        raise CtlError(errors.STEP_FAILED, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖")
    except OSError:
        _fail()
    try:
        with ctx.store.egress_lock():
            data = read_config(ctx.files.read_text(_resolved_path()))
            if data and info["id"] in data:
                del data[info["id"]]
                data.pop(info["id"] + "-changed", None)
                _write(ctx, _resolved_path(), _dump(data))
    except (CtlError, OSError):
        pass


def start(ctx, ws_id):
    """start / setup：配置按现在的选择生成好，起这一套的 Mihomo，开机自启。失败抛 CtlError（调用方当降级）。"""
    info = derive_for(ctx, ws_id)
    account_uid(ctx, ws_id, create=True)
    result = apply(ctx, ws_id, restart=False)
    if result["result"] == "failed":
        _fail()
    systemctl = config.BIN["systemctl"]
    if ctx.runner.run([systemctl, "start", info["mihomoUnit"]], timeout=60).returncode != 0:
        _fail()
    ctx.runner.run([systemctl, "enable", info["mihomoUnit"]], timeout=30)


def stop(ctx, info):
    if ctx.runner.run([config.BIN["systemctl"], "stop", info["mihomoUnit"]], timeout=60).returncode:
        # 停服务失败也立即撤掉失效实例的目的地址。正常时由 apply 安装新规则。
        from . import egress
        try:
            egress.install_host_rules(ctx, force=True)
        except (CtlError, OSError):
            pass  # 巡检再试，调用方不能因此声称切换成功。


def refresh_unit(ctx, ws_id, rec):
    """fw-compat：单元换成现在的模板（升级换了模板或 Mihomo 版本）。返回变没变。配置不动（选择变了由 apply 管）。"""
    info = derive_for(ctx, ws_id)
    cfg = read_config(_read(ctx.files, info["mihomoConf"]))
    if cfg is None:
        return False
    return _write(ctx, _unit_path(info), unit_text(ctx, ws_id, rec, cfg), 0o600)


# ---------------------------------------------------------------- 给页面看的

def _ref_view(doc, ref):
    if not ref:
        return None
    src = doc["sources"].get(ref["source"])
    return {"source": ref["source"], "name": ref["name"], "sourceName": src["name"] if src else None}


def _source_view(ctx, doc, src, used_by):
    nodes = load_nodes(ctx.files, src)
    out = {"id": src["id"], "name": src["name"], "kind": src["kind"], "createdAt": src.get("createdAt"),
           "updatedAt": src.get("updatedAt"), "usedBy": used_by,
           "nodes": [{"name": p["name"], "type": p["type"], "server": p["server"], "port": p["port"]} for p in nodes["proxies"]],
           "groups": [{"name": g["name"], "type": g["type"], "members": list(g["proxies"])} for g in nodes["groups"]],
           "dropped": nodes.get("dropped", []), "notes": nodes.get("notes", []), "ignored": nodes.get("ignored", [])}
    if src["kind"] == "manual":
        proxy = src["proxy"]
        out["manual"] = {"type": proxy["type"], "server": proxy["server"], "port": proxy["port"],
                         "auth": proxy.get("username") is not None, "tls": bool(proxy.get("tls"))}
    elif src["kind"] == "subscription":
        parts = urllib.parse.urlsplit(src["url"])
        # 订阅链接里的路径、参数多半就是密钥：只给看是哪个网站
        out["subscription"] = {"via": _ref_view(doc, src.get("via")), "site": parts.hostname, "interval": src["interval"], "lastTry": src.get("lastTry"),
                               "lastOk": src.get("lastOk"), "lastError": src.get("lastError"), "info": src.get("info"),
                               "expired": expired(src, _now(ctx)), "revoked": bool(src.get("revoked"))}
    else:
        out["file"] = {"importedAt": src.get("importedAt")}
    out["withdrawn"] = src.get("withdrawn", [])
    return out


def _version(ctx):
    text = (ctx.files.read_text(config.MIHOMO_VERSION_FILE) or "").strip().split()
    return {"installed": ctx.files.is_executable_file(config.MIHOMO_BIN), "version": text[0] if text else None}


def _usage(ctx, doc):
    """每个来源被谁用着（默认出口算 "default"，单独指定的算编号）。"""
    used = {}
    default = doc.get("default")
    if default:
        used.setdefault(default["source"], []).append("default")
    for ws_id, rec in mihomo_records(ctx).items():
        if rec.get("egressMode") == "pinned" and rec.get("egressPick"):
            used.setdefault(rec["egressPick"]["source"], []).append(ws_id)
    for src in doc["sources"].values():
        if src.get("via"):
            used.setdefault(src["via"]["source"], []).append(src["id"])
    return used


def workspace_view(ctx, doc, ws_id, rec):
    ref, reason = effective_ref(doc, rec, _now(ctx))
    if ref is not None:
        nodes = load_nodes(ctx.files, doc["sources"][ref["source"]])
        if closure(nodes, ref["name"]) is None:
            ref, reason = None, "pick-missing"
    return {"id": ws_id, "state": rec["state"], "mode": rec.get("egressMode"), "pick": _ref_view(doc, rec.get("egressPick")),
            "effective": _ref_view(doc, ref), "reason": reason}


def list_all(ctx):
    doc = load_doc(ctx.files)
    used = _usage(ctx, doc)
    records = mihomo_records(ctx)
    others = [ws_id for ws_id, rec in sorted(ctx.store.records().items())
              if rec["state"] != "destroyed" and rec.get("egressType") != config.EGRESS_MIHOMO]
    component = _version(ctx)
    views = [workspace_view(ctx, doc, ws_id, rec) for ws_id, rec in records.items()]
    # 确认安装时只核对公开状态和随机来源版本。口令、订阅原文及检测时间均不参与。
    revisions = {s["id"]: s.get("revision") for s in doc["sources"].values()}
    return {
        "component": component,
        "installCheck": _fingerprint([component, revisions, _ref_view(doc, doc.get("default")), views, others]),
        "default": _ref_view(doc, doc.get("default")),
        "defaultWasSet": bool(doc.get("default") or doc.get("defaultWasSet")),
        "sources": [_source_view(ctx, doc, src, used.get(src["id"], []))
                    for src in sorted(doc["sources"].values(), key=lambda s: int(s["id"][1:]))],
        "workspaces": views,
        "notManaged": others,
    }


def controller_get(sock_path, path, timeout=2.0):
    """经这一套 Mihomo 的控制接口（本机 unix 套接字，只有 root 和它自己连得上）GET 一个地址 → JSON。不通返回 None。测试会换掉它。"""
    sock = None
    try:
        sock = socket.socket(socket.AF_UNIX, socket.SOCK_STREAM)
        sock.settimeout(timeout)
        sock.connect(sock_path)
        sock.sendall(("GET %s HTTP/1.0\r\nHost: mihomo\r\n\r\n" % path).encode("ascii"))
        chunks, size = [], 0
        while size < 262144:
            chunk = sock.recv(65536)
            if not chunk:
                break
            chunks.append(chunk)
            size += len(chunk)
    except (OSError, UnicodeError):
        return None
    finally:
        if sock is not None:
            sock.close()
    head, _, body = b"".join(chunks).partition(b"\r\n\r\n")
    if not head.startswith((b"HTTP/1.0 200", b"HTTP/1.1 200")):
        return None
    try:
        data = json.loads(body.decode("utf-8"))
    except (ValueError, UnicodeDecodeError):
        return None
    return data if type(data) is dict else None


def now_chain(info, target):
    """选的组现在实际用的节点：[组, 组里选中的, …, 节点]（最多 6 层）。读不到返回 None。"""
    chain, name = [], target
    sock_path = info["mihomoRun"] + "/ctl.sock"
    for _ in range(6):
        data = controller_get(sock_path, "/proxies/" + urllib.parse.quote(name, safe=""))
        if data is None or not valid_pick_name(data.get("name", name)):
            return None
        # 负载均衡按连接分配，没有全局唯一的实际节点。
        if data.get("type") in ("LoadBalance", "LoadBalancer") and not data.get("now"):
            return None
        chain.append(data.get("name", name))
        nxt = data.get("now")
        if type(nxt) is not str or not nxt or nxt in chain:
            return chain
        name = nxt
    return chain


def status(ctx, rec, info):
    """status 里 egress 的 Mihomo 部分：跟随方式、选的、实际用的（来源、名字）、用不了的原因、单元现场、组里现在选中的节点。"""
    try:
        doc = load_doc(ctx.files)
    except CtlError:
        return {"mode": rec.get("egressMode"), "pick": None, "effective": None, "reason": None, "unit": None, "now": None,
                "version": None}
    view = workspace_view(ctx, doc, info["id"], rec)
    from .egress import _show
    shown = _show(ctx, info["mihomoUnit"])
    active = shown.get("ActiveState") == "active" and shown.get("SubState") == "running"
    unit = {"active": shown.get("ActiveState") or "unknown", "sub": shown.get("SubState") or "unknown"}
    cfg = read_config(_read(ctx.files, info["mihomoConf"]))
    if not view["reason"] and not _authorized(doc, rec, _now(ctx), cfg):
        view.update(effective=None, reason="not-applied")
    elif not view["reason"] and cfg and cfg.get("x-workspace-reason"):
        view.update(effective=None, reason=cfg["x-workspace-reason"])
    chain = now_chain(info, view["effective"]["name"]) if active and view["effective"] else None
    return {"mode": view["mode"], "pick": view["pick"], "effective": view["effective"], "reason": view["reason"],
            "unit": unit, "now": chain, "version": _version(ctx)["version"]}


# ---------------------------------------------------------------- 命令：workspace-ctl mihomo <动作>（请求一行 JSON，走标准输入）

def _request(ctx, keys):
    text = ctx.read_request(config.MIHOMO_MAX_REQUEST_BYTES)
    if not isinstance(text, str) or not text.strip() or len(text.encode("utf-8", "replace")) > config.MIHOMO_MAX_REQUEST_BYTES:
        raise UsageError(_BAD)
    try:
        data = json.loads(text)
    except ValueError:
        raise UsageError(_BAD)
    if type(data) is not dict or not set(data) <= (set(keys) | ({"check"} if "dryRun" in keys else set())):
        raise UsageError(_BAD)
    if "check" in data and (type(data["check"]) is not str or not re.fullmatch(r"[a-f0-9]{64}", data["check"])):
        raise UsageError(_BAD)
    if "dryRun" in data and type(data["dryRun"]) is not bool:
        raise UsageError(_BAD)
    return data


def _clean_secret(value):
    if type(value) is not str or not value or any(ord(ch) < 32 or ord(ch) == 127 or 0xd800 <= ord(ch) <= 0xdfff for ch in value) or len(value.encode("utf-8")) > 255:
        raise UsageError(_BAD)
    return value


def _manual_spec(data, old=None):
    """手动添加的节点：SOCKS5 或 HTTP CONNECT，可选账号口令和 TLS。old 是编辑前的（没给的字段沿用，账号口令也沿用）。"""
    base = dict(old or {})
    for key in ("type", "server", "port", "tls"):
        if key in data:
            base[key] = data[key]
    if base.get("type") not in _MANUAL_TYPES or check_server(base.get("server")) is not None:
        raise UsageError(_BAD)
    if type(base.get("port")) is not int or not (1 <= base["port"] <= 65535):
        raise UsageError(_BAD)
    if "tls" in base and type(base["tls"]) is not bool:
        raise UsageError(_BAD)
    if data.get("auth") is False:
        base.pop("username", None)
        base.pop("password", None)
    elif "username" in data or "password" in data:
        base["username"], base["password"] = _clean_secret(data.get("username")), _clean_secret(data.get("password"))
        if ":" in base["username"]:
            raise UsageError(_BAD)
    return {key: base[key] for key in ("type", "server", "port", "username", "password", "tls") if key in base}


def _interval(value):
    if value is None:
        return _DEFAULT_INTERVAL_HOURS
    if type(value) is not int or not (0 <= value <= _MAX_INTERVAL_HOURS):
        raise UsageError(_BAD)
    return value


def _preview(nodes):
    return {"nodes": [{"name": p["name"], "type": p["type"], "server": p["server"], "port": p["port"]} for p in nodes["proxies"]],
            "groups": [{"name": g["name"], "type": g["type"], "members": list(g["proxies"])} for g in nodes["groups"]],
            "dropped": nodes.get("dropped", []), "notes": nodes.get("notes", []), "ignored": nodes.get("ignored", [])}


def _fingerprint(item):
    return hashlib.sha256(json.dumps(item, sort_keys=True, ensure_ascii=False).encode("utf-8")).hexdigest()


def diff(old, new):
    """来源的节点、组前后比较：新增、变了、去掉的名字。"""
    def index(nodes):
        out = {}
        for p in nodes["proxies"]:
            out[p["name"]] = _fingerprint(p)
        for g in nodes["groups"]:
            out[g["name"]] = _fingerprint(g)
        return out
    a, b = index(old), index(new)
    return {"added": sorted(set(b) - set(a)), "removed": sorted(set(a) - set(b)),
            "changed": sorted(name for name in set(a) & set(b) if a[name] != b[name])}


def _affected(ctx, doc, source_id):
    """用着这个来源的套（跟随默认、默认在这个来源里的；单独指定在这个来源里的）。"""
    default = doc.get("default")
    out = []
    for ws_id, rec in mihomo_records(ctx).items():
        mode = rec.get("egressMode")
        if mode == "follow" and default and default["source"] == source_id:
            out.append(ws_id)
        elif mode == "pinned" and rec.get("egressPick") and rec["egressPick"]["source"] == source_id:
            out.append(ws_id)
    return out


def _withdraw(ctx, doc, src, changes):
    # 消失后重名出现的节点不是原授权。固定的套改为阻断，默认仍记着原名，需管理员重新选择。
    removed = set(changes["removed"])
    default = doc.get("default")
    if default and default["source"] == src["id"] and default["name"] in removed:
        src["withdrawn"] = [default["name"]]
    for other in doc["sources"].values():
        via = other.get("via")
        if via and via["source"] == src["id"] and via["name"] in removed:
            other["viaWithdrawn"] = True
            other["lastError"] = "via"


def _commit_refs(ctx, source_id, affected, rename=None, removed=()):
    if not rename and removed is not None and not removed:
        return
    try:
        ctx.store.update_mihomo_refs(source_id, rename, removed)
    except (OSError, CtlError):
        # 来源已经发布，但状态目录写入失败。旧配置的版本已经失效，不能等待下一轮巡检。
        for ws_id in affected:
            _stop_if_unauthorized(ctx, ws_id)
        _fail("来源已更新，未能写入单区选择。请检查状态目录并重新选择")


def _block_stale_picks(ctx, source_id, added):
    """持来源锁调用。新出现的名字不应有旧的单区授权。
    上次可能在发布目录后、写状态文件前中断。先阻断这些残留引用，再允许同名成员进入目录。
    """
    if not added:
        return
    names = set(added)
    stale = []
    for ws_id, rec in mihomo_records(ctx).items():
        pick = rec.get("egressPick")
        if rec.get("egressMode") == "pinned" and pick and pick["source"] == source_id and pick["name"] in names:
            stale.append(ws_id)
    if stale:
        try:
            ctx.store.update_mihomo_refs(source_id, removed=names)
        except (OSError, CtlError):
            for ws_id in stale:
                _stop_if_unauthorized(ctx, ws_id)
            _fail("上次移除的出口仍有单区引用，请检查状态目录后重试")


def _stop_if_unauthorized(ctx, ws_id):
    """编号正在执行其他操作时，旧授权也必须立即失效。"""
    info = derive(ws_id)
    try:
        verify_boot(ctx, ws_id)
    except (CtlError, OSError):
        stop(ctx, info)


def _apply_many(ctx, ids, doc=None):
    results = []
    for ws_id in ids:
        try:
            with ctx.store.id_lock(ws_id):
                # 离开来源锁之后默认值或绑定可能已改变，只用锁内重新读出的当前选择。
                rec = ctx.store.get(ws_id)
                if rec and rec.get("egressType") == config.EGRESS_MIHOMO and rec["state"] != "destroyed":
                    results.append(apply(ctx, ws_id, rec=rec))
        except (CtlError, OSError):
            _stop_if_unauthorized(ctx, ws_id)
            results.append({"id": ws_id, "result": "failed", "effective": None, "reason": "not-applied", "busy": True})
    return results


def _discard_nodes(ctx, src):
    try:
        ctx.files.remove_managed(_nodes_path(src))
    except (OSError, UnmanagedFile):
        pass


def _save_source(ctx, doc, src, nodes=None, before=None):
    if nodes is not None:
        total = sum(other.get("viewBytes", 0) for key, other in doc["sources"].items() if key != src["id"])
        src["viewBytes"] = len(_dump(_preview(nodes)).encode("utf-8"))
        if src["viewBytes"] > config.MIHOMO_MAX_PREVIEW_BYTES or src["viewBytes"] + total > config.MIHOMO_MAX_CATALOG_BYTES:
            _content_error("expanded")
    if nodes is not None and src["kind"] != "manual":
        try:
            _ensure_dirs(ctx)
        except OSError:
            _fail()
        src["nodesKey"] = secrets.token_hex(12)
        _write(ctx, _nodes_path(src), _dump(nodes))
    doc["sources"][src["id"]] = src
    try:
        save_doc(ctx, doc)
    except (CtlError, OSError):
        if nodes is not None and src["kind"] != "manual":
            _discard_nodes(ctx, src)
        raise
    if before and before.get("nodesKey") != src.get("nodesKey"):
        _discard_nodes(ctx, before)


def _preflight(ctx, nodes, names):
    """确认当前会用到的选择能由已安装的版本加载。检查语法不需要查 DNS 或访问外网。"""
    for name in sorted(set(names)):
        selected = closure(nodes, name)
        if selected is None:
            continue  # 移除后改为阻断
        proxies, groups = selected
        if len(proxies) > config.MIHOMO_MAX_INSTANCE_PROXIES:
            raise ContentError("too-many")
        sample = {"proxies": proxies, "groups": groups, "target": name, "hosts": {}}
        unit = {"mihomoRun": "/run/ws-mh-check", "mihomoPort": config.MIHOMO_PORT_BASE + 1}
        text = config_text(unit, new_secret(), sample)
        _check_size(text)
        if not _check(ctx, "check", text):
            raise ContentError("invalid-config")


def _targets(ctx, doc, source_id):
    refs = [doc.get("default")]
    refs += [r.get("egressPick") for r in mihomo_records(ctx).values()]
    refs += [s.get("via") for s in doc["sources"].values()]
    return sorted({r["name"] for r in refs if r and r["source"] == source_id})


def _content_error(kind):
    raise CtlError(errors.PRECONDITION, STEP, FETCH_ERRORS.get(kind, "这一步失败"))


def _load_source_content(ctx, data):
    """订阅（现在去拉）或文件内容 → (节点, 订阅的用量信息)。"""
    try:
        if "url" in data:
            text, headers = _subscription(ctx, data)
            return parse_content(text), userinfo(headers.get("subscription-userinfo"))
        return parse_content(data["content"]), None
    except ContentError as e:
        _content_error(e.kind)


def _confirm(data, preview, scope=None):
    """不对口令或原始输入取摘要。核对的是管理员实际看到的选项和影响范围。"""
    digest = _fingerprint([preview, scope])
    if data.pop("check", digest) != digest:
        raise CtlError(errors.PRECONDITION, STEP, "选项或影响范围已变化，请重新预览")
    return dict(preview, check=digest)


def add(cmd, ctx):
    data = _request(ctx, ("kind", "name", "type", "server", "port", "username", "password", "tls", "url", "interval",
                          "content", "dryRun", "via"))
    check = data.pop("check", None)
    kind, name = data.get("kind"), data.get("name")
    if kind not in _SOURCE_KINDS or not valid_pick_name(name) or name.upper() in RESERVED:
        raise UsageError(_BAD)
    now = _now(ctx)
    src = {"name": name, "kind": kind, "createdAt": now, "updatedAt": now, "revision": secrets.token_hex(12)}
    info = None
    if kind == "manual":
        if any(key in data for key in ("url", "interval", "content", "via")):
            raise UsageError(_BAD)
        src["proxy"] = _manual_spec(data)
        nodes = {"proxies": [manual_proxy(src)], "groups": [], "dropped": [], "notes": [], "ignored": []}
    elif kind == "subscription":
        if set(data) - {"kind", "name", "url", "interval", "dryRun", "via"}:
            raise UsageError(_BAD)
        src["url"], src["interval"] = check_url(data.get("url")), _interval(data.get("interval"))
        src["via"] = _check_ref(ctx, load_doc(ctx.files), data["via"]) if data.get("via") is not None else None
        nodes, info = _load_source_content(ctx, src)
        src.update({"lastTry": now, "lastOk": now, "lastError": None, "info": info})
    else:
        if set(data) - {"kind", "name", "content", "dryRun"} or type(data.get("content")) is not str:
            raise UsageError(_BAD)
        nodes, _ = _load_source_content(ctx, {"content": data["content"]})
        src["importedAt"] = now
    preview = _preview(nodes)
    checked = _confirm({"check": check} if check else {}, {"preview": preview}, [kind, name, src.get("via"), src.get("interval")])
    if data.get("dryRun"):
        if any(other["name"] == name for other in load_doc(ctx.files)["sources"].values()):
            raise CtlError(errors.PRECONDITION, STEP, "已经有同名的来源")
        return checked
    with ctx.store.mihomo_lock():
        doc = load_doc(ctx.files)
        if len(doc["sources"]) >= config.MIHOMO_MAX_SOURCES:
            raise CtlError(errors.PRECONDITION, STEP, "来源最多 %d 个" % config.MIHOMO_MAX_SOURCES)
        if any(other["name"] == name for other in doc["sources"].values()):
            raise CtlError(errors.PRECONDITION, STEP, "已经有同名的来源")
        doc["seq"] += 1
        src["id"] = "s%d" % doc["seq"]
        _save_source(ctx, doc, src, nodes)
    return {"source": _source_view(ctx, doc, src, []), "preview": preview}


def _get_source(doc, data):
    src = doc["sources"].get(data.get("id")) if type(data.get("id")) is str else None
    if src is None:
        raise CtlError(errors.NOT_FOUND, STEP, "来源不存在")
    return src


def _rename_refs(ctx, doc, source_id, old_name, new_name):
    """手动添加的来源改了名字：它那一个节点的名字跟着变，默认出口和单独指定的引用跟着改。"""
    default = doc.get("default")
    if default and default["source"] == source_id and default["name"] == old_name:
        default["name"] = new_name
    for src in doc["sources"].values():
        if src.get("via") == {"source": source_id, "name": old_name}:
            src["via"]["name"] = new_name


def update(cmd, ctx):
    """改名、改订阅链接或更新周期、重新导入 Clash 文件、改手动节点（账号口令不给就沿用，auth=false 去掉）。
    dryRun 只返回前后变化和受影响的套；不是 dryRun 就保存，受影响的套马上换上。"""
    data = _request(ctx, ("id", "name", "type", "server", "port", "username", "password", "auth", "tls", "url", "interval",
                          "content", "dryRun", "via"))
    if "auth" in data and data["auth"] is not False:
        raise UsageError(_BAD)
    doc = load_doc(ctx.files)
    src = dict(_get_source(doc, data))
    before = dict(src)
    old_nodes = load_nodes(ctx.files, src)
    new_name = data.get("name", src["name"])
    if not valid_pick_name(new_name) or new_name.upper() in RESERVED:
        raise UsageError(_BAD)
    allowed = {"manual": {"type", "server", "port", "username", "password", "auth", "tls"},
               "subscription": {"url", "interval", "via"}, "file": {"content"}}[src["kind"]] | {"id", "name", "dryRun"}
    if set(data) - allowed - {"check"}:
        raise UsageError(_BAD)
    now = _now(ctx)
    new_nodes = None
    if src["kind"] == "manual":
        src["proxy"] = _manual_spec(data, src["proxy"])
        src["name"] = new_name
        new_nodes = load_nodes(ctx.files, src)
    elif src["kind"] == "subscription":
        if "via" in data:
            src["via"] = _check_ref(ctx, doc, data["via"]) if data["via"] is not None else None
            src.pop("viaWithdrawn", None)
            if src.get("lastError") == "via":
                src["lastError"] = None
            if src["via"] and src["via"]["source"] == src["id"]:
                raise UsageError(_BAD)
        if "interval" in data:
            src["interval"] = _interval(data["interval"])
        if "url" in data:
            src["url"] = check_url(data["url"])
            src.pop("revoked", None)
            new_nodes, info = _load_source_content(ctx, src)
            src.update({"lastTry": now, "lastOk": now, "lastError": None, "info": info})
    elif "content" in data:
        if type(data["content"]) is not str:
            raise UsageError(_BAD)
        new_nodes, _ = _load_source_content(ctx, {"content": data["content"]})
        src["importedAt"] = now
    src["name"] = new_name
    changes = diff(old_nodes, new_nodes) if new_nodes is not None else {"added": [], "removed": [], "changed": []}
    affected = _affected(ctx, doc, src["id"])
    if any(o["name"] == new_name and o["id"] != src["id"] for o in doc["sources"].values()):
        raise CtlError(errors.PRECONDITION, STEP, "已经有同名的来源")
    targets = _targets(ctx, doc, src["id"])
    if new_nodes is not None and targets:
        try:
            _preflight(ctx, new_nodes, [new_name] if src["kind"] == "manual" else targets)
        except ContentError as exc:
            _content_error(exc.kind)
    checked = _confirm(data, {"diff": changes, "affected": affected, "preview": _preview(new_nodes) if new_nodes is not None else None},
                       [src["id"], before.get("revision"), new_name, targets, src.get("via"), src.get("interval")])
    if data.get("dryRun"):
        return checked
    with ctx.store.mihomo_lock():
        doc = load_doc(ctx.files)
        current = _get_source(doc, data)
        if current != before or targets != _targets(ctx, doc, src["id"]) or affected != _affected(ctx, doc, src["id"]):
            raise CtlError(errors.PRECONDITION, STEP, "来源已变，请重新预览")
        if new_name != current["name"] and any(o["name"] == new_name for o in doc["sources"].values() if o["id"] != src["id"]):
            raise CtlError(errors.PRECONDITION, STEP, "已经有同名的来源")
        rename = None
        if src["kind"] == "manual" and new_name != current["name"]:
            rename = (current["name"], new_name)
            _rename_refs(ctx, doc, src["id"], *rename)
        if new_nodes is not None and src["kind"] != "manual":
            _withdraw(ctx, doc, src, changes)
        if new_nodes is not None and any(changes.values()):
            src["revision"] = secrets.token_hex(12)
        src["updatedAt"] = now
        _block_stale_picks(ctx, src["id"], changes["added"])
        _save_source(ctx, doc, src, new_nodes, before)
        _commit_refs(ctx, src["id"], affected, rename, changes["removed"])
    return {"diff": changes, "affected": affected, "results": _apply_many(ctx, affected, doc),
            "source": _source_view(ctx, doc, src, _usage(ctx, doc).get(src["id"], []))}


def refresh_source(ctx, source_id, fetch=None, request=None):
    """手动刷新先核对变化。自动刷新同样在写入前验证，失败保留上一份内容。撤权立即生效。"""
    doc = load_doc(ctx.files)
    src = doc["sources"].get(source_id) if type(source_id) is str else None
    if src is None or src["kind"] != "subscription":
        raise CtlError(errors.NOT_FOUND, STEP, "订阅不存在")
    now = _now(ctx)
    before = dict(src)
    targets = _targets(ctx, doc, source_id)
    previous_ids = _affected(ctx, doc, source_id)
    old_nodes = load_nodes(ctx.files, src)
    try:
        text, headers = fetch(src["url"]) if fetch else _subscription(ctx, src)
        nodes = parse_content(text)
        changes = diff(old_nodes, nodes)
        if any(changes.values()):
            _preflight(ctx, nodes, targets)
        error, info = None, userinfo(headers.get("subscription-userinfo"))
    except ContentError as e:
        nodes, error, info = None, e.kind, None
    if nodes is not None and request:
        checked = _confirm(request, {"id": source_id, "ok": True, "diff": changes, "affected": previous_ids,
                                     "preview": _preview(nodes)}, [before.get("revision"), targets, (info or {}).get("expire")])
        if request.get("dryRun"):
            return checked
    with ctx.store.mihomo_lock():
        doc = load_doc(ctx.files)
        src = doc["sources"].get(source_id)
        if not src:
            raise CtlError(errors.NOT_FOUND, STEP, "订阅不存在")
        if src != before or targets != _targets(ctx, doc, source_id) or previous_ids != _affected(ctx, doc, source_id):
            raise CtlError(errors.PRECONDITION, STEP, "来源已变，请重新刷新")
        src["lastTry"] = now
        src["lastError"] = error
        if error == "revoked":
            src["revoked"] = True
        if nodes is not None:
            _withdraw(ctx, doc, src, changes)
            if any(changes.values()):
                src["revision"] = secrets.token_hex(12)
            src["lastOk"] = now
            # 缺少用量头时不能忘掉明确的到期时间。已经失效的授权需管理员重新填写。
            if (src.get("info") or {}).get("expire") and (expired(src, now) or not (info or {}).get("expire")):
                info = {**(info or {}), "expire": src["info"]["expire"]}
            src["info"] = info
            _block_stale_picks(ctx, source_id, changes["added"])
        _save_source(ctx, doc, src, nodes if nodes != old_nodes else None, before)
        if nodes is not None:
            _commit_refs(ctx, source_id, previous_ids, removed=changes["removed"])
    if nodes is None:
        affected = previous_ids if src.get("revoked") or expired(src, now) else []
        return {"id": source_id, "ok": False, "error": error, "message": FETCH_ERRORS.get(error),
                "affected": affected, "results": _apply_many(ctx, affected, doc)}
    affected = sorted(set(previous_ids) | set(_affected(ctx, doc, source_id)))
    results = _apply_many(ctx, affected, doc) if any(changes.values()) or expired(src, now) or expired(before, now) else []
    return {"id": source_id, "ok": True, "diff": changes, "affected": affected, "results": results}


def refresh(cmd, ctx):
    data = _request(ctx, ("id", "dryRun"))
    return refresh_source(ctx, data.get("id"), request=data)


def remove(cmd, ctx):
    """删一个来源。有人用着（默认出口、单独指定）时不删，列出谁在用；block=true 时照删，用着的套改成停用（断网）、
    默认出口清掉（跟随的套断网）。"""
    data = _request(ctx, ("id", "block", "dryRun"))
    if "block" in data and type(data["block"]) is not bool:
        raise UsageError(_BAD)
    with ctx.store.mihomo_lock():
        doc = load_doc(ctx.files)
        src = _get_source(doc, data)
        refs = _usage(ctx, doc).get(src["id"], [])
        affected = _affected(ctx, doc, src["id"])
        checked = _confirm(data, {"removed": False, "refs": refs, "affected": affected}, [src["id"], src.get("revision"), src["name"]])
        if data.get("dryRun") or (refs and not data.get("block")):
            return checked
        if doc.get("default") and doc["default"]["source"] == src["id"]:
            doc["defaultWasSet"] = True
            doc["default"] = None
        for other in doc["sources"].values():
            if (other.get("via") or {}).get("source") == src["id"]:
                other["viaWithdrawn"] = True
                other["lastError"] = "via"
        del doc["sources"][src["id"]]
        save_doc(ctx, doc)
        _commit_refs(ctx, src["id"], affected, removed=None)
        _discard_nodes(ctx, src)
    return {"removed": True, "refs": refs, "affected": affected, "results": _apply_many(ctx, affected, doc)}


def _check_ref(ctx, doc, ref):
    if not valid_pick(ref):
        raise UsageError(_BAD)
    src = doc["sources"].get(ref["source"])
    if src is None:
        raise CtlError(errors.NOT_FOUND, STEP, "来源不存在")
    if src.get("revoked") or expired(src, _now(ctx)):
        raise CtlError(errors.PRECONDITION, STEP, "订阅已到期或被撤权，请先更新来源")
    if closure(load_nodes(ctx.files, src), ref["name"]) is None:
        raise CtlError(errors.NOT_FOUND, STEP, "来源里没有这个节点或代理组")
    return {"source": ref["source"], "name": ref["name"]}


def set_default(cmd, ctx):
    """设（或清掉，clear=true）服务器默认出口。dryRun 列出跟随的、单独指定的、停用的、没纳管的套和哪些正在跑；
    不是 dryRun 就保存，跟随的套逐套换上，各报各的结果。清掉默认出口，跟随的套断网（不回直连）。"""
    data = _request(ctx, ("source", "name", "clear", "dryRun"))
    clear = data.get("clear")
    if (clear is not None and clear is not True) or (clear and ("source" in data or "name" in data)):
        raise UsageError(_BAD)
    doc = load_doc(ctx.files)
    new = None if clear else _check_ref(ctx, doc, {"source": data.get("source"), "name": data.get("name")})
    records = mihomo_records(ctx)
    systemctl = config.BIN["systemctl"]

    def row(ws_id, rec):
        info = derive_for(ctx, ws_id)
        running = rec["state"] == "running" and ctx.runner.run([systemctl, "is-active", "--quiet", info["mihomoUnit"]],
                                                               timeout=15).returncode == 0
        return {"id": ws_id, "state": rec["state"], "running": running}

    followers = [row(ws_id, rec) for ws_id, rec in records.items() if rec.get("egressMode") == "follow"]
    preview = {
        "old": _ref_view(doc, doc.get("default")),
        "new": _ref_view(doc, new),
        "followers": followers,
        "pinned": [{"id": ws_id, "pick": _ref_view(doc, rec.get("egressPick"))} for ws_id, rec in records.items()
                   if rec.get("egressMode") == "pinned"],
        "blocked": [ws_id for ws_id, rec in records.items() if rec.get("egressMode") == "blocked"],
        "notManaged": [ws_id for ws_id, rec in sorted(ctx.store.records().items())
                       if rec["state"] != "destroyed" and rec.get("egressType") != config.EGRESS_MIHOMO],
    }
    if new:
        source = doc["sources"][new["source"]]
        try:
            _preflight(ctx, load_nodes(ctx.files, source), [new["name"]])
        except ContentError as exc:
            _content_error(exc.kind)
    preview = _confirm(data, preview, source.get("revision") if new else None)
    if data.get("dryRun"):
        return preview
    with ctx.store.mihomo_lock():
        previous = doc
        doc = load_doc(ctx.files)
        if previous != doc or records != mihomo_records(ctx):
            raise CtlError(errors.PRECONDITION, STEP, "出口状态已改变，请重新预览")
        if new is not None:
            new = _check_ref(ctx, doc, new)
        for src in doc["sources"].values():
            src.pop("withdrawn", None)
        if doc.get("default") or new:
            doc["defaultWasSet"] = True
        doc["default"] = new
        save_doc(ctx, doc)
    preview["results"] = _apply_many(ctx, [item["id"] for item in followers], doc)
    return preview


# 独立测试和订阅更新不借用某一套正在使用的实例。不改默认选择，不打开外部控制端口。
@contextmanager
def _temporary(ctx, ref, for_fetch=False):
    if not ctx.files.is_executable_file(config.MIHOMO_BIN):
        raise CtlError(errors.PRECONDITION, STEP, "尚未安装 Mihomo")
    doc = load_doc(ctx.files)
    ref = _check_ref(ctx, doc, ref)
    planned = plan(ctx, {"egressMode": "pinned", "egressPick": ref}, doc, _now(ctx))
    if planned["reason"]:
        raise ContentError(planned["reason"])
    unit = "ws-mh-" + secrets.token_hex(8)
    root = "/run/" + unit
    path = config.MIHOMO_DIR + "/check/" + unit + ".yaml"
    secret = new_secret()
    port = 20000 + secrets.randbelow(12000)
    cfg = read_config(config_text({"mihomoRun": root, "mihomoPort": port}, secret, planned))
    if not for_fetch:
        cfg.pop("listeners")
    else:
        cfg["listeners"][0]["type"] = "http"
    ips = sorted({ip for ip, _, _ in pins_of(cfg)})
    if not ips:
        raise ContentError("unresolved")
    # 按需启动，动态用户，凭据目录只读。即使管理进程中止也会自动退出。
    props = ["DynamicUser=yes", "NoNewPrivileges=yes", "ProtectSystem=strict", "ProtectHome=yes",
             "PrivateTmp=yes", "PrivateDevices=yes", "CapabilityBoundingSet=", "RestrictNamespaces=yes",
             "RuntimeMaxSec=100", "MemoryMax=256M", "TasksMax=256", "UMask=0077", "TimeoutStopSec=3",
             "RuntimeDirectory=" + unit, "RuntimeDirectoryMode=0700", "LoadCredential=config:" + path,
             "RestrictAddressFamilies=AF_INET AF_UNIX", "StandardError=null", "StandardOutput=null",
             "IPAddressDeny=any", "IPAddressAllow=" + " ".join(ips + (["127.0.0.1"] if for_fetch else []))]
    argv = ["/usr/bin/systemd-run", "--quiet", "--collect", "--unit=" + unit]
    argv += ["--property=" + p for p in props]
    argv += [config.MIHOMO_BIN, "-d", root, "-f", "/run/credentials/" + unit + ".service/config"]
    ctx.files.ensure_dir(config.MIHOMO_DIR + "/check", 0o700)
    text = _dump(cfg)
    _check_size(text)
    _write(ctx, path, text)
    try:
        if ctx.runner.run(argv, timeout=6).returncode:
            raise ContentError("start")
        if not _wait_ready(ctx, root, port if for_fetch else None):
            raise ContentError("start")
        yield {"mihomoRun": root, "port": port, "secret": secret}
    finally:
        ctx.runner.run([config.BIN["systemctl"], "stop", unit + ".service"], timeout=5)
        ctx.files.remove_managed(path)


def probe(ctx):
    """管理员单独测线路。结果只代表一次通过该节点的 HTTPS 请求，不能代替工作区内的验证。"""
    ref = _request(ctx, ("source", "name"))
    try:
        with _temporary(ctx, ref) as temp:
            path = "/proxies/" + urllib.parse.quote(ref["name"], safe="")
            path += "/delay?timeout=8000&url=" + urllib.parse.quote("https://1.1.1.1/cdn-cgi/trace", safe="")
            data = controller_get(temp["mihomoRun"] + "/ctl.sock", path, timeout=10)
            delay = (data or {}).get("delay")
            if type(delay) is int and 0 <= delay <= 12000:
                return {"ok": True, "delay": delay, "now": now_chain(temp, ref["name"])}
            return {"ok": False, "error": "connect"}
    except ContentError as exc:
        return {"ok": False, "error": exc.kind}


def _subscription(ctx, src):
    if src.get("viaWithdrawn"):
        raise ContentError("via")
    via = src.get("via")
    if via is None:
        return fetch_url(src["url"])
    try:
        with _temporary(ctx, via, for_fetch=True) as temp:
            return fetch_url(src["url"], via=temp)
    except CtlError:
        raise ContentError("via")


def _dial(ip, port, timeout, via):
    if via is None:
        return socket.create_connection((ip, port), timeout)
    # 始终请求事先确认过的公网 IP。转发只使用 CONNECT，订阅要求 HTTPS，由本机验证证书。
    conn = http.client.HTTPConnection("127.0.0.1", via["port"], timeout=timeout)
    auth = base64.b64encode((config.MIHOMO_LISTENER_USER + ":" + via["secret"]).encode()).decode()
    conn.set_tunnel(ip, port, {"Proxy-Authorization": "Basic " + auth})
    conn.connect()
    sock, conn.sock = conn.sock, None
    return sock


def run(cmd, ctx):
    action = cmd.option
    if action == "list":
        return list_all(ctx)
    if action == "verify":
        return verify_boot(ctx, cmd.ws_id)
    if action == "reconcile":
        return tick(ctx)
    if action == "ready":
        return ready(ctx, cmd.ws_id)
    if action == "test":
        return probe(ctx)
    handler = {"add": add, "update": update, "refresh": refresh, "remove": remove, "default": set_default}.get(action)
    if handler is None:
        raise UsageError(_BAD)
    return handler(cmd, ctx)


# ---------------------------------------------------------------- mihomo reconcile：到点刷新订阅、重新解析节点的域名

def tick(ctx):
    """先检查授权和运行状态，再重新解析到期的地址，最后至多刷新一个订阅。
    本地断开撤权连接不需要等待 DNS 或订阅网络。没有来源记录时也不能继续使用旧的节点。"""
    out = {"refreshed": None, "reapplied": []}
    records = mihomo_records(ctx)
    try:
        doc = load_doc(ctx.files)
    except (CtlError, OSError):
        for ws_id in records:
            stop(ctx, derive(ws_id))
        return out
    now = _now(ctx)
    resolved = read_config(ctx.files.read_text(_resolved_path())) or {}
    todo = []
    for ws_id, rec in records.items():
        if rec["state"] == "destroying":
            continue
        info = derive(ws_id)
        last = resolved.get(ws_id) if type(resolved.get(ws_id)) is int else 0
        try:
            cfg = read_config(_read(ctx.files, info["mihomoConf"]))
        except CtlError:
            stop(ctx, info)
            continue
        valid = _authorized(doc, rec, now, cfg)
        if not valid:
            # 重新读授权，避免和刚刚完成的换线交错。
            _stop_if_unauthorized(ctx, ws_id)
        ref, _ = effective_ref(doc, rec, now)
        retry = bool(ref and cfg and cfg.get("x-workspace-target") == "REJECT")
        inactive = rec["state"] == "running" and not _active(ctx, info["mihomoUnit"])
        if not valid or retry or inactive or not 0 <= now - last < config.MIHOMO_RESOLVE_EVERY:
            todo.append((not valid, inactive, ws_id))
    for _, _, ws_id in sorted(todo, reverse=True):
        try:
            with ctx.store.id_lock(ws_id):
                current = ctx.store.get(ws_id)
                if not current or current.get("egressType") != config.EGRESS_MIHOMO or current["state"] in ("destroying", "destroyed"):
                    continue
                result = apply(ctx, ws_id, rec=current)
        except (CtlError, OSError):
            _stop_if_unauthorized(ctx, ws_id)
            continue
        if result["result"] == "unchanged":
            _record_resolved(ctx, ws_id)
        else:
            out["reapplied"].append(ws_id)
    due = [src for src in doc["sources"].values() if src["kind"] == "subscription" and src["interval"] > 0
           and now - (src.get("lastTry") or 0) >= src["interval"] * 3600]
    if due:
        src = min(due, key=lambda s: s.get("lastTry") or 0)
        try:
            result = refresh_source(ctx, src["id"])
            out["refreshed"] = {"id": src["id"], "ok": result["ok"]}
            out["reapplied"] += [r["id"] for r in result.get("results", []) if r["id"] not in out["reapplied"]]
        except (CtlError, OSError):
            pass
    return out
