"""白名单端口（设计 34）：管理员给某一套指定几个端口，主机上每个端口一个转发单元（wsNN-open-P.service），
把 127.0.0.1:P 转到这一套自己的命名空间地址 nsIp:P。管理员电脑经隧道接到主机的 127.0.0.1:P，用这一套的专用浏览器打开。

- 白名单记在 state.json 这一套的记录里（openPorts），只有 set-open-ports 改它；隔离区里的程序读不到也写不了（root 的文件）。
- 目标永远是 derive(ws_id)["nsIp"]，命令不接受目标参数。
- 端口校验（check_port）是唯一的标准：特权端口、系统自己的端口、Chrome 不让打开的端口、别的套已经用了的、主机上已经有程序在听的，一律拒绝。
- 主机 127.0.0.1:P 上的监听者必须正好是这个单元的主进程（状态 listening）；不是就是 conflict：
  转发起不来时那个端口上是别的主机程序，接通隧道就等于让工作区页面访问主机服务，所以安装面板和连接脚本只开 listening 的。
"""

import json
import os
import re

from . import config, errors, inventory, render
from .errors import CtlError
from .runner import UnmanagedFile
from .state import derive

STEP = "白名单端口"
_SSH_DEFAULT = 22


def unit_name(ws_id, port):
    return "%s-open-%d.service" % (ws_id, port)


def _unit_path(ws_id, port):
    return os.path.join(config.SYSTEMD_DIR, unit_name(ws_id, port))


_UNIT_RE = re.compile(r"(ws0[1-8])-open-([1-9][0-9]{3,4})\.service", re.ASCII)


def _fail(message="这一步失败"):
    raise CtlError(errors.STEP_FAILED, STEP, message)


def _pre(message):
    raise CtlError(errors.PRECONDITION, STEP, message)


def _ssh_port(files):
    """管理服务的配置里记着这台服务器的 SSH 端口；读不到就只按 22 算（22 本来也是特权端口）。"""
    text = files.read_text(config.MGR_CONFIG_FILE)
    try:
        port = json.loads(text).get("sshPort") if text else None
    except (ValueError, AttributeError):
        port = None
    return port if type(port) is int and 1 <= port <= 65535 else _SSH_DEFAULT


def reserved_reason(port, ssh_port=_SSH_DEFAULT):
    """端口本身能不能进白名单（不看主机现场）。能用返回 None，不能用返回原因。"""
    if type(port) is not int or not (1 <= port <= 65535):
        return "端口要是 1024 到 65535 的整数"
    if port < config.OPEN_PORT_MIN:
        return "%d 是特权端口（小于 1024）" % port
    if port in (ssh_port, _SSH_DEFAULT):
        return "%d 是这台服务器的 SSH 端口" % port
    for low, high, what in config.OPEN_PORT_RESERVED:
        if low <= port <= high:
            return "%d 是系统自己的端口（%s）" % (port, what)
    if port in config.CHROME_UNSAFE_PORTS:
        return "%d 是浏览器不让打开的端口" % port
    return None


_NAME_CHAR = "0-9A-Za-z\u4e00-\u9fff"
_NAME_RE = re.compile(r"[%s](?:[%s _.\-]{0,%d}[%s])?" % (_NAME_CHAR, _NAME_CHAR, config.OPEN_PORT_NAME_MAX - 2, _NAME_CHAR))


def name_ok(name):
    """别名能不能用：1 到 OPEN_PORT_NAME_MAX 个字，字符见 config.OPEN_PORT_NAME_MAX 的说明。"""
    return isinstance(name, str) and _NAME_RE.fullmatch(name) is not None


def parse_full(text):
    """{"ports":[18765], "names":{"18765":"SDW"}}：端口是整数、升序、不重复、最多 OPEN_PORTS_PER_WS 个，空数组是清空；
    names 可以不带，带了只能给 ports 里的端口起名（键是端口的十进制写法）。返回 (ports, names)。"""
    if not isinstance(text, str) or not text.strip():
        _pre("请求不合法")
    try:
        doc = json.loads(text)
    except ValueError:
        _pre("请求不合法")
    if not isinstance(doc, dict) or "ports" not in doc or not set(doc) <= {"ports", "names"}:
        _pre("请求不合法")
    ports = doc["ports"]
    if not isinstance(ports, list) or any(type(p) is not int for p in ports):
        _pre("请求不合法")
    if len(ports) > config.OPEN_PORTS_PER_WS:
        _pre("每套最多 %d 个白名单端口" % config.OPEN_PORTS_PER_WS)
    if ports != sorted(set(ports)):
        _pre("端口要按从小到大写、不能重复")
    names = doc.get("names", {})
    if not isinstance(names, dict):
        _pre("请求不合法")
    keys = {str(p) for p in ports}
    for key, name in names.items():
        if key not in keys:
            _pre("别名只能给这一套白名单里的端口起")
        if not name_ok(name):
            _pre("别名最多 %d 个字，只能用字母、数字、汉字和中间的空格 - _ ." % config.OPEN_PORT_NAME_MAX)
    return ports, {key: names[key] for key in sorted(names, key=int)}


def parse_request(text):
    return parse_full(text)[0]


def _host_rows(ctx, with_pids=False):
    res = ctx.runner.run([config.BIN["ss"], "-Hltnp" if with_pids else "-Hltn"], timeout=15)
    if res.returncode != 0:
        _fail()
    return inventory.parse_listeners(res.stdout)


def _show(ctx, unit):
    from .lifecycle import systemctl_show  # lifecycle 也用本模块，晚一点导入
    return systemctl_show(ctx.runner, unit)


def _own_listener(info, rows):
    from .lifecycle import _proxy_ok
    return _proxy_ok(info, rows)


def check_ports(ctx, ws_id, ports):
    """逐个检查要加进白名单的端口（已经在这一套白名单里的不再看主机现场：它的监听就是我们的转发）。"""
    ssh_port = _ssh_port(ctx.files)
    rec = ctx.store.get(ws_id) or {}
    current = set(rec.get("openPorts") or [])
    taken = {}
    total = 0
    for other_id, other in ctx.store.records().items():
        if other_id == ws_id or other["state"] == "destroyed":
            continue
        for p in other.get("openPorts") or []:
            taken[p] = other_id
            total += 1
    if total + len(ports) > config.OPEN_PORTS_PER_HOST:
        _pre("整台服务器最多 %d 个白名单端口" % config.OPEN_PORTS_PER_HOST)
    new = [p for p in ports if p not in current]
    rows = _host_rows(ctx) if new else []
    for port in ports:
        reason = reserved_reason(port, ssh_port)
        if reason:
            _pre(reason)
        if port in taken:
            _pre("%d 已经是 %s 的白名单端口" % (port, taken[port]))
        if port in new and any(row[1] == port for row in rows):
            _pre("服务器上已经有程序在听 %d，换一个端口" % port)


def unit_text(ctx, rec, port):
    template = render._load(ctx.template_dir, config.OPEN_UNIT_TEMPLATE)
    template = template.replace("OPENTCP", str(port))
    return render.render_text(template, rec["id"], rec["port"], rec.get("cpus"), rec.get("memoryMB"), user=rec["user"])


def _systemctl(ctx, *args, ok=(0,), timeout=60):
    res = ctx.runner.run([config.BIN["systemctl"], *args], timeout=timeout)
    if res.returncode not in ok:
        _fail()
    return res


def present_units(ctx, ws_id):
    """systemd 目录里这一套已有的白名单单元：{端口: 文件名}。"""
    found = {}
    for name in ctx.files.listdir(config.SYSTEMD_DIR):
        m = _UNIT_RE.fullmatch(name)
        if m and m.group(1) == ws_id:
            found[int(m.group(2))] = name
    return found


def _drop(ctx, ws_id, port):
    unit = unit_name(ws_id, port)
    _systemctl(ctx, "stop", unit, ok=(0, 5))
    _systemctl(ctx, "disable", unit, ok=(0, 1, 5))
    try:
        ctx.files.remove_managed(_unit_path(ws_id, port))
    except UnmanagedFile:
        raise CtlError(errors.STEP_FAILED, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖")
    except OSError:
        _fail()


def reconcile(ctx, ws_id, start=None):
    """单元文件和记录一致：记录里有的写好并 enable（这一套运行中就启动），记录里没有的停掉删掉。
    start=None 时按记录的状态（running 才启动）。返回 [{"port", "state"}]。"""
    rec = ctx.store.get(ws_id)
    if rec is None:
        raise CtlError(errors.NOT_FOUND, "状态", "编号不存在")
    wanted = list(rec.get("openPorts") or [])
    if rec["state"] == "destroyed":
        wanted = []
    have = present_units(ctx, ws_id)
    changed = False
    for port in sorted(set(have) - set(wanted)):
        _drop(ctx, ws_id, port)
        changed = True
    for port in wanted:
        path = _unit_path(ws_id, port)
        text = unit_text(ctx, rec, port)
        if ctx.files.read_text(path) != text:
            try:
                ctx.files.write_managed(path, text, 0o644)
            except UnmanagedFile:
                raise CtlError(errors.STEP_FAILED, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖")
            except OSError:
                _fail()
            changed = True
    if changed:
        _systemctl(ctx, "daemon-reload")
    running = rec["state"] == "running" if start is None else start
    if wanted:
        units = [unit_name(ws_id, p) for p in wanted]
        _systemctl(ctx, "enable", *units, timeout=30)
        if running:
            for unit in units:
                # 一个起不来（端口被别的程序抢了）不影响别的，也不影响工作区本身：状态里是 conflict
                ctx.runner.run([config.BIN["systemctl"], "restart" if changed else "start", unit], timeout=30)
    return status(ctx, rec, wait=running)


def port_state(ctx, ws_id, port, rows):
    """一个白名单端口现在怎么样：listening（主机上正好是这个单元在听）、conflict（别的程序占着）、stopped、failed。"""
    unit = unit_name(ws_id, port)
    shown = _show(ctx, unit)
    mine = [row for row in rows if row[1] == port]
    active = shown.get("ActiveState") == "active" and shown.get("SubState") == "running"
    if active and _own_listener(shown, mine):
        return "listening"
    if mine:
        return "conflict"
    if shown.get("ActiveState") == "failed":
        return "failed"
    return "stopped"


def status(ctx, rec, wait=False):
    """记录里每个白名单端口的现场。wait：刚启动过，等转发程序开始监听（最多 5 秒）。"""
    ports = list(rec.get("openPorts") or [])
    if not ports:
        return []
    deadline = ctx.monotonic() + (5 if wait else 0)
    while True:
        rows = _host_rows(ctx, with_pids=True)
        out = [{"port": p, "state": port_state(ctx, rec["id"], p, rows)} for p in ports]
        if not wait or all(item["state"] != "stopped" for item in out) or ctx.monotonic() >= deadline:
            return out
        ctx.sleep(1)


def stop(ctx, ws_id):
    """stop 用：停掉这一套的白名单转发（单元文件和 enable 留着，下次 start 随 wsNN.service 起来）。"""
    for port in present_units(ctx, ws_id):
        ctx.runner.run([config.BIN["systemctl"], "stop", unit_name(ws_id, port)], timeout=60)


def set_open_ports(cmd, ctx):
    ws_id = cmd.ws_id
    rec = ctx.store.get(ws_id)
    if rec is None:
        raise CtlError(errors.NOT_FOUND, "状态", "编号不存在")
    if rec["state"] not in ("running", "stopped", "failed"):
        _pre("这一套正在创建、启动、停止或拆除，等它做完再改")
    ports, names = parse_full(ctx.read_request(config.OPEN_REQUEST_BYTES))
    with ctx.store.id_lock(ws_id):
        with ctx.store.open_ports_lock():
            check_ports(ctx, ws_id, ports)
            before = list(rec.get("openPorts") or [])
            before_names = dict(rec.get("openPortNames") or {})
            ctx.store.set_open_ports(ws_id, ports, names)
        try:
            items = reconcile(ctx, ws_id)
        except CtlError:
            # 单元没写成：记录退回去，不留「记着有、实际没有」的白名单
            ctx.store.set_open_ports(ws_id, before, before_names)
            try:
                reconcile(ctx, ws_id)
            except CtlError:
                pass
            raise
    return {"id": ws_id, "openPorts": items, "openPortNames": names}


def list_all(cmd, ctx):
    """open-ports-list：每一套（没拆除、有白名单的）的工作区端口和白名单端口的现场。只读。
    安装面板（root 的 SSH）和管理服务（sudo）都从这里取：隧道和专用浏览器只认 listening 的端口。"""
    out = []
    for ws_id, rec in sorted(ctx.store.records().items()):
        if rec["state"] == "destroyed" or not rec.get("openPorts"):
            continue
        out.append({"id": ws_id, "port": rec["port"], "openPorts": status(ctx, rec)})
    return {"workspaces": out}
