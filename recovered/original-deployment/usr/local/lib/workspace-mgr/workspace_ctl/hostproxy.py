"""服务器上的全局代理设置会不会漏进隔离区（host-status 的 hostProxy，只读）。

隔离区和服务器共用 /etc，所以 /etc/profile.d/*.sh、/etc/environment 等处 export 的 http_proxy 等变量，隔离区里的登录 shell
（Orca 终端读 /etc/profile）也会读到。隔离区有自己的网络命名空间，里面的 127.0.0.1 不是服务器；wsiso 也不让隔离区连
服务器本机和内网。所以指向服务器本机（127.0.0.1:1081 之类）或内网的代理，在隔离区里一定连不上，curl、npm、git 只会报
「Failed to connect to 127.0.0.1 port 1081」（2026-12-03 korea-ser5）。

隔离区这一头由 templates/ws-noproxy.sh（装成 /etc/profile.d/zz-workspace-mgr-noproxy.sh）在隔离区里把这样的变量去掉；
这里只负责告诉管理员服务器上有这样的设置、写在哪个文件里。指向公网地址或主机名的代理不报：隔离区可能连得上。
"""

import ipaddress
import re

from . import config

PROXY_VARS = ("http_proxy", "https_proxy", "ftp_proxy", "all_proxy", "rsync_proxy")
_ASSIGN = re.compile(
    r"^\s*(?:export\s+)?(%s)\s*=\s*(\S+)" % "|".join(PROXY_VARS), re.IGNORECASE | re.ASCII)
_SAFE_PATH = re.compile(r"/[A-Za-z0-9._/-]{1,200}", re.ASCII)
MAX_FILES = 5

# 和 wsiso 的 forward 链、templates/ws-noproxy.sh 一致：隔离区连不到的地址
_UNREACHABLE = tuple(ipaddress.ip_network(n) for n in (
    "0.0.0.0/8", "127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "169.254.0.0/16", "100.64.0.0/10",
    "::/128", "::1/128",
))


def proxy_host(value):
    """代理变量的值 → 主机部分（小写）。`http://user:pw@127.0.0.1:1081/`、`127.0.0.1:1081`、`socks5h://[::1]:1080` 都行。
    值是对别的变量的引用（$http_proxy）或看不懂时返回 None。"""
    value = value.strip().strip("\"'")
    if not value or "$" in value or "`" in value:
        return None
    if "://" in value:
        value = value.split("://", 1)[1]
    value = value.rsplit("@", 1)[-1]
    if value.startswith("["):
        host = value[1:].split("]", 1)[0]
    else:
        host = re.split(r"[:/]", value, maxsplit=1)[0]
    return host.lower().rstrip(".") or None


def unreachable_from_workspace(host):
    """隔离区里一定连不上的代理地址：localhost、回环、私网、链路本地、运营商级 NAT。主机名（除 localhost）不算：不知道它解析成什么。"""
    if host is None:
        return False
    if host == "localhost" or host.endswith(".localhost"):
        return True
    try:
        ip = ipaddress.ip_address(host)
    except ValueError:
        return False
    return any(ip in net for net in _UNREACHABLE if net.version == ip.version)


def file_sets_unreachable_proxy(text):
    for line in (text or "").splitlines():
        m = _ASSIGN.match(line)
        if m and unreachable_from_workspace(proxy_host(m.group(2).split(";", 1)[0])):
            return True
    return False


def _candidates(files):
    paths = list(config.HOST_PROXY_FILES)
    for name in files.listdir(config.HOST_PROFILE_DIR):
        path = config.HOST_PROFILE_DIR + "/" + name
        if name.endswith(".sh") and path != config.NOPROXY_PROFILE:
            paths.append(path)
    return paths


def status(files):
    """{"files": [...]}：设了隔离区连不到的全局代理的文件（只列路径，最多 MAX_FILES 个），没有就是空列表。不跟随符号链接。"""
    found = []
    for path in _candidates(files):
        if not _SAFE_PATH.fullmatch(path) or not files.is_regular_file(path):
            continue
        if file_sets_unreachable_proxy(files.read_text(path)):
            found.append(path)
            if len(found) >= MAX_FILES:
                break
    return {"files": found}
