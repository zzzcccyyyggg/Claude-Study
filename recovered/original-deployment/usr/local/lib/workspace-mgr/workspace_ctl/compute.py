"""本地算力站（设计 29）在主机上的一头：每套一个专用账号 wsNNc、配对文件、档位设置、断开、状态。

- 专用账号 wsNNc：没有密码、不能 sudo，登录 shell 是 /bin/sh（sshd 经它运行强制命令），但它的钥匙带 restrict 和
  command="compute-gate"，主机 sshd 的 Match User ws*c 又会强制 compute-gate，所以它只能跑网关。
- authorized_keys 放在 /etc/workspace-compute/keys/<账号>，root 的，账号自己改不了。里面有两种钥匙：
  一次性配对钥匙（带 expiry-time，只能跑 compute-gate --pair）和配对成功后登记的长期钥匙（只能跑 compute-gate）。
- 档位：/var/lib/workspace-compute/<套>/policy.json = {"server": 服务器上限, "set": 这一套的设置}，网关读它；
  这个文件 root 写、账号只读。读不到就是一档都不允许。
- region.json 只含同一套的时区、语言，属主 root、属组 wsNNc、0640。控制连接握手时和变更后发给已配对算力站。
- 一套最多 3 台（设计 29 十六，管理员 2026-12-01）：编号 1～3。钥匙文件里每台一行，注释写编号（1 号仍是 compute-station，
  老的配对不用重配；2、3 号是 compute-station-2、-3），有到期日的带 expiry-time。等配对记录、上次在线按号分开
  （1 号 pair.json、seen.json，2、3 号 pair-2.json、seen-2.json……）。这一套的模式（单 / 多）、各号的备注和到期日在
  stations.json；再投一份只读的到网关目录（root 写、组是这一套、0640），隔离区里的 pc 读它。
- 上次在线：/var/lib/workspace-compute/<套>/seen.json = {"lastOnline", "lastXfer"}，root 写（fw-compat 每 30 秒问一次在线的网关，
  见 record_seen）。网关写不了这里，电脑不在线时网关也不在，所以由 root 记。
- 私钥只出现在 pair-file 命令的输出里（面板经 SSH 取走，写进客户安装包），不进命令行参数、日志、状态文件。
  生成它用的临时文件在 /run/workspace-ctl，用完即删。所有失败只用固定文字，不转发外部命令的输出。
- 配对登记：网关以 wsNNc 运行，写不了 root 的钥匙文件（故意的）。它把电脑交上来的长期公钥写成
  /run/workspace-compute/<套>/pair-request.json，path 单元 workspace-compute-register@<套>.path 看到就以 root 运行
  register-key（不在 sudoers 里），这里把请求当不可信输入核对后登记，结果写回 pair-result.json 交给网关。
"""

import datetime
import json
import os
import re

from . import computeproto, config, errors, features, identity, residue, role
from .errors import CtlError, UsageError
from .files import parse_key
from .provision import _ensure_no_sudo, _passwd
from .runner import UnmanagedFile
from .state import derive_for

STEP = "本地算力站"
_FAIL = "这一步失败"
_HOST_RE = re.compile(r"^[A-Za-z0-9]([A-Za-z0-9.:-]{0,251}[A-Za-z0-9])?$", re.ASCII)
_ID_RE = re.compile(r"^[0-9a-f]{16}$", re.ASCII)
_NONCE_RE = re.compile(r"^[0-9a-f]{32}$", re.ASCII)
PAIR_HOST_KEY = "/etc/ssh/ssh_host_ed25519_key.pub"
STATION_KEY_KIND = "ssh-ed25519"  # 算力站生成的长期钥匙只收这一种


def _fail(message=_FAIL):
    raise CtlError(errors.STEP_FAILED, STEP, message)


def _pre(message):
    raise CtlError(errors.PRECONDITION, STEP, message)


def account(ws_id):
    return ws_id + "c"


SLOTS = (1, 2, 3)


def _suffix(slot):
    return "" if slot == 1 else "-%d" % slot


def station_comment(slot=1):
    return config.COMPUTE_STATION_COMMENT + _suffix(slot)


def station_slot(comment):
    """长期钥匙的注释 → 编号；不是长期钥匙返回 None。"""
    for slot in SLOTS:
        if comment == station_comment(slot):
            return slot
    return None


def paths(ws_id, slot=1):
    d = "%s/%s" % (config.COMPUTE_STATE_DIR, ws_id)
    sfx = _suffix(slot)
    return {"dir": d, "policy": d + "/policy.json", "region": d + "/region.json", "pair": d + "/pair%s.json" % sfx,
            "seen": d + "/seen%s.json" % sfx, "stations": d + "/stations.json",
            "keys": "%s/%s" % (config.COMPUTE_KEYS_DIR, account(ws_id)),
            "run": "%s/%s" % (config.COMPUTE_RUN_DIR, ws_id),
            "sock": "%s/%s/gate%s.sock" % (config.COMPUTE_RUN_DIR, ws_id, sfx),
            "published": "%s/%s/stations.json" % (config.COMPUTE_RUN_DIR, ws_id),
            "request": "%s/%s/pair-request.json" % (config.COMPUTE_RUN_DIR, ws_id),
            "result": "%s/%s/pair-result.json" % (config.COMPUTE_RUN_DIR, ws_id)}


def register_unit(ws_id):
    return config.COMPUTE_REGISTER_UNIT % ws_id


# ---------------------------------------------------------------- 检查和请求

def _record(ctx, ws_id):
    rec = ctx.store.get(ws_id)
    if rec is None:
        raise CtlError(errors.NOT_FOUND, "状态", "编号不存在")
    if role.is_comm(rec):
        _pre("通讯区没有本地算力站")
    if rec["state"] in ("destroying", "destroyed"):
        _pre("这一套已经拆除或正在拆除")
    return rec


def _server_features(ctx):
    return features.read_compute(ctx.files)


def _need_enabled(ctx):
    feats = _server_features(ctx)
    if not feats["enabled"]:
        _pre(features.describe_compute(feats))
    return feats


def _json_request(ctx):
    text = ctx.read_request(config.COMPUTE_MAX_REQUEST_BYTES)
    if text is None or not str(text).strip():
        return {}
    try:
        data = json.loads(text)
    except ValueError:
        raise UsageError("请求不合法")
    if not isinstance(data, dict):
        raise UsageError("请求不合法")
    return data


def _int(value, lo, hi):
    if type(value) is not int or not lo <= value <= hi:
        raise UsageError("请求不合法")
    return value


def parse_pair_request(data):
    """{"host", "port"?, "days"?} → (days, host, port)。多台算力站的 slot、stationDays、label 由 parse_pair_slot 读。"""
    extra = set(data) - {"days", "host", "port", "slot", "stationDays", "label"}
    if extra:
        raise UsageError("请求不合法")
    days = _int(data.get("days", config.COMPUTE_PAIR_DEFAULT_DAYS), *config.COMPUTE_PAIR_DAYS)
    host = data.get("host")
    if not isinstance(host, str) or not _HOST_RE.match(host):
        raise UsageError("请求不合法")
    port = _int(data.get("port", 22), 1, 65535)
    return days, host, port


_LABEL_RE = re.compile(r"^[0-9A-Za-z\u4e00-\u9fff][0-9A-Za-z\u4e00-\u9fff _.\-]*$")


def parse_label(value):
    """编号旁的备注：管理员写的，给人和 Claude 认台用。只收中文、字母、数字、空格和 ._-，最多 16 个字；空字符串是去掉备注。"""
    if not isinstance(value, str) or len(value) > config.COMPUTE_LABEL_MAX:
        raise UsageError("请求不合法")
    value = value.strip()
    if value and not _LABEL_RE.match(value):
        raise UsageError("备注只能用中文、字母、数字、空格和 ._-")
    return value


def parse_pair_slot(data):
    """pair-file 请求里多台算力站的部分 → (slot, stationDays, label 或 None)。"""
    slot = _int(data.get("slot", 1), 1, len(SLOTS))
    station_days = _int(data.get("stationDays", 0), *config.COMPUTE_STATION_DAYS)
    label = parse_label(data["label"]) if "label" in data else None
    return slot, station_days, label


def parse_slot_request(data, allowed=("slot",)):
    """remove、revoke-pair 的请求：空（全部）或 {"slot": N}。"""
    if set(data) - set(allowed):
        raise UsageError("请求不合法")
    return _int(data["slot"], 1, len(SLOTS)) if "slot" in data else None


def parse_renew_request(data):
    if set(data) != {"slot", "days"}:
        raise UsageError("请求不合法")
    return _int(data["slot"], 1, len(SLOTS)), _int(data["days"], *config.COMPUTE_STATION_DAYS)


def parse_stations_request(data):
    """{"mode"?, "labels"?: {"2": "Mac"}} → (mode 或 None, {编号: 备注})。"""
    if not data or set(data) - {"mode", "labels"}:
        raise UsageError("请求不合法")
    mode = data.get("mode")
    if mode is not None and mode not in config.COMPUTE_MODES:
        raise UsageError("请求不合法")
    labels = {}
    raw = data.get("labels", {})
    if not isinstance(raw, dict):
        raise UsageError("请求不合法")
    for k, v in raw.items():
        if k not in tuple(str(n) for n in SLOTS):
            raise UsageError("请求不合法")
        labels[int(k)] = parse_label(v)
    return mode, labels


def parse_set_request(data):
    if set(data) != {"tiers"} or not isinstance(data["tiers"], list):
        raise UsageError("请求不合法")
    tiers = data["tiers"]
    if any(not isinstance(t, str) for t in tiers) or len(set(tiers)) != len(tiers) or any(t not in features.COMPUTE_TIERS for t in tiers):
        raise UsageError("请求不合法")
    return [t for t in features.COMPUTE_TIERS if t in tiers]


# ---------------------------------------------------------------- 策略文件

def read_policy(ctx, ws_id):
    text = ctx.files.read_text(paths(ws_id)["policy"])
    try:
        data = json.loads(text) if text else {}
    except ValueError:
        data = {}
    out = {"server": [], "set": []}
    for k in out:
        v = data.get(k) if isinstance(data, dict) else None
        if isinstance(v, list):
            out[k] = [t for t in features.COMPUTE_TIERS if t in v]
    return out


def _write_policy(ctx, ws_id, set_tiers, server_tiers):
    p = paths(ws_id)
    try:
        ctx.files.ensure_dir(p["dir"], 0o755)
        ctx.files.write_plain(p["policy"], json.dumps({"server": server_tiers, "set": set_tiers}) + "\n", 0o644)
    except OSError:
        _fail()


def refresh_region(ctx, ws_id, rec, force=False):
    """持有编号锁时，从权威设置生成网关可读的投影。未配对、也没有待配对钥匙的套不需要它。"""
    p = paths(ws_id)
    if not force and not ctx.files.read_text(p["keys"]):
        if ctx.files.exists(p["region"]):
            ctx.files.remove_plain(p["region"])
            return True
        return False
    values = identity.current(rec)
    text = json.dumps({k: values[k] for k in ("timezone", "locale")}) + "\n"
    existing = ctx.files.read_text(p["region"])
    if existing != text and existing is not None:
        ctx.files.remove_plain(p["region"])  # 若属组查询或写盘失败，不能继续用旧设置
    elif not force and existing == text:
        return False
    entry = _passwd(ctx.runner, account(ws_id))
    if not entry or not entry[3].isdigit() or int(entry[3]) == 0:
        _fail("无法确定算力站专用账号的组")
    try:
        ctx.files.write_owned(p["region"], text, 0o640, 0, int(entry[3]))
    except OSError:
        _fail("无法写入算力站的时区和语言设置")
    return True


def refresh_server_limits(ctx):
    """服务器上限变了（重装改了 COMPUTE=）：把每一套已有的策略文件里的 server 换成现在的，设置超过的部分一并降下来。
    网关 5 秒内就会通知在线的算力站。返回改了几套。"""
    server = _server_features(ctx)
    tiers = server["tiers"] if server["enabled"] else []
    changed = 0
    for ws_id in sorted(ctx.store.records()):
        if ctx.files.read_text(paths(ws_id)["policy"]) is None:
            continue
        try:
            with ctx.store.id_lock(ws_id):
                rec = ctx.store.get(ws_id)
                if not rec or rec["state"] in ("destroying", "destroyed") or role.is_comm(rec):
                    continue
                cur = read_policy(ctx, ws_id)
                new_set = [t for t in cur["set"] if t in tiers]
                limits_changed = cur["server"] != tiers or cur["set"] != new_set
                if limits_changed:
                    _write_policy(ctx, ws_id, new_set, tiers)
                published = publish(ctx, ws_id)  # /run 重启就空；台数上限、到期也会变
                if refresh_region(ctx, ws_id, rec) or limits_changed or published:
                    changed += 1
        except (CtlError, OSError):
            continue  # 编号忙或这一套暂时不可用，下轮重试；其余套继续更新
    return changed


# 装算力站之前建的套，单元文件是旧模板：没有 /run/compute 的绑定，也挡不住 /etc/workspace-compute、/var/lib/workspace-compute
# （第 1 阶段交接第八节第 6 条）。桌面、文件通道的单元每次启动按模板重写，智能体的单元用之前重写；只有主单元和装环境的单元
# 没人重写，这里补上。只在服务器带算力站时做（没带的服务器没有这些文件，不动它的单元）。
_REFRESH_STATES = ("running", "stopped", "failed")


def refresh_units(ctx):
    """服务器带算力站时，没拆除的套的 wsNN.service、wsNN-setup.service 按现在的模板重写（磁盘上有、内容不一样才写），
    改了就 daemon-reload。不重启：运行中的套下次重启才生效。正在操作的套（拿不到编号锁）这次跳过，半分钟后再来。
    返回改了几个文件。"""
    from . import render, resources
    if not _server_features(ctx)["enabled"]:
        return 0
    changed = 0
    for ws_id in sorted(ctx.store.records()):
        try:
            with ctx.store.id_lock(ws_id):
                rec = ctx.store.get(ws_id)
                if rec is None or rec["state"] not in _REFRESH_STATES:
                    continue
                info = derive_for(ctx, ws_id)
                wanted = (os.path.join(config.SYSTEMD_DIR, info["units"][1]), os.path.join(config.SYSTEMD_DIR, info["setupUnit"]))
                for dest, text, mode in render.render_all(ctx.template_dir, ws_id, rec["port"], resources.cpus_of(rec),
                                                          resources.memory_of(rec), user=rec["user"]):
                    if dest not in wanted:
                        continue
                    current = ctx.files.read_text(dest)
                    if current is not None and current != text:
                        ctx.files.write_managed(dest, text, mode)
                        changed += 1
        except (CtlError, UnmanagedFile, OSError):
            continue
    if changed:
        ctx.runner.run([config.BIN["systemctl"], "daemon-reload"], timeout=60)
    return changed


def reconcile_relays(ctx):
    """fw-compat 巡检。已在运行的套也能接通虚拟机；普通用户进程随主单元停止，巡检不能唤醒主单元。"""
    from . import render
    native = "native" in _server_features(ctx)["tiers"] and ctx.files.is_executable_file("/usr/local/bin/pc-agent")
    systemctl = config.BIN["systemctl"]
    for ws_id in ctx.store.records():
        unit = ws_id + "-pcagent.service"
        path = os.path.join(config.SYSTEMD_DIR, unit)
        if not native and not ctx.files.is_regular_file(path):
            continue
        try:
            with ctx.store.id_lock(ws_id):
                rec = ctx.store.get(ws_id)
                if not rec or rec["state"] not in _REFRESH_STATES:
                    continue
                wanted = (native and rec["state"] == "running" and not role.is_comm(rec)
                          and "native" in read_policy(ctx, ws_id)["set"])
                if ctx.files.exists(path) and not (ctx.files.is_regular_file(path) and ctx.files.is_managed(path)):
                    continue
                # net-up 也会调用巡检，不能从这里排队启动或等待主单元。
                if wanted:
                    wanted = ctx.runner.run([systemctl, "is-active", "--quiet", ws_id + ".service"]).returncode == 0
                if not wanted:
                    if ctx.files.is_managed(path) and ctx.runner.run([systemctl, "stop", unit]).returncode in (0, 5):
                        ctx.files.remove_managed(path)
                        ctx.runner.run([systemctl, "daemon-reload"], timeout=60)
                    continue

                text = render.render_template(ctx.template_dir, "wsNN-pcagent.service", ws_id,
                                              rec["port"], user=rec["user"])
                if ctx.files.read_text(path) != text:
                    if ctx.files.is_managed(path) and ctx.runner.run([systemctl, "stop", unit]).returncode not in (0, 5):
                        continue
                    ctx.files.write_managed(path, text, 0o644)
                elif ctx.runner.run([systemctl, "is-active", "--quiet", unit]).returncode == 0:
                    continue
                # 也覆盖上一次写完文件、却没来得及 reload/start 的中断。
                if ctx.runner.run([systemctl, "daemon-reload"], timeout=60).returncode == 0:
                    ctx.runner.run([systemctl, "start", "--no-block", unit])
        except (CtlError, UnmanagedFile, OSError):
            continue  # 正在操作、文件冲突等只影响这一套


# ---------------------------------------------------------------- 专用账号

def _ensure_account(ctx, ws_id):
    user = account(ws_id)
    home = paths(ws_id)["dir"]
    owner = _passwd(ctx.runner, derive_for(ctx, ws_id)["user"])
    if owner is None:
        _fail()
    try:
        ctx.files.ensure_dir(config.COMPUTE_STATE_DIR, 0o755)
        ctx.files.ensure_dir(home, 0o755)
        ctx.files.ensure_dir(config.COMPUTE_KEYS_DIR.rsplit("/", 1)[0], 0o755)
        ctx.files.ensure_dir(config.COMPUTE_KEYS_DIR, 0o755)
    except OSError:
        _fail()
    existing = _passwd(ctx.runner, user)
    if existing is None:
        # 家目录是 root 的状态目录（不建新的）：账号只读，改不了策略。属于这一套的组，网关才能把套接字交给这一套的组
        ctx.runner.run([config.BIN["useradd"], "--system", "--user-group", "--no-create-home", "--home-dir", home,
                        "--shell", config.COMPUTE_SHELL, "--groups", owner[0], user], timeout=30)
        existing = _passwd(ctx.runner, user)  # useradd 的退出码不可信，以 getent 为准
    if existing is None or existing[5] != home or existing[6] != config.COMPUTE_SHELL:
        _fail()
    if not existing[2].isdigit() or int(existing[2]) == 0 or existing[2] == owner[2]:
        _fail()
    if ctx.runner.run([config.BIN["passwd"], "-l", user], timeout=15).returncode != 0:
        _fail()
    _ensure_no_sudo(ctx, user)
    return int(existing[2])


def _tmpfiles_path(ws_id):
    return "/etc/tmpfiles.d/workspace-compute-%s.conf" % ws_id


def _ensure_runtime_dir(ctx, ws_id, uid_user):
    """网关的套接字目录 /run/workspace-compute/wsNN：属主 wsNNc、组是这一套的组、0750。
    网关（wsNNc）能在里面建套接字；工作区（那一套的组）只能进去连它，不能建也不能删任何东西（组没有写权限，
    隔离区里它还是只读绑定的）。/run 重启就空，所以另写一条 tmpfiles 配置让系统启动时重建。"""
    d = paths(ws_id)["run"]
    group = derive_for(ctx, ws_id)["user"]
    try:
        ctx.files.ensure_dir(config.COMPUTE_RUN_DIR, 0o755)
        ctx.files.ensure_dir(d, 0o750)
    except OSError:
        _fail()
    if ctx.runner.run([config.BIN["chown"], "%s:%s" % (account(ws_id), group), d], timeout=15).returncode != 0:
        _fail()
    text = "%s\nd %s 0750 %s %s -\n" % (config.MANAGED_MARKER, d, account(ws_id), group)
    try:
        ctx.files.write_managed(_tmpfiles_path(ws_id), text, 0o644)
    except (OSError, UnmanagedFile):
        _fail()


# ---------------------------------------------------------------- authorized_keys

def _read_keys(ctx, ws_id):
    """[(原文行, 是不是一次性的)]。"""
    return [(line, kind == "pair") for line, kind, _x in _key_entries(ctx, ws_id)]


def _key_entries(ctx, ws_id):
    """[(原文行, "pair" | "station" | "other", 配对编号或台的编号)]。注释是行的最后一段。"""
    text = ctx.files.read_text(paths(ws_id)["keys"]) or ""
    out = []
    for line in text.splitlines():
        line = line.strip()
        if not line or line.startswith("#"):
            continue
        comment = line.split()[-1]
        slot = station_slot(comment)
        if comment.startswith(config.COMPUTE_PAIR_COMMENT) and " " + config.COMPUTE_PAIR_COMMENT in line:
            out.append((line, "pair", comment[len(config.COMPUTE_PAIR_COMMENT):]))
        elif slot is not None:
            out.append((line, "station", slot))
        else:
            out.append((line, "other", None))
    return out


def _paired_slots(ctx, ws_id):
    return sorted({x for _l, kind, x in _key_entries(ctx, ws_id) if kind == "station"})


def _write_keys(ctx, ws_id, lines):
    p = paths(ws_id)
    try:
        if lines:
            ctx.files.write_plain(p["keys"], "\n".join(lines) + "\n", 0o644)
        else:
            ctx.files.remove_plain(p["keys"])
    except OSError:
        _fail()


def _expiry(moment):
    """authorized_keys 的 expiry-time：按服务器的本地时区写，不带后缀。OpenSSH 8.9（Ubuntu 22.04）不认 Z 结尾的 UTC 写法：
    整行被当成「bad key options: invalid expires time」跳过，一次性钥匙就登录不进来（2026-11-24 测试机实测，见 test_real_sshd）。"""
    return moment.astimezone().strftime("%Y%m%d%H%M%S")


def pair_line(pair_id, pub_kind, pub_b64, expires):
    """一次性配对钥匙这一行：restrict（不要终端、转发、代理、用户 rc），只能跑 compute-gate --pair，到期自动失效。
    长期有效的（expires 是 COMPUTE_PAIR_FOREVER）不写 expiry-time：只能用一次，生成新的或作废时删掉这一行。"""
    expiry = "" if _iso(expires) == config.COMPUTE_PAIR_FOREVER else ',expiry-time="%s"' % _expiry(expires)
    return 'restrict,command="%s --pair %s"%s %s %s %s%s' % (
        config.COMPUTE_GATE_BIN, pair_id, expiry, pub_kind, pub_b64, config.COMPUTE_PAIR_COMMENT, pair_id)


def station_line(pub_kind, pub_b64, slot=1, expires=None):
    """长期钥匙：只能跑网关。有到期日的带 expiry-time（sshd 到期拒绝登录；网关每 5 秒核对时也看它，到点断开）。"""
    expiry = ',expiry-time="%s"' % _expiry(expires) if expires is not None else ""
    return 'restrict,command="%s"%s %s %s %s' % (config.COMPUTE_GATE_BIN, expiry, pub_kind, pub_b64, station_comment(slot))


def register_station_key(ctx, ws_id, pub_text, slot=1, days=0):
    """配对成功时登记电脑的长期钥匙：只换这一号（换电脑时这一号的旧钥匙这时才作废），撤掉这一号的一次性钥匙；
    别的号的长期钥匙和等配对的一次性钥匙都不动。days 是这台的有效期（从现在算，0 是长期）。返回指纹。"""
    _record(ctx, ws_id)
    kind, b64, _c, fp = parse_key(pub_text)
    pending = _pending_pair(ctx, ws_id, slot)
    expires = _now(ctx) + datetime.timedelta(days=days) if days else None
    keep = [line for line, k, x in _key_entries(ctx, ws_id)
            if not (k == "station" and x == slot) and not (k == "pair" and pending is not None and x == pending[0])]
    _write_keys(ctx, ws_id, keep + [station_line(kind, b64, slot, expires)])
    for f in (paths(ws_id, slot)["pair"], paths(ws_id, slot)["seen"]):  # 这一号可能换了一台电脑：上一台的上次在线、传输记录不算
        try:
            ctx.files.remove_plain(f)
        except OSError:
            pass
    meta = read_meta(ctx, ws_id)
    info = meta["slots"].setdefault(slot, {})
    info.pop("expires", None)
    if expires is not None:
        info["expires"] = _iso(expires)
    _write_meta(ctx, ws_id, meta)
    return fp


# ---------------------------------------------------------------- 这一套的多台算力站：模式、备注、到期日

def read_meta(ctx, ws_id):
    """stations.json → {"mode", "slots": {编号: {"label"?, "expires"?}}}；读不懂的项不要。"""
    text = ctx.files.read_text(paths(ws_id)["stations"])
    try:
        data = json.loads(text) if text else {}
    except ValueError:
        data = {}
    if not isinstance(data, dict):
        data = {}
    mode = data.get("mode") if data.get("mode") in config.COMPUTE_MODES else config.COMPUTE_MODES[0]
    slots = {}
    raw = data.get("slots") if isinstance(data.get("slots"), dict) else {}
    for slot in SLOTS:
        v = raw.get(str(slot))
        if not isinstance(v, dict):
            continue
        info = {}
        try:
            if v.get("label"):
                info["label"] = parse_label(v["label"])
        except UsageError:
            pass
        if _parse_iso(v.get("expires")) is not None:
            info["expires"] = v["expires"]
        if info:
            slots[slot] = info
    return {"mode": mode, "slots": slots}


def _write_meta(ctx, ws_id, meta):
    slots = {str(k): v for k, v in sorted(meta["slots"].items()) if v}
    try:
        ctx.files.ensure_dir(paths(ws_id)["dir"], 0o755)
        ctx.files.write_plain(paths(ws_id)["stations"], json.dumps({"mode": meta["mode"], "slots": slots}, sort_keys=True,
                                                                   ensure_ascii=False) + "\n", 0o644)
    except OSError:
        _fail()
    publish(ctx, ws_id)


def _expired(info, now):
    exp = _parse_iso(info.get("expires"))
    return exp is not None and exp <= now


def published_text(ctx, ws_id):
    """隔离区里的 pc 读的那份：模式、上限、已配对的各号（备注、到期日、到期没有）。没有地址、钥匙和电脑的任何信息。"""
    meta = read_meta(ctx, ws_id)
    now = _now(ctx)
    rows = []
    for slot in _paired_slots(ctx, ws_id):
        info = meta["slots"].get(slot, {})
        row = {"slot": slot, "label": info.get("label", ""), "expires": info.get("expires"), "expired": _expired(info, now)}
        rows.append(row)
    return json.dumps({"v": 1, "mode": meta["mode"], "max": features.read_compute_stations(ctx.files), "stations": rows},
                      sort_keys=True, ensure_ascii=False) + "\n"


def publish(ctx, ws_id):
    """把 published_text 写进网关目录（root、组是这一套、0640）。目录不在（还没配对过）就不写。内容没变不写。尽力而为。"""
    p = paths(ws_id)
    if not ctx.files.exists(p["run"]):
        return False
    text = published_text(ctx, ws_id)
    if ctx.files.read_text(p["published"]) == text:
        return False
    owner = _passwd(ctx.runner, derive_for(ctx, ws_id)["user"])
    if not owner or not owner[3].isdigit() or int(owner[3]) == 0:
        return False
    try:
        ctx.files.write_owned(p["published"], text, 0o640, 0, int(owner[3]))
    except OSError:
        return False
    return True


# ---------------------------------------------------------------- 配对登记（网关 → path 单元 → 这里）

def _enable_register(ctx, ws_id):
    """开着这一套的配对登记：网关写下请求，root 马上处理。单元模板由 setup.sh --compute 装。"""
    res = ctx.runner.run([config.BIN["systemctl"], "enable", "--now", register_unit(ws_id)], timeout=60)
    if res.returncode != 0:
        _fail("没能开启配对登记（workspace-compute-register 单元），请重新安装并勾选本地算力站")


def _disable_register(ctx, ws_id):
    ctx.runner.run([config.BIN["systemctl"], "disable", "--now", register_unit(ws_id)], timeout=60)


def parse_register_request(raw):
    """网关写的配对请求 → {"pairId", "nonce", "pub"}。网关是没有特权的账号，它写的东西当不可信输入：
    只认这四个字段、版本 1、编号和随机数的格式；公钥在后面登记时再按 parse_key 严格检查。不对返回 None。"""
    try:
        data = json.loads(raw.decode("utf-8"))
    except (ValueError, UnicodeDecodeError, AttributeError):
        return None
    if not isinstance(data, dict) or set(data) != {"v", "pairId", "nonce", "pub"} or data["v"] != 1:
        return None
    if not all(isinstance(data[k], str) for k in ("pairId", "nonce", "pub")):
        return None
    if not _ID_RE.match(data["pairId"]) or not _NONCE_RE.match(data["nonce"]):
        return None
    return {"pairId": data["pairId"], "nonce": data["nonce"], "pub": data["pub"]}


def _pair_record(ctx, ws_id, slot):
    raw = ctx.files.read_text(paths(ws_id, slot)["pair"])
    try:
        info = json.loads(raw) if raw else None
        pair_id = info["pairId"]
        exp = datetime.datetime.strptime(info["expires"], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=datetime.timezone.utc)
    except (ValueError, KeyError, TypeError):
        return None
    if not isinstance(pair_id, str) or not _ID_RE.match(pair_id):
        return None
    days = info.get("stationDays", 0)
    if type(days) is not int or not config.COMPUTE_STATION_DAYS[0] <= days <= config.COMPUTE_STATION_DAYS[1]:
        days = 0
    return pair_id, exp, days


def _pending_pair(ctx, ws_id, slot=1):
    """这一号现在等着配对的那一次：(配对编号, 一次性公钥的 base64, 过期了没有, 台的有效期天数)。没有返回 None。"""
    rec = _pair_record(ctx, ws_id, slot)
    if rec is None:
        return None
    pair_id, exp, days = rec
    for line, kind, x in _key_entries(ctx, ws_id):
        fields = line.split()
        if kind == "pair" and x == pair_id and len(fields) >= 3:
            return pair_id, fields[-2], exp <= _now(ctx), days
    return None


def _find_pending(ctx, ws_id, pair_id):
    """配对编号 → (编号位, _pending_pair 的结果)；不是任何一号等着的返回 None。"""
    for slot in SLOTS:
        pending = _pending_pair(ctx, ws_id, slot)
        if pending is not None and pending[0] == pair_id:
            return slot, pending
    return None


def _try_register(ctx, ws_id, req):
    """核对并登记。返回 (None, 指纹) 或 (失败代码, None)。代码给网关转告电脑，电脑上的设置页面按它说原因。"""
    rec = ctx.store.get(ws_id)
    if rec is None or role.is_comm(rec) or rec["state"] in ("destroying", "destroyed") or not _server_features(ctx)["enabled"]:
        return "unavailable", None
    found = _find_pending(ctx, ws_id, req["pairId"])
    if found is None:
        return "used", None  # 已经用过、已作废，或者又生成了新的配对文件
    slot, pending = found
    if slot > features.read_compute_stations(ctx.files):
        return "unavailable", None  # 生成以后服务器的台数上限降了：超出的号不能再配（已配着的照常用到断开或到期）
    if pending[2]:
        return "expired", None
    try:
        kind, b64, _c, _fp = parse_key(req["pub"])
    except UsageError:
        return "invalid", None
    if kind != STATION_KEY_KIND or b64 == pending[1]:
        return "invalid", None  # 长期钥匙必须是电脑新生成的，不能拿配对文件里的一次性钥匙充数
    try:
        refresh_region(ctx, ws_id, rec)  # 旧版生成的配对文件也能在首次连接前补齐
    except (CtlError, OSError):
        pass  # 档位配对仍然有效，fw-compat 下轮补地区文件
    return None, register_station_key(ctx, ws_id, req["pub"], slot, pending[3])


def register_key(cmd, ctx):
    """workspace-ctl compute register-key wsNN：只由 workspace-compute-register@wsNN.service（root）调用。

    请求文件必须是 wsNNc 自己的普通文件（不跟随链接、限大小），读完先删（path 单元看的是它在不在，删了才不会反复触发）。
    读不懂就不回（网关等不到结果会告诉电脑超时）；读得懂就把结果写回 pair-result.json，属主 wsNNc、0600。"""
    ws_id = cmd.ws_id
    p = paths(ws_id)
    entry = _passwd(ctx.runner, account(ws_id))
    if entry is None or not entry[2].isdigit() or not entry[3].isdigit() or int(entry[2]) == 0:
        # 没有这个账号就不可能有它写的请求；有文件也照样删掉（path 单元按文件在不在触发，留着会反复触发）
        try:
            ctx.files.remove_plain(p["request"])
        except OSError:
            pass
        return {"id": ws_id, "handled": False}
    uid, gid = int(entry[2]), int(entry[3])
    try:
        raw = ctx.files.read_owned(p["request"], uid, config.COMPUTE_MAX_REQUEST_BYTES)
    except OSError:
        raw = b""  # 链接、目录、不是这个账号的、太大：当作坏请求，照样删掉
    if raw is None:
        return {"id": ws_id, "handled": False}
    try:
        ctx.files.remove_plain(p["request"])
    except OSError:
        pass
    req = parse_register_request(raw)
    if req is None:
        return {"id": ws_id, "handled": True, "paired": False, "code": "invalid"}
    try:
        with ctx.store.id_lock(ws_id):
            code, fp = _try_register(ctx, ws_id, req)
    except CtlError as exc:
        if exc.code != errors.BUSY:
            raise
        code, fp = "unavailable", None  # 不消耗一次性钥匙，让算力站可重试
    result = {"v": 1, "nonce": req["nonce"], "ok": code is None}
    if code is None:
        result["fingerprint"] = fp
    else:
        result["code"] = code
    try:
        ctx.files.write_owned(p["result"], json.dumps(result) + "\n", 0o600, uid, gid)
    except OSError:
        pass  # 写不回去：配对已经登记了的话，电脑下次用长期钥匙就能连上
    out = {"id": ws_id, "handled": True, "paired": code is None}
    if code is None:
        out["fingerprint"] = fp
    else:
        out["code"] = code
    return out


# ---------------------------------------------------------------- 命令

def _now(ctx):
    return datetime.datetime.fromtimestamp(ctx.clock(), datetime.timezone.utc).replace(microsecond=0)


def _iso(moment):
    return moment.strftime("%Y-%m-%dT%H:%M:%SZ")


def _tmp_files(ws_id):
    base = config.RUN_DIR + "/computepair-" + ws_id
    return base, base + ".pub"


def _host_key(ctx):
    text = ctx.files.read_text(PAIR_HOST_KEY)
    if not text:
        _fail("读不到这台服务器的 SSH 主机公钥")
    kind, b64, _c, fp = parse_key(text)
    return kind + " " + b64, fp


def pair_file(cmd, ctx):
    ws_id = cmd.ws_id
    _record(ctx, ws_id)
    feats = _need_enabled(ctx)
    req = _json_request(ctx)
    days, host, port = parse_pair_request(req)
    slot, station_days, label = parse_pair_slot(req)
    limit = features.read_compute_stations(ctx.files)
    if slot > limit:
        _pre("这台服务器每套最多配 %d 台算力站" % limit)
    host_key, host_fp = _host_key(ctx)
    uid = _ensure_account(ctx, ws_id)
    _ensure_runtime_dir(ctx, ws_id, uid)
    _enable_register(ctx, ws_id)
    current = read_policy(ctx, ws_id)
    if current["server"] != feats["tiers"]:
        _write_policy(ctx, ws_id, [t for t in current["set"] if t in feats["tiers"]], feats["tiers"])

    priv, pub = _tmp_files(ws_id)
    now = _now(ctx)
    if days == 0:  # 长期有效
        expires = datetime.datetime.strptime(config.COMPUTE_PAIR_FOREVER, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=datetime.timezone.utc)
    else:
        expires = now + datetime.timedelta(days=days)
    pair_id = os.urandom(8).hex() if not hasattr(ctx, "random_id") else ctx.random_id()
    try:
        ctx.files.ensure_dir(config.RUN_DIR, 0o700)
        for f in (priv, pub):
            ctx.files.remove_plain(f)  # ssh-keygen 不覆盖已有的文件
        gen = ctx.runner.run([config.BIN["ssh-keygen"], "-q", "-t", "ed25519", "-N", "", "-C", "", "-f", priv], timeout=30)
        priv_text, pub_text = ctx.files.read_text(priv), ctx.files.read_text(pub)
        if gen.returncode != 0 or not priv_text or not pub_text:
            _fail("没能生成钥匙")
        kind, b64, _c, fp = parse_key(pub_text)
    finally:
        for f in (priv, pub):
            try:
                ctx.files.remove_plain(f)
            except OSError:
                pass
    # 这一号新的一次性钥匙换掉旧的；已经配对的长期钥匙留着，直到新的电脑配对成功才换（换电脑时旧电脑到那时才作废）。
    # 别的号等着的一次性钥匙不动；没有任何一号记着的一次性钥匙（旧版留下的）顺手清掉
    others = {rec[0] for rec in (_pair_record(ctx, ws_id, n) for n in SLOTS if n != slot) if rec is not None}
    keep = [line for line, k, x in _key_entries(ctx, ws_id) if k != "pair" or x in others]
    refresh_region(ctx, ws_id, _record(ctx, ws_id), force=True)
    _write_keys(ctx, ws_id, keep + [pair_line(pair_id, kind, b64, expires)])
    p = paths(ws_id, slot)
    try:
        ctx.files.write_plain(p["pair"], json.dumps({"pairId": pair_id, "fingerprint": fp, "expires": _iso(expires),
                                                     "created": _iso(now), "slot": slot, "stationDays": station_days}) + "\n", 0o644)
    except OSError:
        _fail()
    meta = read_meta(ctx, ws_id)
    if label is not None:
        meta["slots"].setdefault(slot, {})["label"] = label
        if not label:
            meta["slots"][slot].pop("label", None)
    _write_meta(ctx, ws_id, meta)
    return {"id": ws_id, "user": account(ws_id), "expires": _iso(expires), "pairId": pair_id, "slot": slot, "stationDays": station_days,
            "pairFile": {"v": 1, "user": account(ws_id), "host": host, "port": port, "hostKey": host_key,
                         "hostFingerprint": host_fp, "key": priv_text, "pairId": pair_id, "expires": _iso(expires)}}


def set_tiers(cmd, ctx):
    ws_id = cmd.ws_id
    _record(ctx, ws_id)
    feats = _need_enabled(ctx)
    tiers = parse_set_request(_json_request(ctx))
    over = [t for t in tiers if t not in feats["tiers"]]
    if over:
        _pre("超过这台服务器安装时选的上限")
    if tiers and "task" not in tiers:
        _pre("开算力站就必须开固定任务")
    _write_policy(ctx, ws_id, tiers, feats["tiers"])
    return {"id": ws_id, "tiers": tiers, "server": feats["tiers"]}


def _remove_slot(ctx, ws_id, slot):
    """只断开一台：删这一号的长期钥匙和一次性钥匙、等配对和上次在线的记录、到期日。连着的网关每 5 秒核对钥匙，
    5 秒内自己断开；别的号的网关不动。备注留着（换一台电脑还叫这个名字）。"""
    entries = _key_entries(ctx, ws_id)
    pending = _pair_record(ctx, ws_id, slot)
    pid = pending[0] if pending else None
    had = any((k == "station" and x == slot) or (k == "pair" and x == pid) for _l, k, x in entries)
    _write_keys(ctx, ws_id, [l for l, k, x in entries if not ((k == "station" and x == slot) or (k == "pair" and x == pid))])
    for f in (paths(ws_id, slot)["pair"], paths(ws_id, slot)["seen"]):
        try:
            ctx.files.remove_plain(f)
        except OSError:
            pass
    meta = read_meta(ctx, ws_id)
    if slot in meta["slots"]:
        meta["slots"][slot].pop("expires", None)
    _write_meta(ctx, ws_id, meta)
    if not any(k == "pair" for _l, k, _x in _key_entries(ctx, ws_id)):
        _disable_register(ctx, ws_id)
    return {"id": ws_id, "slot": slot, "keysRemoved": had, "disconnected": had}


def remove(cmd, ctx):
    """断开：删钥匙、策略设成空、结束网关（账号名下的进程）。账号留着，重新配对时不用重建；拆除这一套时才删。
    请求带 {"slot": N} 时只断开那一台（_remove_slot）；断开的是最后一台时和断开全部一样。"""
    ws_id = cmd.ws_id
    _record(ctx, ws_id)
    slot = parse_slot_request(_json_request(ctx))
    if slot is not None:
        others = [n for n in _paired_slots(ctx, ws_id) if n != slot]
        pend = [n for n in SLOTS if n != slot and _pending_pair(ctx, ws_id, n) is not None]
        if others or pend:
            return _remove_slot(ctx, ws_id, slot)
    p = paths(ws_id)
    had_keys = bool(_read_keys(ctx, ws_id))
    _write_keys(ctx, ws_id, [])  # 先删钥匙：新连接立刻进不来
    cur = read_policy(ctx, ws_id)
    if ctx.files.read_text(p["policy"]) is not None:
        _write_policy(ctx, ws_id, [], cur["server"])
    for f in [paths(ws_id, n)[k] for n in SLOTS for k in ("pair", "seen")] + [p["region"]]:
        try:
            ctx.files.remove_plain(f)
        except OSError:
            pass
    meta = read_meta(ctx, ws_id)
    for info in meta["slots"].values():
        info.pop("expires", None)
    _write_meta(ctx, ws_id, meta)
    _disable_register(ctx, ws_id)
    killed = _kill_gate(ctx, ws_id)
    return {"id": ws_id, "keysRemoved": had_keys, "disconnected": killed}


def revoke_pair(cmd, ctx):
    """作废还没用的配对文件（发出去的客户安装包不想让它再能用）：删一次性钥匙和等配对的记录、关掉配对登记。
    已经配对着的电脑（长期钥匙）不动，照样在线；网关也不结束。没有等配对的就什么都不做（revoked:false）。
    正在配对的那一下：登记时要核对等配对的记录（_pending_pair），记录没了就登记不上。"""
    ws_id = cmd.ws_id
    _record(ctx, ws_id)
    slot = parse_slot_request(_json_request(ctx))
    p = paths(ws_id)
    entries = _key_entries(ctx, ws_id)
    targets = SLOTS if slot is None else (slot,)
    ids = {rec[0] for rec in (_pair_record(ctx, ws_id, n) for n in targets) if rec is not None}
    drop = [l for l, k, x in entries if k == "pair" and (slot is None or x in ids)]
    had_pending = bool(drop) or any(ctx.files.read_text(paths(ws_id, n)["pair"]) is not None for n in targets)
    if drop:
        _write_keys(ctx, ws_id, [l for l, _k, _x in entries if l not in drop])
    paired = any(k == "station" for _l, k, _x in entries)
    try:
        for n in targets:
            ctx.files.remove_plain(paths(ws_id, n)["pair"])
        if not paired and not any(k == "pair" for _l, k, _x in _key_entries(ctx, ws_id)):
            ctx.files.remove_plain(p["region"])
    except OSError:
        _fail()
    if had_pending and not any(k == "pair" for _l, k, _x in _key_entries(ctx, ws_id)):
        _disable_register(ctx, ws_id)
    publish(ctx, ws_id)
    out = {"id": ws_id, "revoked": had_pending, "paired": paired}
    if slot is not None:
        out["slot"] = slot
    return out


def renew(cmd, ctx):
    """续期（安装面板用，不在 sudoers 里）：{"slot", "days"}，从现在算 days 天，0 是长期。只改那一行的 expiry-time 和到期日；
    已经到期被拒的电脑最多 10 分钟后自己重连（主人点「重新连接」立刻连）。"""
    ws_id = cmd.ws_id
    _record(ctx, ws_id)
    _need_enabled(ctx)
    slot, days = parse_renew_request(_json_request(ctx))
    entries = _key_entries(ctx, ws_id)
    if not any(k == "station" and x == slot for _l, k, x in entries):
        _pre("%d 号还没有配对的电脑" % slot)
    expires = _now(ctx) + datetime.timedelta(days=days) if days else None
    lines = []
    for line, k, x in entries:
        if k == "station" and x == slot:
            fields = line.split()
            line = station_line(fields[-3], fields[-2], slot, expires)
        lines.append(line)
    _write_keys(ctx, ws_id, lines)
    meta = read_meta(ctx, ws_id)
    info = meta["slots"].setdefault(slot, {})
    info.pop("expires", None)
    if expires is not None:
        info["expires"] = _iso(expires)
    _write_meta(ctx, ws_id, meta)
    return {"id": ws_id, "slot": slot, "expires": _iso(expires) if expires else None}


def stations(cmd, ctx):
    """改这一套的模式（单 / 多，管理页面）和各号的备注（安装面板）。备注可以给还没配对的号先写。"""
    ws_id = cmd.ws_id
    _record(ctx, ws_id)
    _need_enabled(ctx)
    mode, labels = parse_stations_request(_json_request(ctx))
    meta = read_meta(ctx, ws_id)
    if mode is not None:
        meta["mode"] = mode
    for slot, label in labels.items():
        info = meta["slots"].setdefault(slot, {})
        if label:
            info["label"] = label
        else:
            info.pop("label", None)
    _write_meta(ctx, ws_id, meta)
    return {"id": ws_id, "mode": meta["mode"], "labels": {str(k): v.get("label", "") for k, v in sorted(meta["slots"].items())}}


def _kill_gate(ctx, ws_id):
    entry = _passwd(ctx.runner, account(ws_id))
    if entry is None or not entry[2].isdigit():
        return False
    return residue.kill_user(int(entry[2])) == 0


def _query_gate(path):
    """问网关（隔离区里的 pc 问的是同一个）。连不上说明算力站不在线。"""
    return computeproto.request(path, {"t": "status", "id": 1}, timeout=3.0)


def _gate_body(ctx, ws_id, slot=1):
    """这一号的网关回答的状态（和 pc status 看到的一样）；套接字不在、连不上、回答不对返回 None。"""
    sock = paths(ws_id, slot)["sock"]
    if not ctx.files.exists(sock):
        return None
    try:
        reply = _query_gate(sock)
    except (OSError, computeproto.ProtoError):
        return None
    body = reply.get("body") if isinstance(reply, dict) and reply.get("t") == "reply" else None
    return body if isinstance(body, dict) else None


_ISO_RE = re.compile(r"^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\dZ$", re.ASCII)


def _parse_iso(text):
    if not isinstance(text, str) or not _ISO_RE.match(text):
        return None
    try:
        return datetime.datetime.strptime(text, "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=datetime.timezone.utc)
    except ValueError:
        return None


def _count(v, hi=1 << 53):
    return isinstance(v, int) and not isinstance(v, bool) and 0 < v <= hi


def xfer_stat(v):
    """网关报的最近一次传输 {kind, bytes, ms, at}：只认这四个字段和它们的类型，不对返回 None。"""
    if not isinstance(v, dict) or v.get("kind") not in ("put", "get") or not _count(v.get("bytes")) or not _count(v.get("ms")):
        return None
    if _parse_iso(v.get("at")) is None:
        return None
    return {"kind": v["kind"], "bytes": v["bytes"], "ms": v["ms"], "at": v["at"]}


def read_seen(ctx, ws_id, slot=1):
    """seen.json（2、3 号是 seen-2.json……）→ {"lastOnline"?, "lastXfer"?}；读不到、读不懂的项不写。"""
    text = ctx.files.read_text(paths(ws_id, slot)["seen"])
    try:
        data = json.loads(text) if text else {}
    except ValueError:
        data = {}
    out = {}
    if isinstance(data, dict):
        if _parse_iso(data.get("lastOnline")) is not None:
            out["lastOnline"] = data["lastOnline"]
        x = xfer_stat(data.get("lastXfer"))
        if x:
            out["lastXfer"] = x
    return out


def _workload(w):
    if not isinstance(w, dict):
        return None
    # 和网关的 cleanWorkload 一致：任务数最多 16，内存上限按电脑的物理内存（可超过 64 GB），
    # 正在跑的最多 16 个普通任务加 8 个虚拟机命令
    limits = (("max_jobs", 1, 16), ("cpu_percent", 10, 100), ("memory_mb", 512, 1 << 20))
    if not all(type(w.get(key)) is int and lo <= w[key] <= hi for key, lo, hi in limits):
        return None
    rows = w.get("running")
    if not isinstance(rows, list) or len(rows) > 24:
        return None
    out = {key: w[key] for key, _, _ in limits}
    out["running"] = []
    for row in rows:
        if not isinstance(row, dict) or row.get("state") not in ("running", "cancelling"):
            continue
        job, task = row.get("id"), row.get("task")
        if (isinstance(job, str) and re.fullmatch(r"[a-z2-7]{26}", job)
                and isinstance(task, str) and re.fullmatch(r"[A-Za-z\u4e00-\u9fff]{1,24}", task)):
            out["running"].append({"id": job, "task": task, "state": row["state"]})
    return out


SEEN_EVERY = 60  # 在线的套，seen.json 最多一分钟写一次（传输记录变了就马上写）


def record_seen(ctx):
    """fw-compat 每 30 秒调一次：服务器带算力站时，问每一套在线的网关，把「这时在线」和网关报的最近一次传输记进
    seen.json（离线 N 天、管理页面的连接质量靠它）。尽力而为：问不到、写不了的这次跳过。返回写了几个文件。"""
    if not _server_features(ctx)["enabled"]:
        return 0
    now = _now(ctx)
    written = 0
    for ws_id, rec in sorted(ctx.store.records().items()):
        if role.is_comm(rec) or rec["state"] in ("destroying", "destroyed"):
            continue
        for slot in SLOTS:
            written += _record_seen_slot(ctx, ws_id, slot, now)
    return written


def _record_seen_slot(ctx, ws_id, slot, now):
    body = _gate_body(ctx, ws_id, slot)
    if not body or not body.get("online"):
        return 0
    seen = read_seen(ctx, ws_id, slot)
    new = {"lastOnline": _iso(now)}
    x = xfer_stat(body.get("last_xfer")) or seen.get("lastXfer")  # 重连以后网关还没有：留着上一次的
    if x:
        new["lastXfer"] = x
    last = _parse_iso(seen.get("lastOnline"))
    if last is not None and 0 <= (now - last).total_seconds() < SEEN_EVERY and new.get("lastXfer") == seen.get("lastXfer"):
        return 0
    try:
        ctx.files.write_plain(paths(ws_id, slot)["seen"], json.dumps(new, sort_keys=True) + "\n", 0o600)
    except OSError:
        return 0
    return 1


_VERSION_PART = r"(?:0|[1-9][0-9]{0,5})"
_STATION_VERSION = rf"{_VERSION_PART}\.{_VERSION_PART}\.{_VERSION_PART}"
_MAC_RELEASE_HEADER = re.compile(
    rf"wscompute-release-v1 darwin amd64 ({_STATION_VERSION}) ([1-9][0-9]{{0,7}}) [a-f0-9]{{64}} [a-f0-9]{{128}}\n"
)


def _station_update_version(ctx, body):
    current = body.get("version")
    if not isinstance(current, str) or not re.fullmatch(_STATION_VERSION, current):
        return None
    installed = tuple(map(int, current.split(".")))
    target = body.get("update_target")
    if target is None:
        # Windows 到 0.37.7 才有虚拟机文件协议。旧网关会省略新算力站的 update_target。
        if installed < (0, 37, 7) and body.get("vm_files_supported") is True:
            target = "darwin-amd64"
        elif installed > (0, 6, 0):  # 0.6.0 及以前的 Mac 与早期 Windows 版号重叠。
            target = "windows-amd64"  # 两种 Windows 架构使用同一版本清单。
        else:
            return None
    if target in ("darwin-amd64", "darwin-arm64"):
        # Intel 和苹果芯片共用一个通用 PKG，发布文件沿用 darwin-amd64 这个名字。
        # 只从管理员发布的固定文件读有界的首行，原子替换后立刻可见。安装端另行验签。
        header = ctx.files.read_text("/var/lib/workspace-compute/releases/darwin-amd64.wcs", 512) or ""
        match = _MAC_RELEASE_HEADER.match(header)
        candidates = [match[1]] if match and int(match[2]) <= 64 << 20 else []
    elif target in ("windows-amd64", "windows-arm64"):
        # 只认管理员在面板「版本发布」里发布过的（两种架构的签名包都放好后才写这个 VERSION）。安装包里带的
        # station-bin/VERSION（装到 /etc/workspace-compute/station-version）可能是还没验收的候选版：拿它提示
        # 「有新版本」，电脑却收不到这一版（技术评估 R05）
        candidates = [(ctx.files.read_text("/var/lib/workspace-compute/releases/VERSION") or "").strip()]
    else:
        return None
    result = None
    for candidate in candidates:
        if re.fullmatch(_STATION_VERSION, candidate):
            parts = tuple(map(int, candidate.split(".")))
            if parts > installed:
                installed, result = parts, candidate
    return result


def _slot_status(ctx, ws_id, slot, entries, now):
    """一号的状态：配对、等配对、在线（问那一号的网关）、到期、版本、负载、上次在线。"""
    p = paths(ws_id, slot)
    pending = None
    raw = ctx.files.read_text(p["pair"])
    if raw:
        try:
            info = json.loads(raw)
            pending = {"expires": info.get("expires"), "pairId": info.get("pairId")}
            exp = datetime.datetime.strptime(info["expires"], "%Y-%m-%dT%H:%M:%SZ").replace(tzinfo=datetime.timezone.utc)
            if exp <= now:
                pending["expired"] = True
            if type(info.get("stationDays")) is int:
                pending["stationDays"] = info["stationDays"]
        except (ValueError, KeyError, TypeError):
            pending = None
    paired = any(k == "station" and x == slot for _l, k, x in entries)
    waiting = (pending is not None and not pending.get("expired")
               and any(k == "pair" and x == pending.get("pairId") for _l, k, x in entries))
    out = {"slot": slot, "paired": paired, "waiting": waiting, "online": False}
    if pending:
        out["pending"] = pending
    body = _gate_body(ctx, ws_id, slot) if paired or slot == 1 else None
    if body is not None:
        out["online"] = bool(body.get("online"))
        for k in ("effective", "station", "paused", "version", "queue", "used_mb", "limit_mb", "reason"):
            if k in body:
                out[k] = body[k]
        if out["online"]:
            for key in ("vm_web_sharing", "vm_desktop_connected"):
                if type(body.get(key)) is bool:
                    out[key] = body[key]
            work = _workload(body.get("workload"))
            if work is not None:
                out["workload"] = work
            # 连接质量（设计 29 十一·2.10）：网关量的
            if _count(body.get("rtt_ms"), 10 ** 7):
                out["rtt_ms"] = body["rtt_ms"]
            if _parse_iso(body.get("since")) is not None:
                out["since"] = body["since"]
            x = xfer_stat(body.get("last_xfer"))
            if x:
                out["last_xfer"] = x
    seen = read_seen(ctx, ws_id, slot)
    if out["online"]:
        update_version = _station_update_version(ctx, body)
        if update_version:
            out["updateVersion"] = update_version
        out["lastOnline"] = _iso(now)
    elif paired and seen.get("lastOnline"):
        out["lastOnline"] = seen["lastOnline"]
    if paired and "last_xfer" not in out and seen.get("lastXfer"):
        out["last_xfer"] = seen["lastXfer"]
    return out


def status(cmd, ctx):
    """顶层字段是 1 号的（旧的面板、管理页面照样读）；stations 是各号（1 号也在里面），mode、maxStations 是这一套的。"""
    ws_id = cmd.ws_id
    _record(ctx, ws_id)
    feats = _server_features(ctx)
    entries = _key_entries(ctx, ws_id)
    pol = read_policy(ctx, ws_id)
    meta = read_meta(ctx, ws_id)
    now = _now(ctx)
    limit = features.read_compute_stations(ctx.files)
    rows = []
    for slot in SLOTS:
        row = _slot_status(ctx, ws_id, slot, entries, now)
        info = meta["slots"].get(slot, {})
        row["label"] = info.get("label", "")
        if row["paired"]:
            row["expires"] = info.get("expires")
            row["expired"] = _expired(info, now)
        if slot <= limit or row["paired"] or row["waiting"]:
            rows.append(row)
    first = rows[0]
    out = {"id": ws_id, "enabled": feats["enabled"], "valid": feats["valid"], "server": feats["tiers"], "set": pol["set"]}
    out.update({k: v for k, v in first.items() if k not in ("slot", "label", "expires", "expired")})
    out.update({"mode": meta["mode"], "maxStations": limit, "stations": rows})
    return out


# ---------------------------------------------------------------- 拆除的钩子

def retire(ctx, ws_id):
    """拆除这一套：钥匙、策略、状态目录、专用账号。尽力而为，返回清不掉的。"""
    left = []
    p = paths(ws_id)
    _disable_register(ctx, ws_id)
    for f in [p["keys"], p["policy"], p["region"], p["stations"]] + [paths(ws_id, n)[k] for n in SLOTS for k in ("pair", "seen")]:
        try:
            ctx.files.remove_plain(f)
        except OSError:
            left.append(f)
    try:
        ctx.files.remove_managed(_tmpfiles_path(ws_id))
    except (OSError, UnmanagedFile):
        left.append(_tmpfiles_path(ws_id))
    if ctx.files.exists(p["run"]):
        try:
            for f in [paths(ws_id, n)["sock"] for n in SLOTS] + [p["request"], p["result"], p["published"]]:
                ctx.files.remove_plain(f)
            ctx.files.remove_dir(p["run"])
        except OSError:
            left.append(p["run"])
    entry = _passwd(ctx.runner, account(ws_id))
    if entry is not None:
        if entry[2].isdigit():
            residue.kill_user(int(entry[2]))
        ctx.runner.run([config.BIN["userdel"], account(ws_id)], timeout=30)
        if _passwd(ctx.runner, account(ws_id)) is not None:
            left.append("account " + account(ws_id))
    if ctx.files.exists(p["dir"]):
        try:
            ctx.files.remove_dir(p["dir"])
        except OSError:
            left.append(p["dir"])
    return left


def involved(ctx, ws_id):
    p = paths(ws_id)
    return (ctx.files.read_text(p["policy"]) is not None or ctx.files.read_text(p["keys"]) is not None
            or ctx.files.exists(p["dir"]) or ctx.files.exists(p["run"]))


ACTIONS = {"pair-file": pair_file, "set": set_tiers, "remove": remove, "revoke-pair": revoke_pair, "status": status,
           "register-key": register_key, "renew": renew, "stations": stations}


def run(cmd, ctx):
    """workspace-ctl compute pair-file|set|remove|revoke-pair|status|register-key|renew|stations wsNN。
    register-key 只给 path 单元用，renew 只给安装面板（root 的 SSH）用，都不在 sudoers 里。"""
    fn = ACTIONS.get(cmd.option)
    if fn is None:
        raise UsageError("未知动作")
    if cmd.option in ("pair-file", "set", "remove", "revoke-pair", "renew", "stations"):
        with ctx.store.id_lock(cmd.ws_id):
            return fn(cmd, ctx)
    return fn(cmd, ctx)
