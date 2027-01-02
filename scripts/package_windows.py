"""Build a portable offline Windows x64 demo and its matching source archive."""

import hashlib
import json
import os
from pathlib import Path
import re
import stat
import subprocess
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from package_source import ARCHIVE, DIST, ROOT, main as package_source

NAME = "Claude-Study-Windows-x64.zip"
PROGRAMS = ("station", "compute-station", "workspace-ctl", "wxbridge")
EXAMPLES = {
    "archives": ("ARCHIVES", 15),
    "runtime": ("RUNTIME", 17),
    "cycle": ("ASSISTANT", 12),
    "inbound": ("INBOUND", 14),
    "terminal": ("TERMINAL", 9),
    "lifecycle": ("LIFECYCLE", 7),
}
DECODER_NOTICE = "\n\nThird-party code included in station.exe — golang.org/x/image v0.49.0\n" + "".join(
    "\n" + name + "\n" + (ROOT / "third_party" / "ximage" / name).read_text("utf-8")
    for name in ("LICENSE", "PATENTS")
)

README = """Claude-Study · Windows x64 三区离线体验

请完整解压到普通目录，再双击启动文件。本包不需要管理员权限。
网页只监听本机回环地址。请使用合成消息和附件，避免输入真实聊天内容或账号信息。

resume.cmd     首次打开示例环境，关闭后再运行可继续。校准、名单、消息和附件保存在
               %LOCALAPPDATA%\\Claude-Study-Session。存储为明文。请勿共享此目录。
               同时只能打开一个保存面板。达到上限后仍可查看原记录。
               demo.cmd 与 empty.cmd 使用临时会话，退出清空。

demo.cmd       打开示例环境。保持窗口开启，复制显示的 127.0.0.1 网址到浏览器。
               点击「群聊自检」，核对群和发话成员，再点「发送模拟自检」。
               群回执会显示成员名。切回「运行算力站自检」，确认私聊答复只给主控。
               两种自检都显示实际提交、查询和等待步骤，不需要文件通道。
               点击「打包示例文件」，等待领取，下载 ZIP 并查看两份文件。
               点击「调度状态」查看排队情况、最近的文件收发和待领成果。
               在通讯区点「五点校准」，按橙色编号取点并保存，先后提交两屏示例。
               按 Ctrl+C 退出。已下载文件仍保留。
owner.cmd      打开独立的 Windows 电脑端设置演示。可调整资源、模拟开关机、试用桌面和工具配置。
owner-mac.cmd  在同一台 Windows 电脑上模拟 macOS 设置页。两种模式都只使用临时样例。
               也可从 demo.cmd 面板的「电脑端设置演示」进入。演示不会改动工作区中的站点。
empty.cmd      从空白主机开始。创建工作区，选择一个本地算力站，再创建指向
               该工作区的通讯区。若有多个工作区，请明确选择目标。自动配对仅建立会话。
               传递附件还需在通讯区详情中开启文件通道。仅群聊时，先在微信名单中配好群和成员。

同时备份工作区、通讯区与算力站
先关闭保存面板，在解压目录的命令提示符里运行以下命令。目标目录必须尚不存在。
station.exe -offline-host-backup "%LOCALAPPDATA%\\Claude-Study-Session" "%LOCALAPPDATA%\\Study-Backup"
station.exe -offline-host-import "%LOCALAPPDATA%\\Study-Backup" "%LOCALAPPDATA%\\Study-Restored"
station.exe -offline-panel-store "%LOCALAPPDATA%\\Study-Restored"
备份包含合成操作历史和附件。在源码包中查阅 docs/HOST-FILES.md 可了解原格式导出及限制。

下面六个示例会分别运行一次，在窗口里逐行打印回执。输入见各自的 .jsonl 文件。
archives.cmd   算力站自检完成后两次切错对话，在本机查回失败分段，模拟 31 天后清理。
runtime.cmd    恢复合成气泡记录，核对模拟助手、文件进程和算力站的交接。
cycle.cmd      通信区识别消息，隔离区派发自检，主循环按原终端收取算力站结果并确认交付。
inbound.cmd    两份同名文件进入隔离区，等待说明后打包，查看待领 ZIP。
terminal.cmd   查询模拟助手状态，对比中断失败与成功，最后查看助手是否空闲。
lifecycle.cmd  模拟桌面启动失败，查看资源占用和失败阶段，再试启动。

默认面板可导入合成 PNG 和识别文字。可选的本机识别功能需另备仓库源码、Python 和模型。
本程序未签名。微信事件、助手终端、资源和服务启停均使用合成数据。
算力站在临时目录实际处理示例文件。未接入线上模型和真实微信，未安装宿主服务。
仓库 https://github.com/zzzcccyyyggg/Claude-Study
对应源码包 SHA-256 为 {digest}

独立检查隔离区与微信通信区
在命令提示符中运行 workspace-ctl.exe --offline compute status ws02 可查看隔离区命令计划。
运行 wxbridge.exe --home "%TEMP%\\Claude-Study-WX-Demo" version 可检查离线通信区版本。
如需读写隔离区副本，请按源码包 docs/ISOLATION-PARITY.md 创建独立的合成数据目录。
通信区的其他命令请始终显式传入专用的 --home，以免写入默认状态目录。
测试人工模式交接时，另用 WXBRIDGE_CONTROL_DIR 指向合成控制目录。
两个目录要分开。详见源码包 docs/WECHAT-WATCH-MODE.md。

电脑端控制入口
查看版本可在解压目录的命令提示符中运行 compute-station.exe --version。
其他控制命令可能写入当前用户的状态目录，stop 后 resume 不会清除停止标记。
复测控制命令请使用源码包 docs/COMPUTE-STATION-CLI.md 中的临时目录脚本。
当前体验包只提供离线控制面。pair 和 run 会固定拒绝真实 SSH 与常驻 worker。
"""


def sha(data):
    return hashlib.sha256(data).hexdigest()


def launcher(args, interactive):
    lines = ["@echo off", "setlocal DisableDelayedExpansion", "chcp 65001 >nul"]
    if "%LOCALAPPDATA%" in args:
        lines.append("if not defined LOCALAPPDATA exit /b 1")
    lines += ['"%~dp0station.exe" ' + args,
             'set "rc=%errorlevel%"', "if errorlevel 1 pause" if interactive else "pause",
             "exit /b %rc%", ""]
    return "\r\n".join(lines).encode("ascii")


def example(doc, count):
    source = (ROOT / "docs" / (doc + ".md")).read_text("utf-8")
    blocks = re.findall(r"^```jsonl\n(.*?)^```$", source, re.S | re.M)
    # The inbound exercise separates receipt and dispatch with an explanation.
    data = "".join(blocks) if doc == "INBOUND" else "".join(blocks[-1:])
    lines = data.splitlines()
    if len(lines) != count or not all(json.loads(line).get("op") for line in lines):
        raise ValueError("Invalid example in " + doc)
    return data.encode("utf-8")


def assemble(programs, digest):
    files = {
        **{name + ".exe": programs[name] for name in PROGRAMS},
        "说明.txt": (README.format(digest=digest) + DECODER_NOTICE).replace("\n", "\r\n").encode("utf-8-sig"),
        "demo.cmd": launcher("-offline-panel demo", True),
        "owner.cmd": launcher("-offline-owner", True),
        "owner-mac.cmd": launcher("-offline-owner mac", True),
        "resume.cmd": launcher(r'-offline-panel-store "%LOCALAPPDATA%\Claude-Study-Session"', True),
        "empty.cmd": launcher("-offline-panel", True),
    }
    for key, (doc, count) in EXAMPLES.items():
        files[key + ".jsonl"] = example(doc, count)
        files[key + ".cmd"] = launcher(f'-offline-zones < "%~dp0{key}.jsonl"', False)
    files["SHA256SUMS.txt"] = "".join(
        f"{sha(body)}  {name}\r\n" for name, body in files.items()
    ).encode("utf-8")
    return files


def main():
    package_source()
    digest = sha((DIST / ARCHIVE).read_bytes())
    env = dict(os.environ, GOOS="windows", GOARCH="amd64", GOAMD64="v1", GOENV="off",
               CGO_ENABLED="0", GOTOOLCHAIN="local", GOWORK="off", GOPROXY="off",
               GONOPROXY="none", GOVCS="*:off", GOFLAGS="-buildvcs=false -trimpath -mod=readonly",
               GOSUMDB="off", GOTELEMETRY="off")
    with tempfile.TemporaryDirectory(dir=DIST) as tmp:
        out = Path(tmp) / NAME
        subprocess.run(["go", "build", "-o", str(Path(tmp)) + os.sep, *("./cmd/" + name for name in PROGRAMS)],
                       cwd=ROOT, env=env, check=True)
        files = assemble({name: (Path(tmp) / (name + ".exe")).read_bytes() for name in PROGRAMS}, digest)
        with zipfile.ZipFile(out, "x") as archive:
            for name, data in files.items():
                entry = zipfile.ZipInfo("Claude-Study/" + name)
                entry.create_system = 3
                entry.external_attr = (stat.S_IFREG | 0o644) << 16
                archive.writestr(entry, data, compress_type=zipfile.ZIP_DEFLATED, compresslevel=6)
        checksum = sha(out.read_bytes())
        sidecar = Path(tmp) / (NAME + ".sha256")
        sidecar.write_bytes(f"{checksum}  {NAME}\n".encode("ascii"))
        out.replace(DIST / NAME)
        sidecar.replace(DIST / sidecar.name)
    print(f"{len(files)} files in dist/{NAME}")
    print(f"SHA-256 {checksum}")


if __name__ == "__main__":
    try:
        main()
    except (OSError, ValueError, subprocess.CalledProcessError) as exc:
        raise SystemExit(str(exc)) from None
