"""现做 Orca 配对码 pair-offer（设计 25 第十四节）：管理页面「复制 Orca 配对链接」每次向这一套正在运行的 Orca 要一个码。

为什么：orca-ide 启动时打在日志里的配对码（link 取的那一条）只能用一次（1.4.310 起核实：浏览器配对后原码作废，桌面版用它换令牌
只能换一次，第一次被用到后 10 分钟窗口就关）。专用浏览器、通讯区的 Orca 通道也用这一个码，谁先用谁拿走，另一个就报
「此访问链接不再有效」（2026-12-15 管理员遇到）。

做法：一次性单元 wsNN-orcaoffer.service 在这一套自己的沙箱里（和 wsNN.service 同样的限制）以这一套的身份执行 ws-orcaoffer.sh，
即 `orca pair --address 127.0.0.1 --grant-desktop-control --json`。Orca 不重启，已经配对的不受影响。
- 带 --grant-desktop-control：Orca 按授权分池子，同一个池子里还没用过的码会被原样再给出来；不带的话，启动时的码还没被浏览器
  用掉时，给桌面版的就是它。授权只让配对上的 Orca 能操作这一套自己的桌面（点、输入、截图），它本来就能在这一套开终端；
  方向只是管理员的 Orca → 这一套，工作区碰不到管理员的电脑（管理员 2026-12-15 选的这一种）。
- 不带 --rotate：它会把启动时还没用过的码一起作废，专用浏览器就坏了。同一个码没用掉之前，再点复制拿到的还是它。

结果：单元的标准输出由 systemd（root）写进 root 专用目录里的 /run/workspace-ctl/offer-wsNN，这里读完即删。回答的是这一套的 Orca，
工作区能左右这一行，所以和 link 一样解码核对（pairing.valid：只认这一套自己的回环地址和端口，不许 relay）。配对链接不进日志、
state.json、命令行，只出现在标准输出里（cli 和 link 一样单独一行打印）。失败只用固定文字，不转发 orca 的输出。
"""

from . import config, errors, render
from . import pairing as pairing_check
from .errors import CtlError
from .runner import UnmanagedFile
from .state import derive

STEP = "Orca 配对码"
# 这一步专门的名字：管理服务看到它就知道是 Orca 太旧，页面退回启动时的配对链接
STEP_OLD = "Orca 版本"
_READ_LIMIT = 8192
_FAILS = {
    3: "这一套里还没有 orca 命令行，等 Orca 启动好再试",
    5: "Orca 没有给出配对链接，稍后再试；还不行就把这一套停止再启动",
}


class OfferText:
    """pair-offer 成功时标准输出就是这一行配对链接，不包进 JSON，也不进日志（和 link 的 LinkText 一样）。"""

    def __init__(self, pairing):
        self.pairing = pairing


def _fail(message="这一步失败"):
    raise CtlError(errors.STEP_FAILED, STEP, message)


def unit_text(ctx, rec):
    template = render._load(ctx.template_dir, config.ORCAOFFER_UNIT_TEMPLATE)
    return render.render_text(template, rec["id"], rec["port"], rec.get("cpus"), rec.get("memoryMB"), user=rec["user"])


def _unit_path(ws_id):
    return config.SYSTEMD_DIR + "/" + derive(ws_id)["offerUnit"]


def _unit_exit(ctx, unit):
    res = ctx.runner.run([config.BIN["systemctl"], "show", unit, "-p", "Result", "-p", "ExecMainStatus", "--no-pager"], timeout=15)
    if res.returncode != 0:
        return None, None
    values = dict(line.partition("=")[::2] for line in res.stdout.splitlines())
    status = values.get("ExecMainStatus", "")
    return values.get("Result"), int(status) if status.isdigit() else None


def offer(cmd, ctx):
    ws_id = cmd.ws_id
    rec = ctx.store.get(ws_id)
    if rec is None or rec["state"] == "destroyed":
        raise CtlError(errors.NOT_FOUND, "状态", "编号不存在")
    if rec["state"] != "running":
        raise CtlError(errors.PRECONDITION, STEP, "这一套没有在运行")
    unit = derive(ws_id)["offerUnit"]
    unit_path = _unit_path(ws_id)
    out_file = config.ORCAOFFER_FILE_PREFIX + ws_id
    with ctx.store.id_lock(ws_id):
        text, status = None, None
        try:
            ctx.files.ensure_dir(config.RUN_DIR, 0o700)
            # StandardOutput=file: 不清空已有的文件：先删掉，systemd 每次新建
            ctx.files.remove_plain(out_file)
            try:
                ctx.files.write_managed(unit_path, unit_text(ctx, rec), 0o644)
            except UnmanagedFile:
                raise CtlError(errors.STEP_FAILED, "单元文件冲突", "已有同名文件不是本系统生成的，不覆盖")
            ctx.runner.run([config.BIN["systemctl"], "daemon-reload"], timeout=60)
            # 一次性单元：start 会等它跑完。退出码由 systemd 记下，这里只读退出码和那个文件
            ctx.runner.run([config.BIN["systemctl"], "start", unit], timeout=config.ORCAOFFER_TIMEOUT + 30)
            result, status = _unit_exit(ctx, unit)
            if result == "success" and status == 0:
                text = ctx.files.read_text(out_file, limit=_READ_LIMIT)
        except OSError:
            _fail()
        finally:
            # 不管成功失败，结果文件和单元都不留
            for cleanup in (lambda: ctx.files.remove_plain(out_file), lambda: ctx.files.remove_managed(unit_path)):
                try:
                    cleanup()
                except (OSError, UnmanagedFile):
                    pass
            ctx.runner.run([config.BIN["systemctl"], "daemon-reload"], timeout=60)
    if text is None:
        if status == 4:
            raise CtlError(errors.PRECONDITION, STEP_OLD, "这台服务器上的 Orca 版本不能现做配对码，先在管理页面更新 Orca")
        _fail(_FAILS.get(status, "Orca 没有给出配对链接，稍后再试"))
    line = text[:-1] if text.endswith("\n") else text
    # 只认一行、解码后是这一套自己的回环地址和端口（工作区能左右回答，所以和 link 一样核对）
    if "\n" in line or not pairing_check.valid(line, rec["port"]):
        _fail("Orca 给的配对链接不是这一套自己的，已拒绝")
    return OfferText(line)
