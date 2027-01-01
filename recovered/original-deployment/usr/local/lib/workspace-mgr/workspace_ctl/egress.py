"""代理出口：每套工作区一个上游代理，这一套的联网流量在它自己的命名空间里被强制转给它。

设计见 docs/02-设计/11-代理出口设计.md。转发程序在服务器的网络里运行（以这一套专用的 wsNNe），监听的两个套接字由
wsNN-egress.socket 建在这一套的命名空间里交给它（第十节）：工作区里看不到、也连不到代理。这里做这些事：
- set_egress / clear_egress：校验、写（或删）root 专用的配置文件和转发程序的单元，记下摘要。只能在停止或失败时做。
- ensure：start 和 setup 共用（lifecycle.ensure_network 末尾）。有代理就先装规则（必须成功：没有规则就没法保证断网，
  工作区不能在那之前起来），再尽力启动转发程序。转发程序起不来、上游代理挂了，都**不拦着工作区启动**：规则已经把联网堵死了，
  工作区只是上不了网，管理员照常进得去（进入方向不受出口规则影响）。没配代理什么都不做。
- reassert：fw-compat 每 30 秒一次，规则、单元、专用账号、服务器这边的钉死表（host.nft）不对就补上；升级时把正在跑的
  转发程序换成新的（老的跑在命名空间里，换成套接字激活的）。
- test_egress：页面上的「立即测试」。给转发程序发 SIGUSR1 让它马上经上游测一次，等新结果出来再返回。
- 账号口令只经标准输入进来，只写进 /etc/workspace-mgr/egress/wsNN.conf（0600，root）。不进 state.json、日志、
  命令行参数、错误信息。
- Mihomo 出口（设计 33）：上游是这一套自己的 Mihomo（mihomo.py）。单套纳入或改绑需要先停区。
  运行中可以紧急停用，也可由管理员统一切换跟随区的默认出口。清除 Mihomo 出口会让这一套直连公网，
  要请求里明确写 {"direct": true}（不写就拒绝：已纳管的套不因为清掉配置就回到直连）。
"""

import hashlib
import ipaddress
import json
import os
import re

from . import config, dns, errors, inventory, mihomo, render, resources
from .provision import _passwd
from .errors import CtlError, UsageError
from .runner import UnmanagedFile
from .state import derive, derive_for, valid_pick

STEP = "代理出口"
_BAD = "代理参数不合法"
_ALLOWED_STATES = ("stopped", "failed")
_KEYS = frozenset(("type", "host", "port", "user", "password"))
_MIHOMO_KEYS = frozenset(("mode", "source", "name"))
_HOST_RE = re.compile(
    r"(?=.{1,253}\Z)[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?(?:\.[A-Za-z0-9](?:[A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*\Z",
    re.ASCII,
)
_DIGITS_AND_DOTS = re.compile(r"[0-9.]+\Z", re.ASCII)
_LISTEN_WAIT_SECONDS = 15


def _fail():
    raise CtlError(errors.STEP_FAILED, STEP, "这一步失败")


def _run(runner, argv, timeout=30, ok=(0,)):
    res = runner.run(argv, timeout=timeout)
    if res.returncode not in ok:
        _fail()
    return res


# ---------------------------------------------------------------- 校验

def _clean_secret(value):
    """账号或口令：1 到 255 字节，不含控制字符。"""
    if type(value) is not str or not value:
        raise UsageError(_BAD)
    if len(value.encode("utf-8")) > 255 or any(ord(ch) < 32 or ord(ch) == 127 for ch in value):
        raise UsageError(_BAD)
    return value


def validate_host(host):
    """主机名，或公网 IPv4。私网、回环、链路本地、运营商级 NAT 的 IPv4 一律拒绝：
    主机防火墙对工作区本来就不放行这些地址，配了也连不上。IPv6 不支持。"""
    if type(host) is not str or not host:
        raise UsageError(_BAD)
    if _DIGITS_AND_DOTS.fullmatch(host):
        try:
            addr = ipaddress.IPv4Address(host)
        except ValueError:
            raise UsageError(_BAD)
        if not addr.is_global or addr.is_multicast:
            raise UsageError(_BAD)
        return host
    if not _HOST_RE.fullmatch(host) or host.lower() == "localhost" or host.lower().endswith(".localhost"):
        raise UsageError(_BAD)
    return host


def parse_spec(text):
    """标准输入里的一段 JSON → 校验过的 dict（type、host、port、user、password）。任何不对都是同一句固定的话。"""
    if not isinstance(text, str) or not text.strip():
        raise UsageError(_BAD)
    if len(text.encode("utf-8", "replace")) > config.EGRESS_MAX_REQUEST_BYTES:
        raise UsageError(_BAD)
    try:
        data = json.loads(text)
    except ValueError:
        raise UsageError(_BAD)
    if isinstance(data, dict) and "mode" in data:
        return _parse_mihomo(data)
    if not isinstance(data, dict) or not set(data) <= _KEYS:
        raise UsageError(_BAD)
    kind = data.get("type")
    port = data.get("port")
    if kind not in config.EGRESS_TYPES or type(port) is not int or not (1 <= port <= 65535):
        raise UsageError(_BAD)
    host = validate_host(data.get("host"))
    user, password = data.get("user"), data.get("password")
    if user is None and password is None:
        pass
    else:
        user, password = _clean_secret(user), _clean_secret(password)
        if ":" in user:  # HTTP Basic 里账号不能有冒号
            raise UsageError(_BAD)
    return {"type": kind, "host": host, "port": port, "user": user, "password": password}


def _parse_mihomo(data):
    """Mihomo 出口：{"mode": "follow"} / {"mode": "pinned", "source": 来源编号, "name": 节点或组} / {"mode": "blocked"}。"""
    if not set(data) <= _MIHOMO_KEYS or data.get("mode") not in config.EGRESS_MODES:
        raise UsageError(_BAD)
    if data["mode"] == "pinned":
        pick = {"source": data.get("source"), "name": data.get("name")}
        if not valid_pick(pick):
            raise UsageError(_BAD)
        return {"type": config.EGRESS_MIHOMO, "mode": "pinned", "pick": pick}
    if "source" in data or "name" in data:
        raise UsageError(_BAD)
    return {"type": config.EGRESS_MIHOMO, "mode": data["mode"], "pick": None}


def conf_text(spec):
    lines = [config.MANAGED_MARKER, "type=%s" % spec["type"], "host=%s" % spec["host"], "port=%d" % spec["port"]]
    if spec["user"] is not None:
        lines += ["user=%s" % spec["user"], "password=%s" % spec["password"]]
    return "\n".join(lines) + "\n"


def summary(rec):
    """给接口和页面看的摘要：没有账号口令，只说有没有账号。"""
    kind = rec.get("egressType")
    if not kind:
        return {"configured": False, "type": None, "host": None, "port": None, "auth": False}
    out = {"configured": True, "type": kind, "host": rec["egressHost"], "port": rec["egressPort"], "auth": bool(rec["egressAuth"])}
    if kind == config.EGRESS_MIHOMO:
        out["mode"] = rec.get("egressMode")
        out["pick"] = dict(rec["egressPick"]) if rec.get("egressPick") else None
    return out


# ---------------------------------------------------------------- 文件

def _unit_path(info):
    return os.path.join(config.SYSTEMD_DIR, info["egressUnit"])


def _socket_path(info):
    return os.path.join(config.SYSTEMD_DIR, info["egressSocket"])


def _write_files(ctx, ws_id, rec, spec):
    info = derive_for(ctx, ws_id)
    try:
        ctx.files.ensure_dir(config.EGRESS_DIR, 0o700)
        ctx.files.write_managed(_unit_path(info), unit_text(ctx, ws_id, rec, spec), 0o600)
        ctx.files.write_managed(_socket_path(info), socket_text(ctx, ws_id, rec), 0o644)
        # 这一套以前创建的，net-up.sh 里还没有「配置了代理就先装规则」那几行：重新渲染一份。
        wanted = os.path.join(info["scriptDir"], "net-up.sh")
        for dest, text, mode in render.render_all(
            ctx.template_dir, ws_id, rec["port"], resources.cpus_of(rec), resources.memory_of(rec), user=rec["user"],
        ):
            if dest == wanted:
                ctx.files.write_managed(dest, text, mode)
        ctx.files.write_managed(info["egressConf"], conf_text(spec), 0o600)
    except UnmanagedFile:
        raise CtlError(errors.STEP_FAILED, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖")
    except OSError:
        raise CtlError(errors.STEP_FAILED, STEP, "这一步失败")


def _remove_files(ctx, info):
    try:
        ctx.files.remove_managed(info["egressConf"])
        ctx.files.remove_managed(info["egressRules"])
        ctx.files.remove_managed(_unit_path(info))
        ctx.files.remove_managed(_socket_path(info))
    except UnmanagedFile:
        raise CtlError(errors.STEP_FAILED, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖")
    except OSError:
        raise CtlError(errors.STEP_FAILED, STEP, "这一步失败")


# ---------------------------------------------------------------- 规则：断网保护

# 私网、回环、链路本地、运营商级 NAT：代理配的是主机名时，转发程序可以连「任何公网地址的代理端口」，这些除外
_NOT_PUBLIC = "10.0.0.0/8, 100.64.0.0/10, 127.0.0.0/8, 169.254.0.0/16, 172.16.0.0/12, 192.168.0.0/16"
# 同样的范围，写成单元的 IPAddressDeny（systemd 的写法：localhost = 127.0.0.0/8 和 ::1，再加上整个 IPv6）
_NOT_PUBLIC_UNIT = "localhost link-local multicast 0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 172.16.0.0/12 192.168.0.0/16 ::/0"
_CHANNELS_SLOT = "\t\t# @CHANNELS@"
_MARK_SLOT = 'drop comment "%s"' % config.EGRESS_RULES_MARK
_IPACCESS_SLOT = "# @IPACCESS@"
_UPSTREAM_SLOT = "# @UPSTREAM@"


def channels(ctx, ws_id):
    """通讯区开通了 Orca 通道、文件通道时，它要直连的目标工作区「地址, 端口」（设计 25、26）。
    这些地址都在这台服务器里面（另一套的命名空间），不出服务器；出口规则对它们不重定向、放行，否则通道被转给代理就断了。
    隔离自检也用它（lifecycle._channel_allowed）。"""
    from . import filelink, orcalink
    out = set()
    for comm, target in orcalink.enabled_pairs(ctx):
        if comm["id"] == ws_id:
            out.add((derive(target["id"], target.get("user"))["nsIp"], target["port"]))
    for comm, target in filelink.enabled_pairs(ctx):
        if comm["id"] == ws_id:
            out.add((derive(target["id"], target.get("user"))["nsIp"], config.FILES_NS_PORT))
    return sorted(out)


def _is_ip(host):
    return bool(_DIGITS_AND_DOTS.fullmatch(host))


def forwarder_rules(host, port, resolvers=config.DNS_FALLBACK):
    """转发程序（服务器这边，按它的 uid）的新连接能去哪：
    代理配的是 IP——只能连这个 IP 的这个端口（TCP），连 DNS 都不行；
    代理配的是主机名——只能问 resolvers 的 53（查代理的名字），和连公网地址的这个端口（解析出来的地址会变）；
    服务器自己的地址除外（fib local），不然解析到本机的名字就能碰到服务器上的服务。
    resolvers 是工作区专用 DNS 文件里列的（dns.file_servers）：转发程序查名字读的就是这个文件，两边一致才不会先撞上拒绝。
    host 在 parse_spec / 记录里已经校验过（只有字母、数字、点、连字符），resolvers 经 dns.check 校验过是公网 IPv4，可以原样写进规则。"""
    if _is_ip(host):
        return ["ip daddr %s tcp dport %d accept" % (host, port)]
    return [
        "fib daddr type local goto deny",
        "ip daddr { %s } meta l4proto { tcp, udp } th dport 53 accept" % ", ".join(resolvers),
        "ip daddr != { %s } tcp dport %d accept" % (_NOT_PUBLIC, port),
    ]


def ip_access_lines(host, resolvers=config.DNS_FALLBACK):
    """单元里的 IPAddressAllow / IPAddressDeny（systemd 用 cgroup 过滤，和主机上的 nft 表是两道）。端口这一层只有 nft 管。"""
    if _is_ip(host):
        return ["IPAddressAllow=%s" % host, "IPAddressDeny=any"]
    return ["IPAddressAllow=%s" % " ".join(resolvers), "IPAddressDeny=%s" % _NOT_PUBLIC_UNIT]


def rules_text(template, ws_id, chans):
    """模板 → 这一套命名空间里的规则文件：填上通讯区的通道，版本标记里带上编号和内容摘要。返回 (文本, 标记)。
    命名空间里没有任何直连的例外（转发程序不在这里），所以和代理是什么无关。
    模板对不上（占位不在）就抛 CtlError：宁可装不上让工作区起不来，也不装一份不对的。"""
    if template.count(_CHANNELS_SLOT) != 1 or template.count(_MARK_SLOT) != 1:
        _fail()
    elements = ", ".join("%s . %d" % (ip, p) for ip, p in chans)
    text = template.replace(_CHANNELS_SLOT, "\t\telements = { %s }" % elements if chans else "")
    digest = hashlib.sha256(text.encode("utf-8")).hexdigest()[:12]
    mark = "%s %s %s" % (config.EGRESS_RULES_MARK, ws_id, digest)
    return text.replace(_MARK_SLOT, 'drop comment "%s"' % mark), mark


def host_rules_text(entries, resolvers=config.DNS_FALLBACK, extra=()):
    """服务器这边的表 inet wsegress_host：每个配了代理的套，它的转发程序（按 uid）只能连自己的代理，别的一律当场拒绝
    （本机地址、回环上的管理服务、内网、别的套的代理、IPv6）。别的进程不受影响（policy accept，只匹配这几个 uid）。
    entries：[(编号, uid, 代理主机, 端口)]。extra：Mihomo 出口的套，它的 Mihomo 那一段 [(链名 wsNNm, uid, 规则)]
    （只连得到选中节点的地址和端口，mihomo.host_rules）。返回 (文本, 标记)；一段都没有时返回 (None, None)：整张表删掉。"""
    if not entries and not extra:
        return None, None
    jumps, chains = [], []
    for ws_id, uid, host, port in sorted(entries):
        jumps.append("\t\tmeta skuid %d jump %s" % (uid, ws_id))
        chains.append("\tchain %s {\n%s\n\t\tgoto deny\n\t}\n" % (
            ws_id, "\n".join("\t\t" + line for line in forwarder_rules(host, port, resolvers))))
    for chain, uid, lines in sorted(extra):
        jumps.append("\t\tmeta skuid %d jump %s" % (uid, chain))
        chains.append("\tchain %s {\n%s\n\t\tgoto deny\n\t}\n" % (chain, "\n".join("\t\t" + line for line in lines)))
    # 本机上只有所属转发账号能到这个入口。上面的专用链已经终结了各自的判定。
    # 未纳管的端口不能受影响，回环上的普通进程也不能借用已启用的入口。
    for ws_id, uid, host, port in sorted(entries):
        if host == "127.0.0.1" and port == config.MIHOMO_PORT_BASE + int(ws_id[2:]):
            jumps.append("\t\tip daddr 127.0.0.1 tcp dport %d goto deny" % port)
    body = (
        "table inet %(t)s\ndelete table inet %(t)s\n\ntable inet %(t)s {\n"
        "\tchain out {\n\t\ttype filter hook output priority 0; policy accept;\n%(jumps)s\n\t}\n\n"
        "%(chains)s\n"
        "\tchain deny {\n\t\tmeta l4proto tcp reject with tcp reset\n\t\treject with icmpx admin-prohibited comment \"@MARK@\"\n\t}\n}\n"
    ) % {"t": config.EGRESS_HOST_TABLE, "jumps": "\n".join(jumps), "chains": "\n".join(chains)}
    head = (config.MANAGED_MARKER + "\n# 代理出口：服务器这边各套转发程序（按 uid）只能连自己那一套的代理，各套的 Mihomo 只能连选中的节点。"
            "workspace-ctl 生成，不要手改。设计见 docs/02-设计/11-代理出口设计.md 第十节、33-Mihomo代理出口设计.md。\n")
    text = head + body
    mark = "%s %s" % (config.EGRESS_HOST_MARK, hashlib.sha256(text.encode("utf-8")).hexdigest()[:12])
    return text.replace("@MARK@", mark), mark


def _netns_path(info):
    return config.NETNS_DIR + "/" + info["netns"]


def _in_ns(info, *argv):
    return [config.BIN["ip"], "netns", "exec", info["netns"], config.BIN["nft"]] + list(argv)


def _expected(ctx, ws_id, rec):
    try:
        template = render._load(ctx.template_dir, config.EGRESS_NFT)
    except OSError:
        _fail()
    return rules_text(template, ws_id, channels(ctx, ws_id))


def _write(ctx, path, text, mode):
    """内容变了才写。返回写没写。"""
    if ctx.files.read_text(path) == text:
        return False
    try:
        if os.path.dirname(path) == config.EGRESS_DIR:
            ctx.files.ensure_dir(config.EGRESS_DIR, 0o700)
        ctx.files.write_managed(path, text, mode)
    except UnmanagedFile:
        raise CtlError(errors.STEP_FAILED, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖")
    except OSError:
        _fail()
    return True


def unit_text(ctx, ws_id, rec, spec=None):
    """转发程序的单元。能连哪里（IPAddressAllow/Deny）按这一套的代理填；spec 是正在设置的新代理（还没进记录）。
    末尾带上转发程序本身的摘要：升级换了转发程序，单元跟着变，fw-compat 就会把正在跑的重启一次，
    换上新的（不然要等这一套下次停止再启动）。"""
    template = render._load(ctx.template_dir, "wsNN-egress.service")
    text = render.render_text(template, ws_id, rec["port"], resources.cpus_of(rec), resources.memory_of(rec), user=rec["user"])
    host = spec["host"] if spec else rec.get("egressHost")
    if text.count(_IPACCESS_SLOT) != 1 or text.count(_UPSTREAM_SLOT) != 1:
        _fail()
    # 没配代理（改资源时也会渲染这个单元）：哪儿都不能连
    lines = ip_access_lines(host, dns.file_servers(ctx.files)) if host else ["IPAddressDeny=any"]
    text = text.replace(_IPACCESS_SLOT, "\n".join(lines))
    # 上游是这一套的 Mihomo（只有它在回环上）：跟着拉起它，排在它后面
    mihomo_unit = derive(ws_id)["mihomoUnit"]
    text = text.replace(_UPSTREAM_SLOT, "Wants=%s\nAfter=%s" % (mihomo_unit, mihomo_unit) if host == "127.0.0.1" else "")
    program = ctx.files.read_text(config.EGRESS_BIN)
    if program:
        text += "# workspace-egress %s\n" % hashlib.sha256(program.encode("utf-8")).hexdigest()[:12]
    return text


def socket_text(ctx, ws_id, rec):
    """转发程序的两个监听套接字（建在这一套的命名空间里）。"""
    template = render._load(ctx.template_dir, "wsNN-egress.socket")
    return render.render_text(template, ws_id, rec["port"], resources.cpus_of(rec), resources.memory_of(rec), user=rec["user"])


def refresh_files(ctx, ws_id, rec):
    """这一套的规则文件、转发程序的单元和套接字单元按现在的配置、模板重写（内容变了才写）。
    返回单元有没有变（变了要 daemon-reload，正在跑的要重启）。"""
    info = derive_for(ctx, ws_id)
    text, _mark = _expected(ctx, ws_id, rec)
    _write(ctx, info["egressRules"], text, 0o600)
    unit = _write(ctx, _unit_path(info), unit_text(ctx, ws_id, rec), 0o600)
    sock = _write(ctx, _socket_path(info), socket_text(ctx, ws_id, rec), 0o644)
    return unit or sock


# ---------------------------------------------------------------- 专用账号和服务器这边的钉死表

def _user_mark(ws_id):
    return config.EGRESS_USER_MARK % ws_id


def _account_ok(entry, ws_id):
    return (entry[4] == _user_mark(ws_id) and entry[5] == config.EGRESS_USER_HOME and entry[6] == config.EGRESS_USER_SHELL
            and entry[2].isdigit() and int(entry[2]) != 0)


def account_uid(ctx, ws_id, create=False):
    """这一套转发程序专用的系统用户 wsNNe 的 uid。没有就建（create=True）或返回 None。
    同名的用户不是本系统给这一套建的（注释、家目录、shell 对不上）就失败：不接管别人的账号。
    useradd 的退出码不可信（见 provision.py），以 getent 为准。"""
    user = derive_for(ctx, ws_id)["egressUser"]
    entry = _passwd(ctx.runner, user)
    if entry is None:
        if not create:
            return None
        ctx.runner.run([config.BIN["useradd"], "--system", "--user-group", "--no-create-home", "--home-dir", config.EGRESS_USER_HOME,
                        "--shell", config.EGRESS_USER_SHELL, "--comment", _user_mark(ws_id), user], timeout=30)
        entry = _passwd(ctx.runner, user)
        if entry is None:
            _fail()
    if not _account_ok(entry, ws_id):
        raise CtlError(errors.STEP_FAILED, STEP, "已有同名用户 %s 不是本系统建的，不接管" % user)
    return int(entry[2])


def _delete_account(ctx, ws_id):
    """删掉这一套转发程序的专用用户（调用方先停了转发程序）。不是本系统建的不碰。尽力而为（没删掉的拆除时算残留）。"""
    user = derive_for(ctx, ws_id)["egressUser"]
    try:
        entry = _passwd(ctx.runner, user)
    except CtlError:
        return
    if entry is None or not _account_ok(entry, ws_id):
        return
    ctx.runner.run([config.BIN["userdel"], user], timeout=30)


def _host_entries(ctx, create=False):
    """所有配了代理、没拆除的套：[(编号, 转发程序的 uid, 代理主机, 端口)]。账号还没有的（create=False 时）不列：
    它的转发程序也起不来（单元里 User= 的用户不存在）。不能确认账号时保留上一次的整张表。"""
    out = []
    for ws_id, rec in sorted(ctx.store.records().items()):
        if rec["state"] == "destroyed" or not rec.get("egressType"):
            continue
        uid = account_uid(ctx, ws_id, create=create)
        if uid is not None:
            out.append((ws_id, uid, rec["egressHost"], rec["egressPort"]))
    return out


def _host_loaded(ctx, mark):
    res = ctx.runner.run([config.BIN["nft"], "list", "table", "inet", config.EGRESS_HOST_TABLE], timeout=15)
    return res.returncode == 0 and ('comment "%s"' % mark) in (res.stdout or "")


def _mihomo_entries(ctx, create=False):
    """Mihomo 出口的套：它的 Mihomo 在钉死表里的那一段。一套出错不影响别的。"""
    out = []
    for ws_id, rec in sorted(ctx.store.records().items()):
        if rec["state"] == "destroyed" or rec.get("egressType") != config.EGRESS_MIHOMO:
            continue
        # 不能确定账号时不覆盖上一次的整张表，否则该账号会落到默认放行。
        entry = mihomo.host_entry(ctx, ws_id, rec, create=create)
        if entry is not None:
            out.append(entry)
    return out


def install_host_rules(ctx, create=False, force=False):
    """服务器这边的钉死表按现在的记录重写、装上（内容变了、或装着的不是这一份才装）。没有一套配了代理就整张删掉。
    装不上抛 CtlError。返回装没装。"""
    with ctx.store.egress_lock():
        return _install_host_rules(ctx, create, force)


def _install_host_rules(ctx, create, force):
    text, mark = host_rules_text(_host_entries(ctx, create), dns.file_servers(ctx.files), _mihomo_entries(ctx, create))
    if text is None:
        if not ctx.files.exists(config.EGRESS_HOST_RULES):
            return False  # 本来就没有（没有一套配过代理）：每 30 秒不用去删一张不存在的表
        _run(ctx.runner, [config.BIN["nft"], "delete", "table", "inet", config.EGRESS_HOST_TABLE], timeout=30, ok=(0, 1))
        try:
            ctx.files.remove_managed(config.EGRESS_HOST_RULES)
        except UnmanagedFile:
            raise CtlError(errors.STEP_FAILED, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖")
        except OSError:
            _fail()
        return False
    written = _write(ctx, config.EGRESS_HOST_RULES, text, 0o600)
    if not force and not written and _host_loaded(ctx, mark):
        return False
    _run(ctx.runner, [config.BIN["nft"], "-f", config.EGRESS_HOST_RULES], timeout=30)
    return True


def install_rules(ctx, ws_id, rec):
    """装上这一套的出口规则（断网保护）。必须成功，否则抛 CtlError。整张表原子替换。"""
    info = derive_for(ctx, ws_id)
    if refresh_files(ctx, ws_id, rec):
        _run(ctx.runner, [config.BIN["systemctl"], "daemon-reload"], timeout=60)
    _run(ctx.runner, _in_ns(info, "-f", info["egressRules"]), timeout=30)


def _loaded_mark(ctx, info, mark):
    res = ctx.runner.run(_in_ns(info, "list", "table", "inet", config.EGRESS_TABLE), timeout=15)
    return res.returncode == 0 and ('comment "%s"' % mark) in (res.stdout or "")


def guard_state(ctx, rec, info):
    """断网保护在不在：命名空间里装着的，就是按现在的配置生成的那一份。命名空间不在（还没起过网络）返回 None。"""
    if not rec.get("egressType"):
        return None
    if not ctx.files.exists(_netns_path(info)):
        return None
    try:
        _text, mark = _expected(ctx, info["id"], rec)
    except CtlError:
        return False
    if not _loaded_mark(ctx, info, mark):
        return False
    if rec.get("egressType") != config.EGRESS_MIHOMO:
        return True
    try:
        entries, extra = _host_entries(ctx), _mihomo_entries(ctx)
        if not any(e[0] == info["id"] for e in entries) or not any(e[0] == info["id"] + "m" for e in extra):
            return False
        _text, host_mark = host_rules_text(entries, dns.file_servers(ctx.files), extra)
        return _host_loaded(ctx, host_mark)
    except (CtlError, OSError):
        return False


def _restart_if_running(ctx, info):
    """单元变了：正在跑的转发程序连同它的套接字重启一次（断一两秒），换上新的。没在跑的不动。
    先停后起，不用 restart：升级上来的老转发程序自己在命名空间里监听着这两个端口，套接字单元要等它退出了才能建。"""
    systemctl = config.BIN["systemctl"]
    if ctx.runner.run([systemctl, "is-active", "--quiet", info["egressUnit"]], timeout=15).returncode != 0:
        return False
    ctx.runner.run([systemctl, "stop", info["egressSocket"], info["egressUnit"]], timeout=60)
    ctx.runner.run([systemctl, "start", info["egressSocket"], info["egressUnit"]], timeout=60)
    return True


def reassert(ctx):
    """fw-compat（每 30 秒）调。配了代理的套：
    1. 转发程序的专用用户没有就建（5.3.20 及以前所有套共用 uid 64800）；
    2. 规则文件、转发程序的单元和套接字单元换成现在的模板、现在的配置；
    3. 服务器这边的钉死表（host.nft）装着的不是现在这一份就重装；
    4. 单元变了（升级换了模板或转发程序），正在跑的转发程序连同套接字重启一次，换上新的。
       要在第 5 步之前：升级上来的老转发程序还在命名空间里直连代理，先装新规则（命名空间里不再给它留路）它就连不出去了；
       重启时单元的 ExecStartPre 会先装上新规则；
    5. 命名空间在的，装着的规则不是现在这一份（被删了、是旧版、通讯区开关了通道）就重装。
    尽力而为，一套失败不影响别的。返回第 5 步补装了几套。"""
    fixed = 0
    changed, guarded, mihomo_changed = [], [], []
    for ws_id, rec in sorted(ctx.store.records().items()):
        if rec["state"] == "destroyed" or not rec.get("egressType"):
            continue
        try:
            info = derive_for(ctx, ws_id)
            account_uid(ctx, ws_id, create=True)
            if refresh_files(ctx, ws_id, rec):
                changed.append(info)
            guarded.append((ws_id, rec, info))
        except (CtlError, OSError):
            continue
        if rec.get("egressType") == config.EGRESS_MIHOMO:
            # 这一套的 Mihomo：专用用户、配置（纳入时半路断了就补上）、单元（升级换了模板或版本，正在跑的重启一次）
            try:
                mihomo.account_uid(ctx, ws_id, create=True)
                if not ctx.files.is_regular_file(info["mihomoConf"]):
                    mihomo.apply(ctx, ws_id, rec=rec, restart=False)
                if mihomo.refresh_unit(ctx, ws_id, rec):
                    mihomo_changed.append(info)
            except (CtlError, OSError):
                pass
    try:
        install_host_rules(ctx)
    except (CtlError, OSError):
        pass
    if (changed or mihomo_changed) and ctx.runner.run([config.BIN["systemctl"], "daemon-reload"], timeout=60).returncode == 0:
        for info in mihomo_changed:
            if ctx.runner.run([config.BIN["systemctl"], "is-active", "--quiet", info["mihomoUnit"]], timeout=15).returncode == 0:
                ctx.runner.run([config.BIN["systemctl"], "restart", info["mihomoUnit"]], timeout=60)
        for info in changed:
            _restart_if_running(ctx, info)
    for ws_id, rec, info in guarded:
        try:
            if not ctx.files.exists(_netns_path(info)):
                continue
            _text, mark = _expected(ctx, ws_id, rec)
            if not _loaded_mark(ctx, info, mark):
                _run(ctx.runner, _in_ns(info, "-f", info["egressRules"]), timeout=30)
                fixed += 1
        except (CtlError, OSError):
            continue
    return fixed


# ---------------------------------------------------------------- 命令

def _guard(ctx, ws_id):
    rec = ctx.store.get(ws_id)
    if rec is None:
        raise CtlError(errors.NOT_FOUND, "状态", "编号不存在")
    if rec["state"] not in _ALLOWED_STATES:
        raise CtlError(errors.PRECONDITION, "状态", "运行中要先停止，再改代理出口")
    return rec


def _bind_mihomo(ctx, ws_id, port, spec, expected_revision=None):
    # 来源发布也会批量阻断失效的指定区。最后一次校验和写选择必须与它互斥。
    # 已持有编号锁，来源锁内不运行外部程序、不重新取编号锁。
    with ctx.store.mihomo_lock():
        if spec["pick"] is not None:
            doc = mihomo.load_doc(ctx.files)
            pick = mihomo._check_ref(ctx, doc, spec["pick"])
            if expected_revision is not None and doc["sources"][pick["source"]].get("revision") != expected_revision:
                raise CtlError(errors.PRECONDITION, STEP, "出口来源已变化，请重新选择")
        ctx.store.set_egress(ws_id, config.EGRESS_MIHOMO, "127.0.0.1", port, True, spec["mode"], spec["pick"])


def set_egress(cmd, ctx):
    ws_id = cmd.ws_id
    rec = ctx.store.get(ws_id)
    if rec is None:
        raise CtlError(errors.NOT_FOUND, "状态", "编号不存在")
    spec = parse_spec(ctx.read_request(config.EGRESS_MAX_REQUEST_BYTES))
    if spec["type"] == config.EGRESS_MIHOMO and rec.get("egressType") == config.EGRESS_MIHOMO:
        return _switch_mihomo(ctx, ws_id, spec)
    rec = _guard(ctx, ws_id)
    if spec["type"] == config.EGRESS_MIHOMO and not ctx.files.is_executable_file(config.MIHOMO_BIN):
        # 安装时没拿到 Mihomo（面板没传上来、服务器也下载不了，install.sh 跳过了它）：不建一个起不来的单元
        raise CtlError(errors.PRECONDITION, mihomo.STEP, "这台服务器没装 Mihomo：用安装面板重新安装一次（面板会把它传上来），再选 Mihomo 出口")
    with ctx.store.id_lock(ws_id):
        if rec != _guard(ctx, ws_id):
            raise CtlError(errors.PRECONDITION, STEP, "出口已变化，请重新读取")
        info = derive_for(ctx, ws_id)
        had_conf = ctx.files.is_regular_file(info["egressConf"])
        previous_conf = None
        # 转发程序专用的用户先建好：同名用户不是本系统的（接管不了），在写任何东西之前就说
        account_uid(ctx, ws_id, create=True)
        if spec["type"] == config.EGRESS_MIHOMO:
            revision = None
            if had_conf and rec.get("egressType") in config.EGRESS_TYPES:
                previous_conf = mihomo._read(ctx.files, info["egressConf"])
                if not previous_conf:
                    _fail()
            if spec["pick"] is not None:
                doc = mihomo.load_doc(ctx.files)
                pick = mihomo._check_ref(ctx, doc, spec["pick"])
                revision = doc["sources"][pick["source"]].get("revision")
            new_account = mihomo.account_uid(ctx, ws_id) is None
            if new_account:
                mihomo.account_uid(ctx, ws_id, create=True)
            # 转发程序的上游换成这一套 Mihomo 的入口（口令每套随机）
            forward = {"type": "socks5", "host": "127.0.0.1", "port": info["mihomoPort"], "user": config.MIHOMO_LISTENER_USER,
                       "password": mihomo.new_secret()}
        else:
            forward = spec
            if rec.get("egressType") == config.EGRESS_MIHOMO:
                mihomo.teardown(ctx, info)  # 从 Mihomo 出口改成单套代理：这一套的 Mihomo 不要了
        _write_files(ctx, ws_id, rec, forward)
        try:
            _run(ctx.runner, [config.BIN["systemctl"], "daemon-reload"], timeout=60)
            if spec["type"] == config.EGRESS_MIHOMO:
                _bind_mihomo(ctx, ws_id, info["mihomoPort"], spec, revision)
            else:
                ctx.store.set_egress(ws_id, spec["type"], spec["host"], spec["port"], spec["user"] is not None)
        except CtlError:
            if spec["type"] == config.EGRESS_MIHOMO:
                # 原单套代理的入口已写过，但来源在写入期间发生了变化。不能留下与原记录不符的本机入口。
                if ctx.store.get(ws_id).get("egressType") == config.EGRESS_MIHOMO:
                    raise
                if new_account:
                    mihomo.delete_account(ctx, ws_id)
                if previous_conf:
                    _write(ctx, info["egressConf"], previous_conf, 0o600)
                    _write(ctx, _unit_path(info), unit_text(ctx, ws_id, rec), 0o600)
                    _run(ctx.runner, [config.BIN["systemctl"], "daemon-reload"], timeout=60)
            if not had_conf:
                try:
                    ctx.files.remove_managed(info["egressConf"])
                except (OSError, UnmanagedFile):
                    pass
            raise
        # 命名空间已经在（停止的套也在）：马上装上规则，不等下次启动——停着的时候命名空间里也可能有进程（文件通道）。
        # 装不上就报错，但配置留着：启动时、fw-compat 每 30 秒都会再装，装不上工作区起不来，不会在没有规则时联网
        rec = ctx.store.get(ws_id)
        refresh_files(ctx, ws_id, rec)  # 开机时 net-up.sh、转发程序起来前都要用这份规则文件
        result = None
        if spec["type"] == config.EGRESS_MIHOMO:
            # 这一套 Mihomo 的配置和单元（停着，不重启）；钉死表在里面跟着装
            result = mihomo.apply(ctx, ws_id, rec=rec, restart=False)
            if result["result"] == "failed":
                _fail()
        else:
            mihomo.delete_account(ctx, ws_id)  # 以前是 Mihomo 出口：它的专用用户不要了（本来就没有就什么都不做）
        # 服务器这边的钉死表也换成新的代理（转发程序起来之前 ExecStartPre 要装它）
        install_host_rules(ctx)
        if ctx.files.exists(_netns_path(info)):
            install_rules(ctx, ws_id, rec)
    out = {"id": ws_id, "egress": summary(ctx.store.get(ws_id))}
    if result is not None:
        out["result"] = result
    return out


def _switch_mihomo(ctx, ws_id, spec):
    """已经是 Mihomo 出口的套换线（跟随、单独指定、停用）：转发程序和规则都不动，只换这一套 Mihomo 的配置。
    单区改绑要先停区。紧急停用可在运行时做，先终止现有外联。"""
    with ctx.store.id_lock(ws_id):
        rec = ctx.store.get(ws_id)
        if not rec or rec.get("egressType") != config.EGRESS_MIHOMO:
            raise CtlError(errors.PRECONDITION, STEP, "出口已变化，请重新读取")
        if spec["mode"] == "blocked" and rec["state"] == "running":
            mihomo.stop(ctx, derive_for(ctx, ws_id))
        else:
            rec = _guard(ctx, ws_id)
        _bind_mihomo(ctx, ws_id, rec["egressPort"], spec)
        result = mihomo.apply(ctx, ws_id)
        if result["result"] == "failed":
            _fail()
    return {"id": ws_id, "egress": summary(ctx.store.get(ws_id)), "result": result}


_CLEAR_KEYS = frozenset(("direct",))


def clear_egress(cmd, ctx):
    ws_id = cmd.ws_id
    rec = _guard(ctx, ws_id)
    if rec.get("egressType") == config.EGRESS_MIHOMO or rec.get("egressPending"):
        # 已纳入 Mihomo 管理的套：清掉就是直连公网。要请求里明确写 direct=true（MH-16）；停用请用 set-egress {"mode":"blocked"}
        text = ctx.read_request(64)
        try:
            data = json.loads(text) if text else None
        except ValueError:
            data = None
        if not (isinstance(data, dict) and set(data) == _CLEAR_KEYS and data["direct"] is True):
            raise CtlError(errors.PRECONDITION, STEP, "这一套由 Mihomo 管着：清除后会直连公网，要明确确认（不想上网请改成停用）")
    info = derive_for(ctx, ws_id)
    with ctx.store.id_lock(ws_id):
        if rec != _guard(ctx, ws_id):
            raise CtlError(errors.PRECONDITION, STEP, "出口已变化，请重新读取")
        if rec.get("egressType") == config.EGRESS_MIHOMO:
            mihomo.teardown(ctx, info)
        _stop_and_clean(ctx, info)
        ctx.store.set_egress(ws_id)
        forget(ctx, ws_id)
    return {"id": ws_id, "egress": summary(ctx.store.get(ws_id))}


def _stop_and_clean(ctx, info):
    """停转发程序和它的套接字、删命名空间里的规则、删配置和单元。每一步都容忍「本来就没有」。"""
    systemctl = config.BIN["systemctl"]
    _run(ctx.runner, [systemctl, "stop", info["egressSocket"], info["egressUnit"]], timeout=60, ok=(0, 5))
    if ctx.files.is_regular_file(_unit_path(info)):
        _run(ctx.runner, [systemctl, "disable", info["egressUnit"]], timeout=30, ok=(0, 1, 5))
    # 命名空间在停止之后还在，规则也在：改成不走代理时必须把它删掉，不然这一套会被一条没有转发程序的规则断网。
    # 命名空间或表不存在时 nft 返回 1，都算通过。
    _run(ctx.runner, [config.BIN["ip"], "netns", "exec", info["netns"], config.BIN["nft"], "delete", "table", "inet", "wsegress"],
         timeout=30, ok=(0, 1))
    _run(ctx.runner, _in_ns(info, "delete", "table", "inet", config.EGRESS_LEGACY_TABLE), timeout=30, ok=(0, 1))
    _remove_files(ctx, info)
    _run(ctx.runner, [systemctl, "daemon-reload"], timeout=60)


def forget(ctx, ws_id):
    """清除代理、拆除用（转发程序已经停了，记录里的代理已经清掉之后）：删这一套转发程序的专用用户，
    服务器这边的钉死表去掉这一套（最后一套也没了就整张删掉）。尽力而为：留下的用户拆除时算残留，表里多一条不影响别人。"""
    _delete_account(ctx, ws_id)
    mihomo.delete_account(ctx, ws_id)
    try:
        install_host_rules(ctx)
    except (CtlError, OSError):
        pass


# ---------------------------------------------------------------- start / setup 共用

def _listening(ctx, info):
    res = ctx.runner.run([config.BIN["ip"], "netns", "exec", info["netns"], config.BIN["ss"], "-Hltn"], timeout=15)
    if res.returncode != 0:
        return False
    return any(
        addr == "127.0.0.1" and port == config.EGRESS_TCP_PORT
        for addr, port, _line in inventory.parse_listeners(res.stdout)
    )


def ensure(ctx, ws_id):
    """这一套配了代理：先装规则（必须成功），再尽力启动转发程序。没配就什么都不做。返回 True 表示转发程序没起来（降级）。

    顺序是先规则、后转发程序：转发程序没起来的时候，规则已经把直连堵死了（连接被拒绝），不会有直连的空窗。
    规则装不上就失败：那样就没法保证这一套是断网的，工作区不能起来。转发程序起不来则不然：工作区照常启动，只是没有网络，
    管理员能进去排查或改配置；systemd 会不断重启转发程序（Restart=always），上游一恢复就自动通了。
    转发程序起来之前，它专用的用户和服务器这边的钉死表要先就位（钉不住就不起它：宁可断网）。
    """
    rec = ctx.store.get(ws_id) or {}
    if not rec.get("egressType"):
        return False
    info = derive_for(ctx, ws_id)
    install_rules(ctx, ws_id, rec)
    try:
        for path in (info["egressConf"], _unit_path(info), _socket_path(info)):
            if not ctx.files.is_regular_file(path):
                _fail()
        account_uid(ctx, ws_id, create=True)
        if rec.get("egressType") == config.EGRESS_MIHOMO:
            # 上游是这一套的 Mihomo：配置按现在的选择生成好，先起它（钉死表在里面装上）
            mihomo.start(ctx, ws_id)
        install_host_rules(ctx)
        # 套接字（在这一套的命名空间里监听）和转发程序（在服务器的网络里）一起起
        _run(ctx.runner, [config.BIN["systemctl"], "start", info["egressSocket"], info["egressUnit"]], timeout=60)
        deadline = ctx.monotonic() + _LISTEN_WAIT_SECONDS
        while not _listening(ctx, info):
            if ctx.monotonic() >= deadline:
                _fail()
            ctx.sleep(1)
        # 开机时也要先于工作区起来（单元里 Before= 了工作区的几个单元；它 Requires= 套接字，套接字跟着起）
        _run(ctx.runner, [config.BIN["systemctl"], "enable", info["egressUnit"]], timeout=30)
    except CtlError:
        return True
    return False


def stop_forwarder(ctx, ws_id):
    """stop 用：停转发程序和它的套接字（规则留着，命名空间还在，没有空窗）。套接字也要停：不然停着的套里还有进程
    （文件通道）连网，会把转发程序又「激活」起来。没配代理的套什么都不做。"""
    rec = ctx.store.get(ws_id) or {}
    if not rec.get("egressType"):
        return
    info = derive(ws_id)
    _run(ctx.runner, [config.BIN["systemctl"], "stop", info["egressSocket"], info["egressUnit"]], timeout=60, ok=(0, 5))
    if rec.get("egressType") == config.EGRESS_MIHOMO:
        mihomo.stop(ctx, info)


# 转发程序用 sd_notify 的 STATUS= 告诉 systemd 的那一行。固定形状；不符合就当没有（不信任它的内容）。
_NUM = r"\d{1,12}"
_STATUS_RE = re.compile(
    r"egress ok=([01]) ms=(\d{1,7}) at=(%s) n=(\d{1,9}) fails=(\d{1,6}) kind=(connect|handshake|auth|refused|dns|timeout|-) "
    r"h=((?:\d{1,7}|x)(?:,(?:\d{1,7}|x)){0,9}|-)" % _NUM,
    re.ASCII,
)


def parse_health(text):
    """StatusText → {ok, ms, at, n, fails, kind, history}。形状不对返回 None。ms=0 表示没有（还没测通过）。"""
    match = _STATUS_RE.fullmatch(text or "")
    if not match:
        return None
    ok, ms, at, n, fails, kind, history = match.groups()
    return {
        "ok": ok == "1",
        "ms": int(ms) or None,
        "at": int(at),
        "n": int(n),
        "fails": int(fails),
        "kind": None if kind == "-" else kind,
        "history": [] if history == "-" else [None if item == "x" else int(item) for item in history.split(",")],
    }


def _show(ctx, unit):
    res = ctx.runner.run([
        config.BIN["systemctl"], "show", unit, "-p", "ActiveState", "-p", "SubState", "-p", "StatusText", "-p", "NRestarts",
        "--no-pager",
    ], timeout=15)
    out = {}
    if res.returncode == 0:
        for line in res.stdout.splitlines():
            key, sep, value = line.partition("=")
            if sep:
                out[key.strip()] = value.strip()
    return out


def status(ctx, rec, info):
    """status 用：摘要、转发程序的现场、上游代理的健康（延迟）。账号口令不在里面。"""
    out = summary(rec)
    if rec.get("egressPending"):
        out["pending"] = True
    if not out["configured"]:
        out.update({"unit": None, "ok": False, "health": None, "guard": None, "restarts": None})
        return out
    shown = _show(ctx, info["egressUnit"])
    active = shown.get("ActiveState") == "active" and shown.get("SubState") == "running"
    out["unit"] = {"active": shown.get("ActiveState") or "unknown", "sub": shown.get("SubState") or "unknown"}
    out["ok"] = bool(active and _listening(ctx, info))
    out["health"] = parse_health(shown.get("StatusText")) if active else None
    # 转发程序自己重启过几次（崩了、看门狗、内存超限；这一套启动时清零）。每次重启，这一套正在用的连接都会断一下：
    # 网速时断时续时，看它就知道是不是隔离区这边的原因
    restarts = shown.get("NRestarts", "")
    out["restarts"] = int(restarts) if restarts.isdigit() and len(restarts) <= 9 else None
    # 断网保护（规则）在不在：True 在、False 不在（fw-compat 半分钟内补上）、None 还没有命名空间
    out["guard"] = guard_state(ctx, rec, info)
    if rec.get("egressType") == config.EGRESS_MIHOMO:
        out["mihomo"] = mihomo.status(ctx, rec, info)
        if out["health"] and (out["mihomo"]["reason"] or not out["mihomo"]["effective"]
                              or not mihomo.current_health(ctx, info["id"], out["health"])):
            out["health"] = None
    return out


_TEST_WAIT_SECONDS = 25  # 一次探测最坏要走完两种 DNS 走法的超时


def test_egress(cmd, ctx):
    """立即测一次这一套的上游代理：让转发程序马上经上游做一次真实的 DNS 往返，等新结果出来再返回延迟。

    不要求工作区在运行，但转发程序要在跑。没在跑就如实说，不当成错误。"""
    deadline = ctx.monotonic() + _TEST_WAIT_SECONDS
    ws_id = cmd.ws_id
    rec = ctx.store.get(ws_id)
    if rec is None:
        raise CtlError(errors.NOT_FOUND, "状态", "编号不存在")
    if not rec.get("egressType"):
        raise CtlError(errors.PRECONDITION, STEP, "这一套没有配置代理出口")
    info = derive_for(ctx, ws_id)
    shown = _show(ctx, info["egressUnit"])
    if not (shown.get("ActiveState") == "active" and shown.get("SubState") == "running"):
        return {"id": ws_id, "forwarder": False, "health": None, "timedOut": False}
    before = parse_health(shown.get("StatusText"))
    seen = before["n"] if before else -1
    _run(ctx.runner, [config.BIN["systemctl"], "kill", "--kill-who=main", "--signal=SIGUSR1", info["egressUnit"]], timeout=15)
    latest = before
    if rec.get("egressType") == config.EGRESS_MIHOMO and not mihomo.current_health(ctx, ws_id, before):
        latest = None
    while True:
        latest = parse_health(_show(ctx, info["egressUnit"]).get("StatusText")) or latest
        if latest and latest["n"] > seen:
            return {"id": ws_id, "forwarder": True, "health": latest, "timedOut": False}
        if ctx.monotonic() >= deadline:
            return {"id": ws_id, "forwarder": True, "health": latest, "timedOut": True}
        ctx.sleep(1)
