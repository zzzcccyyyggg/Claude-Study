"""Orca 运行程序的更新（管理页面上的「更新 Orca」，管理员 2026-12-07：「在隔离区上，放个更新 orca 的入口」）。

/usr/bin/orca-ide 是整台服务器共用的一份（install-orca-runtime.sh 装的 orca-ide 包），每套工作区、通讯区的 wsNN.service
都跑它。正在跑的 Orca 用的文件被换掉会出怪问题，所以管理员选的做法是：
  1. 先下载并核对新版（install-orca-runtime.sh --fetch，放进 /var/tmp），这一步不打扰任何人，失败了什么都不动；
  2. 停掉运行中各套的 Orca：只停工作区服务和它的转发（和 stop 里同样的两个单元），桌面、网络、文件通道都不动；
  3. 装新版（install-orca-runtime.sh --want，用第 1 步下好的文件，不再联网）；
  4. 把第 2 步停掉的再起来（和 start 里同一段 start_service_and_proxy：环境变量、端口、转发都检查）。
中断一两分钟；终端里正在跑的智能体会断。装失败了也照样做第 4 步（旧版还在，或者 apt 停在半路，都要让各套先起来）。

- orca-runtime status：已装的版本、GitHub 上最新的正式版（查到的记 30 分钟，查不到的记 5 分钟，记在 root 的状态目录里）、
  运行中的套、其中要重启 Orca 才用得上新版的套（stale）、更新任务的进度（单元的状态，和它在日志里
  [orca-update] / [orca-runtime] 开头的最后几行）。
- orca-runtime update：现查一次最新版，比已装的新才做。记下这次要装哪一版（ORCA_JOB），起 workspace-orca-update.service
  （--no-block），马上返回。同一时间只有一个。
- orca-runtime run：只由那个单元以 root 执行（sudoers 里没有）：上面四步。
- orca-runtime restart-stale：只由 setup.sh 以 root 执行（sudoers 里没有）。用安装面板升级服务器时，第 6 步把 Orca 换成了新版，
  但运行中各套的 Orca 还是换包前起来的旧进程：程序文件已被删掉，按需加载的文件却是新版的，新旧混着跑（2026-12-07 真机：
  升到 1.4.297 之后，ws01 里的 Orca 还是 1.4.249，聊天里一直说反重力「未安装」，终端里 agy 却能用）。这一步先把没拆除的套的
  主单元（wsNN.service）换成现在的模板（PATH 里要有这一套装智能体的两个目录），再找出运行中、Orca 换了版本或者 PATH 还是旧的套，
  逐个停下再起来（和上面第 2、4 步同样的做法）；两样都是新的套不动。
"""

import json
import os
import re
import sys

from . import config, errors, hoststatus, lifecycle
from .errors import CtlError
from .runner import UnmanagedFile
from .state import derive_for

STEP = "Orca 更新"
SCRIPT = config.LIB_DIR + "/orca/install-orca-runtime.sh"
BASH = "/bin/bash"
UNIT = "workspace-orca-update.service"
CTL_BIN = "/usr/local/sbin/workspace-ctl"
LATEST_NAME = "orca-latest.json"
JOB_NAME = "orca-update.json"
LATEST_OK_SECONDS = 30 * 60
LATEST_FAIL_SECONDS = 5 * 60
_VERSION_RE = re.compile(r"[0-9]{1,6}(?:\.[0-9]{1,6}){1,3}\Z")
_DPKG_VERSION_RE = re.compile(r"[0-9A-Za-z.+:~-]{1,60}\Z")
_SHA_RE = re.compile(r"[0-9a-f]{64}\Z")
_LINE_PREFIXES = ("[orca-update] ", "[orca-runtime] ")
_MAX_LINES = 12
# 主服务停不下来、转发起回来以后核实入口：Orca 本来就在跑，不用像启动时那样等 90 秒
_ENTRY_WAIT_SECONDS = 10
# 下载约 200 MB、apt 装依赖最多等 10 分钟锁：每一步给足半小时，单元自己的超时是 2 小时
_SCRIPT_TIMEOUT = 1800
# install-orca-runtime.sh 的 APP：orca-ide 包装在这里，/usr/bin/orca-ide 最后跑的是这里面的程序
APP_DIR = "/opt/Orca/"
# 进程正在跑的程序文件被删掉（dpkg 换包时用新文件改名盖过去）后，内核在 /proc/<pid>/exe 的目标后面加这一段
_DELETED_SUFFIX = " (deleted)"


def _say(ctx, text):
    """写进单元的日志（journal），status 从那里读进度。"""
    out = ctx.out or sys.stdout
    out.write("[orca-update] %s\n" % text)
    out.flush()


def _version_key(text):
    m = re.match(r"[0-9]{1,6}(?:\.[0-9]{1,6}){0,3}", text or "")
    return tuple(int(p) for p in m.group(0).split(".")) if m else None


def newer(a, b):
    """a 比 b 新（按数字逐段比；看不懂的当不新）。"""
    ka, kb = _version_key(a), _version_key(b)
    if ka is None or kb is None:
        return False
    n = max(len(ka), len(kb))
    return ka + (0,) * (n - len(ka)) > kb + (0,) * (n - len(kb))


def installed(ctx):
    res = ctx.runner.run([config.BIN["dpkg-query"], "-W", "-f=${Version}", "orca-ide"], timeout=15)
    value = res.stdout.strip() if res.returncode == 0 else ""
    return value if _DPKG_VERSION_RE.fullmatch(value) else None


def _read_json(ctx, name):
    text = ctx.files.read_text(os.path.join(config.STATE_DIR, name), limit=4096)
    if not text:
        return None
    try:
        value = json.loads(text)
    except ValueError:
        return None
    return value if isinstance(value, dict) else None


def _write_json(ctx, name, value):
    data = json.dumps(value, ensure_ascii=False, sort_keys=True).encode("utf-8")
    ctx.files.write_atomic(config.STATE_DIR, name, data, 0o600)


def _ask_github(ctx):
    """install-orca-runtime.sh --latest（规则只写在脚本里一处）。返回 (版本, SHA256) 或 None。"""
    res = ctx.runner.run([BASH, SCRIPT, "--latest"], timeout=90)
    if res.returncode != 0:
        return None
    values = {}
    for line in res.stdout.splitlines():
        key, sep, val = line.partition("=")
        if sep:
            values[key.strip()] = val.strip()
    v, h = values.get("version", ""), values.get("sha256", "")
    return (v, h) if _VERSION_RE.fullmatch(v) and _SHA_RE.fullmatch(h) else None


def latest(ctx, refresh=False):
    """GitHub 上最新的正式版 {version, sha256, checkedAt}；查不到 version 是 None。先看缓存。"""
    now = int(ctx.clock())
    cached = _read_json(ctx, LATEST_NAME)
    if cached and not refresh and isinstance(cached.get("at"), int):
        ok = isinstance(cached.get("version"), str) and _VERSION_RE.fullmatch(cached["version"]) \
            and isinstance(cached.get("sha256"), str) and _SHA_RE.fullmatch(cached["sha256"])
        age = now - cached["at"]
        if 0 <= age < (LATEST_OK_SECONDS if ok else LATEST_FAIL_SECONDS):
            return {"version": cached["version"] if ok else None, "sha256": cached["sha256"] if ok else None,
                    "checkedAt": cached["at"]}
    found = _ask_github(ctx)
    value = {"at": now, "version": found[0] if found else None, "sha256": found[1] if found else None}
    try:
        _write_json(ctx, LATEST_NAME, value)
    except OSError:
        pass
    return {"version": value["version"], "sha256": value["sha256"], "checkedAt": now}


def _unit_show(ctx):
    res = ctx.runner.run([config.BIN["systemctl"], "show", UNIT, "-p", "ActiveState", "-p", "Result",
                          "-p", "LoadState", "--no-pager"], timeout=15)
    info = {}
    for line in res.stdout.splitlines() if res.returncode == 0 else ():
        key, sep, val = line.partition("=")
        if sep:
            info[key.strip()] = val.strip()
    return info


def _active(info):
    return info.get("ActiveState") in ("active", "activating", "reloading", "deactivating")


def _lines(ctx, since):
    res = ctx.runner.run([config.BIN["journalctl"], "-u", UNIT, "--since", "@%d" % since, "-o", "cat",
                          "--no-pager", "-n", "400"], timeout=20)
    out = []
    for raw in res.stdout.splitlines() if res.returncode == 0 else ():
        line = "".join(ch for ch in raw if ch.isprintable())[:300]
        if line.startswith(_LINE_PREFIXES):
            out.append(line)
    return out[-_MAX_LINES:]


def _job_view(ctx):
    job = _read_job(ctx)
    if job is None:
        return None
    info = _unit_show(ctx)
    if _active(info):
        state = "running"
    elif info.get("Result") == "success" and info.get("ActiveState") == "inactive":
        state = "done"
    else:
        state = "failed"
    return {"state": state, "from": job.get("from"), "to": job["to"], "startedAt": job["startedAt"],
            "restart": job.get("restart", []), "lines": _lines(ctx, job["startedAt"])}


def _read_job(ctx):
    job = _read_json(ctx, JOB_NAME)
    if not job:
        return None
    to, sha, started = job.get("to"), job.get("sha256"), job.get("startedAt")
    if not (isinstance(to, str) and _VERSION_RE.fullmatch(to) and isinstance(sha, str) and _SHA_RE.fullmatch(sha)
            and isinstance(started, int)):
        return None
    frm = job.get("from")
    restart = job.get("restart")
    return {"to": to, "sha256": sha, "startedAt": started,
            "from": frm if isinstance(frm, str) and _DPKG_VERSION_RE.fullmatch(frm) else None,
            "restart": [w for w in restart if isinstance(w, str) and re.fullmatch(r"ws0[1-8]", w)]
            if isinstance(restart, list) else []}


def status(cmd, ctx):
    """orca-runtime status：只读（除了写最新版的缓存）。更新进行中不去问 GitHub。"""
    job = _job_view(ctx)
    have = installed(ctx)
    if job and job["state"] == "running":
        cached = _read_json(ctx, LATEST_NAME) or {}
        v = cached.get("version") if isinstance(cached.get("version"), str) else None
        found = {"version": v if v and _VERSION_RE.fullmatch(v) else None,
                 "checkedAt": cached.get("at") if isinstance(cached.get("at"), int) else None}
    else:
        found = latest(ctx)
    return {
        "installed": have,
        "latest": found["version"],
        "checkedAt": found["checkedAt"],
        "newer": bool(found["version"] and (have is None or newer(found["version"], have))),
        "running": hoststatus.running_ids(ctx.runner),
        # 运行中、Orca 还是换版本（或改服务单元）之前起来的套：详情里提示「重启这一套后才用上」。更新进行中不看
        "stale": [] if job and job["state"] == "running" else stale_running(ctx),
        "job": job,
        "ready": ctx.files.is_executable_file(SCRIPT),
    }


def _write_unit(ctx):
    path = os.path.join(config.SYSTEMD_DIR, UNIT)
    text = ctx.files.read_text(os.path.join(ctx.template_dir, UNIT))
    if not text:
        raise CtlError(errors.STEP_FAILED, STEP, "缺少更新单元的模板，先用安装面板重新安装一次")
    if ctx.files.read_text(path) == text:
        return
    try:
        ctx.files.write_managed(path, text, 0o644)
    except UnmanagedFile:
        raise CtlError(errors.STEP_FAILED, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖")
    except OSError:
        raise CtlError(errors.STEP_FAILED, STEP, "写不了更新单元")
    lifecycle._run(ctx.runner, [config.BIN["systemctl"], "daemon-reload"], "重载 systemd", timeout=60)


def update(cmd, ctx):
    """orca-runtime update：起后台更新，马上返回。"""
    if not ctx.files.is_executable_file(SCRIPT):
        raise CtlError(errors.PRECONDITION, STEP, "服务器上还没有 Orca 更新脚本，先用安装面板把这台服务器重新安装一次")
    if _active(_unit_show(ctx)):
        raise CtlError(errors.BUSY, STEP, "正在更新 Orca，等它做完")
    have = installed(ctx)
    found = latest(ctx, refresh=True)
    if not found["version"]:
        raise CtlError(errors.STEP_FAILED, STEP,
                       "这台服务器查不到 GitHub 上 Orca 的最新版（连不上 api.github.com）。"
                       "可以在安装面板里重新安装：面板会在你的电脑上查好、下载好再传上来")
    if have and not newer(found["version"], have):
        raise CtlError(errors.PRECONDITION, STEP, "已经是最新版 %s" % have)
    running = hoststatus.running_ids(ctx.runner)
    job = {"to": found["version"], "sha256": found["sha256"], "from": have, "startedAt": int(ctx.clock()),
           "restart": running}
    try:
        _write_json(ctx, JOB_NAME, job)
    except OSError:
        raise CtlError(errors.STEP_FAILED, STEP, "记不下这次要装的版本")
    _write_unit(ctx)
    # 上一次失败的单元留着 failed 状态；清掉再起，不然 status 读到的是上一次的结果
    ctx.runner.run([config.BIN["systemctl"], "reset-failed", UNIT], timeout=15)
    lifecycle._run(ctx.runner, [config.BIN["systemctl"], "start", "--no-block", UNIT], "启动更新", timeout=30)
    return {"started": True, "from": have, "to": found["version"], "restart": running}


def _pause(ctx, ws_id):
    """停这一套的 Orca：工作区服务和它的转发（stop 里的同样两个单元），别的不动。没在运行返回 False。"""
    with ctx.store.id_lock(ws_id):
        rec = ctx.store.get(ws_id)
        if rec is None or rec.get("state") != "running":
            return False
        _net, svc_unit, proxy_unit = derive_for(ctx, ws_id)["units"]
        try:
            lifecycle._run(ctx.runner, [config.BIN["systemctl"], "stop", proxy_unit], "停止转发", timeout=60, ok=(0, 5))
        except CtlError:
            raise _not_paused(ctx, ws_id, rec["port"], proxy_unit, "转发停不下来", restart_proxy=False)
        try:
            lifecycle._run(ctx.runner, [config.BIN["systemctl"], "stop", svc_unit], "停止服务", timeout=60, ok=(0, 5))
        except CtlError:
            # 转发已经停了、主服务没停下来：这一套不会进「重新启动」的名单，转发得在这里起回来，
            # 不然它的 Orca 还在跑、端口却没人转发，用户连不上（技术评估 R02）
            raise _not_paused(ctx, ws_id, rec["port"], proxy_unit, "Orca 停不下来", restart_proxy=True)
    return True


def _not_paused(ctx, ws_id, port, proxy_unit, what, restart_proxy):
    """这一套没停下来，不换版本。入口要核实过（命名空间里 Orca 在监听、转发只在 127.0.0.1 上、是转发单元自己的进程）
    才说照常能用（复审 R02：systemctl start 返回 0 不等于连得上）。返回要抛的错误，message 就是给管理员的处理办法。"""
    try:
        if restart_proxy:
            lifecycle._run(ctx.runner, [config.BIN["systemctl"], "start", proxy_unit], "转发", timeout=30)
        lifecycle._check_port(ctx, derive_for(ctx, ws_id), port, wait=_ENTRY_WAIT_SECONDS)
        lifecycle._check_proxy(ctx, proxy_unit, port)
    except CtlError:
        return CtlError(errors.STEP_FAILED, "停止服务", "%s，现在连不上：在管理页面里把它停止再启动" % what)
    return CtlError(errors.STEP_FAILED, "停止服务",
                    "%s，没有换版本；%s端口核对过，照常能用。想用上新版：在管理页面里把它停止再启动"
                    % (what, "转发已恢复、" if restart_proxy else ""))


def _resume(ctx, ws_id):
    with ctx.store.id_lock(ws_id):
        rec = ctx.store.get(ws_id)
        if rec is None or rec.get("state") != "running":
            return
        lifecycle.start_service_and_proxy(ctx, ws_id, rec["port"])


def run(cmd, ctx):
    """orca-runtime run：workspace-orca-update.service 里执行的四步。"""
    job = _read_job(ctx)
    if job is None:
        raise CtlError(errors.PRECONDITION, STEP, "没有要做的更新")
    to, sha = job["to"], job["sha256"]
    stream = getattr(ctx.runner, "stream", ctx.runner.run)

    _say(ctx, "第 1/4 步：下载并核对 Orca %s（这一步不打扰任何人）" % to)
    if stream([BASH, SCRIPT, "--fetch", "--want", to, sha], timeout=_SCRIPT_TIMEOUT).returncode != 0:
        _say(ctx, "没有拿到新版，什么都没有动（原因见上面一行）")
        raise CtlError(errors.STEP_FAILED, STEP, "下载新版没有成功")

    ids = hoststatus.running_ids(ctx.runner)
    _say(ctx, "第 2/4 步：停下运行中各套的 Orca：%s" % ("、".join(ids) if ids else "没有运行中的"))
    paused, problems = [], []
    for ws_id in ids:
        try:
            if _pause(ctx, ws_id):
                paused.append(ws_id)
        except CtlError as e:
            problems.append((ws_id, e.message))
            _say(ctx, "%s：%s。先跳过它" % (ws_id, e.message))

    _say(ctx, "第 3/4 步：安装 Orca %s" % to)
    ok = stream([BASH, SCRIPT, "--want", to, sha], timeout=_SCRIPT_TIMEOUT).returncode == 0
    if not ok:
        _say(ctx, "安装没有成功（原因见上面），下面照样把停下的 Orca 起来")

    _say(ctx, "第 4/4 步：重新启动：%s" % ("、".join(paused) if paused else "没有要启动的"))
    for ws_id in paused:
        try:
            _resume(ctx, ws_id)
        except CtlError as e:
            advice = "Orca 没起来（%s）：在管理页面里把它停止再启动" % e.message
            problems.append((ws_id, advice))
            _say(ctx, "%s：%s" % (ws_id, advice))
        # 一套一套起，免得几套同时做数据库和自检把机器压住
        ctx.sleep(1)

    now = installed(ctx)
    if ok and not problems:
        _say(ctx, "完成：Orca 现在是 %s" % now)
        return {"ok": True, "installed": now, "restarted": paused}
    _say(ctx, ("Orca 已经是 %s，但没有全部做完" % now) if ok else ("安装没有成功，Orca 还是 %s" % now))
    _summary(ctx, problems)
    raise CtlError(errors.STEP_FAILED, STEP, _short(problems) if problems else "安装没有成功")


def _summary(ctx, problems):
    """要管理员处理的套，每套一行写在日志最后（复审 R02：页面只显示最后 12 行，处理办法不能被后面的输出挤掉）。"""
    if not problems:
        return
    _say(ctx, "要你处理的 %d 套：" % len(problems))
    for ws_id, what in problems:
        _say(ctx, "%s：%s" % (ws_id, what))


def _short(problems):
    return "更新没有全部做完，%s 要处理（见最后几行）" % "、".join(ws_id for ws_id, _what in problems)


# 主单元按模板重写的套：和 compute.refresh_units 一样，拆除中、建到一半的不动
_REFRESH_STATES = ("running", "stopped", "failed")
_UNIT_PATH_RE = re.compile(r"^Environment=PATH=(\S+)$", re.M)


def _main_pid(ctx, ws_id):
    """工作区服务的主进程号；读不到返回 None。"""
    svc_unit = derive_for(ctx, ws_id)["units"][1]
    pid = lifecycle.systemctl_show(ctx.runner, svc_unit).get("MainPID", "")
    return int(pid) if pid.isdigit() and int(pid) > 1 else None


def runs_replaced_orca(ctx, pid):
    """这个进程是不是换包前起来的旧 Orca：跑的是 /opt/Orca 里已经被删掉的程序文件。读不了、不是 /opt/Orca 里的都当作不是。"""
    target = ctx.files.readlink("/proc/%d/exe" % pid) or ""
    return target.startswith(APP_DIR) and target.endswith(_DELETED_SUFFIX)


def _process_path(ctx, pid):
    """进程环境里的 PATH；读不到返回 None。"""
    blob = ctx.files.read_text("/proc/%d/environ" % pid)
    if blob is None:
        return None
    for item in blob.split("\0"):
        key, sep, value = item.partition("=")
        if sep and key == "PATH":
            return value
    return None


def _main_unit_text(ctx, ws_id, rec):
    """这一套的 wsNN.service 按现在的模板该是什么样；模板缺、记录不全返回 None。"""
    from . import render, resources
    try:
        return render.render_template(ctx.template_dir, "wsNN.service", ws_id, rec["port"], resources.cpus_of(rec),
                                      resources.memory_of(rec), user=rec.get("user"))
    except (CtlError, OSError, KeyError):
        return None


def _unit_path(text):
    m = _UNIT_PATH_RE.search(text or "")
    return m.group(1) if m else None


def stale_reason(ctx, ws_id, rec, wanted_path):
    """运行中的这一套要不要重启 Orca 才用得上新的：「Orca 换了版本」「服务单元改了」，不用是 None。只读。"""
    if rec is None or rec.get("state") != "running":
        return None
    pid = _main_pid(ctx, ws_id)
    if pid is None:
        return None
    if runs_replaced_orca(ctx, pid):
        return "Orca 换了版本"
    have = _process_path(ctx, pid)
    if wanted_path and have is not None and have != wanted_path:
        return "服务单元改了"
    return None


def stale_running(ctx):
    """运行中、要重启 Orca 才用得上新的套（status 给页面看）。只读：不写单元、不重启。"""
    out = []
    for ws_id in hoststatus.running_ids(ctx.runner):
        rec = ctx.store.get(ws_id)
        if rec is not None and stale_reason(ctx, ws_id, rec, _unit_path(_main_unit_text(ctx, ws_id, rec))):
            out.append(ws_id)
    return out


def refresh_main_unit(ctx, ws_id, rec):
    """这一套的 wsNN.service 按现在的模板重写（磁盘上有、内容不一样才写，和 compute.refresh_units 同一个做法）。
    返回 (写了没有, 模板里的 PATH)。写不了（模板缺、文件不是本系统的）不拦，返回 (False, None)。"""
    dest = os.path.join(config.SYSTEMD_DIR, derive_for(ctx, ws_id)["units"][1])
    text = _main_unit_text(ctx, ws_id, rec)
    if text is None:
        return False, None
    try:
        m = _UNIT_PATH_RE.search(text)
        current = ctx.files.read_text(dest)
        if current is None or current == text:
            return False, m.group(1) if m else None
        ctx.files.write_managed(dest, text, 0o644)
        return True, m.group(1) if m else None
    except (CtlError, UnmanagedFile, OSError, KeyError):
        return False, None


def restart_stale(cmd, ctx):
    """orca-runtime restart-stale：setup.sh 最后一步。主单元换成现在的模板，再把运行中、Orca 换了版本或者 PATH 还是旧的套
    逐个停下再起来。"""
    if _active(_unit_show(ctx)):
        raise CtlError(errors.BUSY, STEP, "管理页面上的「更新 Orca」正在做，它做完会自己重启各套")

    wanted_path, rewritten = {}, []
    for ws_id in sorted(ctx.store.records()):
        try:
            with ctx.store.id_lock(ws_id):
                rec = ctx.store.get(ws_id)
                if rec is None or rec.get("state") not in _REFRESH_STATES:
                    continue
                changed, path = refresh_main_unit(ctx, ws_id, rec)
        except CtlError:
            continue  # 这一套正在被别的操作占着：不动它的单元，也不重启它
        wanted_path[ws_id] = path
        if changed:
            rewritten.append(ws_id)
    if rewritten:
        _say(ctx, "按现在的模板重写了这些套的服务单元：%s" % "、".join(rewritten))
        lifecycle._run(ctx.runner, [config.BIN["systemctl"], "daemon-reload"], "重载 systemd", timeout=60)

    stale = []
    for ws_id in hoststatus.running_ids(ctx.runner):
        if ws_id not in wanted_path:
            continue
        why = stale_reason(ctx, ws_id, ctx.store.get(ws_id), wanted_path[ws_id])
        if why:
            stale.append((ws_id, why))
    if not stale:
        _say(ctx, "运行中各套的 Orca 都是现在装的这一版，服务单元也是新的，不用重启")
        return {"restarted": [], "rewritten": rewritten}

    _say(ctx, "这些套要重启 Orca 才能用上新的（终端里正在跑的智能体会中断）：%s"
         % "、".join("%s（%s）" % pair for pair in stale))
    restarted, problems = [], []
    for ws_id, _why in stale:
        try:
            if not _pause(ctx, ws_id):
                continue
        except CtlError as e:
            problems.append((ws_id, e.message))
            _say(ctx, "%s：%s。先跳过它" % (ws_id, e.message))
            continue
        try:
            _resume(ctx, ws_id)
            restarted.append(ws_id)
        except CtlError as e:
            advice = "Orca 没起来（%s）：在管理页面里把它停止再启动" % e.message
            problems.append((ws_id, advice))
            _say(ctx, "%s：%s" % (ws_id, advice))
        # 一套一套起，免得几套同时做数据库和自检把机器压住
        ctx.sleep(1)

    now = installed(ctx)
    if problems:
        _summary(ctx, problems)
        raise CtlError(errors.STEP_FAILED, STEP, "%s 的 Orca 没有重启成功，见最后几行" % "、".join(w for w, _a in problems))
    _say(ctx, "完成：%s 的 Orca 已重启，现在是 %s" % ("、".join(restarted) or "没有要重启的", now))
    return {"restarted": restarted, "rewritten": rewritten}
