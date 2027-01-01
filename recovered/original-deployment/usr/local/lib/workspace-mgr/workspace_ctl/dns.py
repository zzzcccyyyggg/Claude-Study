"""工作区专用的 DNS 文件 /etc/workspace-mgr/resolv.conf：各单元把它挂成工作区里的 /etc/resolv.conf。

内容跟着服务器实际在用的 DNS 走：取服务器 /etc/resolv.conf 里的，它指向 systemd-resolved 的本机桩（127.0.0.53）时
再取 /run/systemd/resolve/resolv.conf 里真正的上游。只要公网 IPv4：工作区连不到服务器本机和内网（wsiso 挡着），
也没有 IPv6。最多 2 个，后面跟着 1.1.1.1、8.8.8.8 兜底，一共不超过 3 个（glibc 只认前 3 个）。服务器只用内网或本机的
DNS（云厂商的内网解析、路由器、本机的 dnsmasq）时，就只有兜底的两个，和以前一样。

为什么不再写死 1.1.1.1、8.8.8.8（2026-12-03 korea-ser5）：国内线路上这两个又慢又不稳，隔离区终端里偶尔解析不出来；
解析出来的也是海外节点（百度给 103.235.46.x，连过去被重置）。服务器自己用的 223.5.5.5 给国内节点，同一个地址隔离区直连 200。

谁写：fw-compat（每 30 秒；安装、升级完马上一次）和 lifecycle.ensure_network（起网络、装环境之前）。内容变了才写，
原子替换：正在运行的套挂着的还是旧文件，下次启动换上新的。

代理出口：配了代理的套不看这个文件来上网（DNS 都被转给转发程序，经代理去查）。只有代理配的是主机名时，转发程序查代理
自己的名字要用它，所以出口规则放行的 DNS 地址也取自这个文件（egress.forwarder_rules），两边总是一致。
"""

import ipaddress

from . import config
from .runner import UnmanagedFile

_HEADER = "# 工作区专用 DNS：跟着服务器在用的公网 DNS，1.1.1.1、8.8.8.8 兜底（workspace-ctl 维护，不要手改）\n"


def public_v4(text):
    """公网单播 IPv4：不是私网、回环、链路本地、运营商级 NAT、组播、保留地址。"""
    try:
        ip = ipaddress.ip_address(text)
    except ValueError:
        return False
    return ip.version == 4 and ip.is_global and not ip.is_multicast


def parse(text):
    """resolv.conf 里 nameserver 的地址，按出现顺序，去重。注释（# 或 ;）和别的行不管。"""
    out = []
    for raw in (text or "").splitlines():
        parts = raw.split("#", 1)[0].split(";", 1)[0].split()
        if len(parts) >= 2 and parts[0] == "nameserver" and parts[1] not in out:
            out.append(parts[1])
    return out


def host_servers(files):
    """服务器自己在用的、工作区也连得上的 DNS（公网 IPv4），按 HOST_RESOLV_FILES 的顺序。"""
    found = []
    for path in config.HOST_RESOLV_FILES:
        for server in parse(files.read_text(path)):
            if public_v4(server) and server not in found:
                found.append(server)
    return found


def desired(files):
    """工作区专用 DNS 文件应该列的地址。"""
    out = []
    for server in host_servers(files)[:config.DNS_MAX_HOST] + list(config.DNS_FALLBACK):
        if server not in out:
            out.append(server)
    return tuple(out[:config.DNS_MAX_SERVERS])


def render(servers):
    return config.MANAGED_MARKER + "\n" + _HEADER + "".join("nameserver %s\n" % s for s in servers)


def check(text):
    """文件合不合格：返回 (是否合格, 地址列表或原因)。只能有注释和 1 到 DNS_MAX_SERVERS 行 nameserver，每个都是公网 IPv4。
    不要求等于 desired()：服务器的 DNS 刚换、fw-compat 还没跟上的那半分钟里，不能把整机判成「未就绪」。"""
    if text is None:
        return False, "工作区专用 DNS 文件不存在"
    servers = []
    for raw in text.splitlines():
        line = raw.split("#", 1)[0].split(";", 1)[0].strip()
        if not line:
            continue
        parts = line.split()
        if len(parts) != 2 or parts[0] != "nameserver":
            return False, "工作区专用 DNS 文件里有 nameserver 以外的内容"
        if not public_v4(parts[1]):
            return False, "工作区专用 DNS 文件里有工作区连不到的地址（只能是公网 IPv4）"
        servers.append(parts[1])
    if not servers or len(servers) > config.DNS_MAX_SERVERS:
        return False, "工作区专用 DNS 文件应有 1 到 %d 个地址" % config.DNS_MAX_SERVERS
    return True, servers


def file_servers(files):
    """文件里现在列的地址（转发程序查代理名字时实际会问的）。读不到或不合格时当作兜底的两个。"""
    ok, servers = check(files.read_text(config.RESOLV_FILE))
    return tuple(servers) if ok else config.DNS_FALLBACK


def refresh(ctx):
    """按服务器现在的 DNS 重写工作区专用 DNS 文件，内容一样就不写。返回写没写。
    写不了（同名文件不是本系统的、磁盘问题）抛 UnmanagedFile / OSError，由调用方决定。"""
    want = render(desired(ctx.files))
    if ctx.files.read_text(config.RESOLV_FILE) == want:
        return False
    ctx.files.write_managed(config.RESOLV_FILE, want, 0o644)
    return True


def refresh_quietly(ctx):
    """尽力而为的 refresh：写不了就保留原来的文件（原来的也能用，只是没跟上服务器），不拦启动、不拦 fw-compat。"""
    try:
        return refresh(ctx)
    except (UnmanagedFile, OSError):
        return False
