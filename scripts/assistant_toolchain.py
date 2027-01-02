"""Exercise synthetic tool receipts and return a synced attachment to its chat."""

import os
from pathlib import Path
import re
import sys
import tempfile
import time

sys.dont_write_bytecode = True
from assistant_folder import SECOND, deny
from assistant_pc import pc, submit_message
from assistant_sync import collect, read, sync
from bootstrap import check
from chunks import PEER
from demo import build
from vm_files import policy, vm_session


CONTENT = "合成的工具链核对记录。\n".encode()
FILES = {"记录.txt": CONTENT}
READ = ["vm", "取", "项目/in/记录.txt"]
GO = "go@1.26"
JAVA = "java@21"
MAVEN = "maven@3.9"
CATALOG = (
    ("java@17", "17.0.21.1+2"), (JAVA, "21.0.13.1+2"),
    ("node@20", "20.20.2"), ("node@22", "22.23.5"),
    ("python@3.11", "3.11.18+20261124"), ("python@3.12", "3.12.16+20261124"),
    (GO, "1.26.11"), ("go@1.27", "1.27.4"),
    ("maven@3.9", "3.9.16"), ("gradle@8", "8.14.8"),
)
BASIC = "jq rsync bc wget zstd sqlite3 openssh-client cmake netcat-openbsd strace lsof htop".split()
# The PC client sends fixed amd64 checksums. No download is performed.
PINS = {
    GO: "9849f4e04ee35303714e34fbc3ac8ab44ea3e448a95aa182f91e3b9b79c710ec",
    MAVEN: "80ffca22aed9e8b9713a232f3394fd81d7f20322df75efdb2b047dbd3e3a23bb",
    JAVA: "bb8a93f9ae6e7a693b2b721e85dbeff26ae1a77447985a8d7afcdd9c7cf6222e",
    "node@24": "48cc0e21e048790e54c0cf5749c2725005313d652651c40b7a21feb9697aaf75",
    "python@3.10": "1780de9ddda04e956d2a4a0ad09b7f5667d92f4f12cd0881ec939de5d542903f",
    "python@3.13": "86ed5fcc8f99d3d85dad7336af68e914d9ce3559dc760dd6cf1f2d06df6601d5",
}


def inventory(installed):
    return "\n".join(f"{name}  {'已安装' if installed and name == GO else '可安装'} {version}"
                     for name, version in CATALOG)


def prepare(step):
    check(step("station-mode", mode="multi")["slot"] == 1, "初始站点有误")
    connection = dict(environments=["ws01"], config=dict(outAuto=False))
    check(step("bridge-tick", tick=dict(connection=connection))["state"] == "running", "工作区未就绪")
    key, _ = submit_message(step, "codex", FILES, "核对工具链后请同步并交还附件")
    other, _ = submit_message(step, "claude", {"对照.txt": b"Independent check.\n"}, "另行核对工具清单")
    check(all(key[k] != other[k] for k in key), (key, other))
    policy(step, ["task"])
    deny(step, key, ["toolchain", "list"])
    policy(step, ["task", "native"])
    invalid = [["add", "go@9999"], ["rm", "go"], ["apt"], ["apt", "jq", "jq"],
               ["apt", "--组", "未知"], ["apt", *[f"pkg{i}" for i in range(33)]]]
    for args in invalid:
        deny(step, key, ["toolchain", *args])
    deny(step, dict(key, thread="ext-claude"), ["toolchain", "rm", GO])
    deny(step, dict(key, handle=key["handle"] + "x"), ["toolchain", "apt", "jq"])
    pc(step, key, ["pc", "--站", "3", "toolchain", "list"])
    step("file-unlink")
    deny(step, key, ["toolchain", "rm", GO])
    step("file-link")
    check(not step("runtime-status")["stations"], "被拒绝的请求启动了算力站")
    return key, other


def history(step, key, other, mine, theirs):
    for owner, jobs in ((key, mine), (other, [theirs])):
        rows = pc(step, owner, [*SECOND, "jobs"], "jobs")
        expected = [dict(id=r["job"], task=r["task"], state=r["state"]) for r in reversed(jobs)]
        # The fixture returns code 0 or 1. Compare the original millisecond
        # receipt, not the seconds rounded to two decimals in stderr.
        lines = [r["stderr"].splitlines()[0] + f"  退出码 {r['exit_code']}，用时 {r['duration_ms']} 毫秒"
                 for r in reversed(jobs)]
        check(rows["slot"] == 2 and rows["jobs"] == expected
              and rows["exit_code"] == 0 and rows["stdout"] == "\n".join(lines), rows)
    deny(step, key, ["wait", theirs["job"]])
    deny(step, other, ["wait", mine[0]["job"]])
    for owner, prior in ((key, mine[0]), (key, mine[-1]), (other, theirs)):
        # With no station prefix the client finds the owned job on slot two.
        result = pc(step, owner, ["pc", "wait", prior["job"]], "pc-tool-wait")
        fields = ("id", "slot", "job", "task", "state", "fixture", "duration_ms", "exit_code", "stdout")
        check(result["requests"] == ["exec.read"] and all(result[k] == prior[k] for k in fields)
              and result["stderr"] == prior["stderr"].split("\n", 1)[1], result)
    live = step("runtime-status")
    check([row["slot"] for row in live["stations"]] == [2], "查回执启动了其他站点")
    done = step("assistant", id=other["id"], assistant=dict(answer="已确认工具清单"))
    check(done["steps"] == ["wait", "after"] and done["next"] == "completed"
          and all(done[k] == v for k, v in other.items()), done)
    step("advance", "flushed", seconds=3)
    note = step("dispatch-peek", "outbox")
    check(note["request"] == other["id"] and note["to"] == PEER and "file" not in note
          and note["parts"] == ["[claude] 已确认工具清单"], note)
    step("ack", id=note["id"])
    deny(step, other, ["wait", theirs["job"]])


def tools(step, key, other, arm64):
    jobs = set()

    def call(args, text, *, failed=False, cold=False, slot=2, packages=None, owner=key):
        prefix = SECOND if slot == 2 else ["pc"]
        result = pc(step, owner, [*prefix, "toolchain", *args], "pc-toolchain")
        op, job = args[0], result["job"]
        expected = dict(op=op)
        if op == "apt":
            expected["packages"] = args[1:] if packages is None else packages
        if op in ("add", "rm"):
            expected["tool"] = args[1]
        if op == "add":
            expected["sha256"] = PINS[args[1]]
        trace = ["status"]
        if cold:
            trace.append("vm.ensure")
            if op in ("add", "apt"):
                trace.append("status")
        trace.extend(["toolchain", "exec.read"])
        check(re.fullmatch(r"vm-[A-Za-z0-9_-]{1,61}", job) and job not in jobs
              and result["fixture"] is True and result["slot"] == slot
              and result["task"] == "虚拟机工具链" and result["requests"] == trace
              and result["request"] == expected and result["stdout"] == text, result)
        jobs.add(job)
        duration = result["duration_ms"]
        check(type(duration) is int and duration >= 0, result)
        state, label, code = ("failed", "失败", 1) if failed else ("done", "已完成", 0)
        stderr = f"{job}  虚拟机工具链  {label}\n任务 {job} 退出码 {code}，用时 {duration / 1000:.2f} 秒"
        check(result["state"] == state and result["exit_code"] == code and result["stderr"] == stderr, result)
        return result

    initial = call(["list"], inventory(True), cold=True)
    # These three versions are present only in the client catalog.
    def rejected(name):
        missing = pc(step, key, [*SECOND, "toolchain", "add", name], "pc-toolchain")
        check(missing["slot"] == 2 and missing["fixture"] is True and missing["state"] == "rejected"
              and missing["request"] == dict(op="add", tool=name, sha256=PINS[name])
              and missing["requests"] == ["status", "toolchain"] and "job" not in missing
              and missing["exit_code"] == 1 and missing["stdout"] == ""
              and missing["stderr"] == "invalid toolchain request", missing)
    for name in ("node@24", "python@3.10", "python@3.13"):
        rejected(name)
    # PC digests are x86-64 even on an ARM host. The guest must reject the
    # foreign Go archive. Maven has the same digest on both architectures.
    if arm64:
        rejected(GO)
        installed = call(["apt", "jq"], "系统包记录已存在")
    else:
        installed = call(["add", GO], "安装记录已存在 go@1.26 1.26.11")
    absent_tool = call(["add", MAVEN if arm64 else JAVA], "离线环境没有此工具包，未下载安装", failed=True)
    theirs = call(["list"], inventory(True), owner=other)
    history(step, key, other, [initial, installed, absent_tool], theirs)
    # Start a fresh one-second gateway window after reading both job histories.
    time.sleep(1.1)
    if not arm64:
        call(["apt", "jq"], "系统包记录已存在")
    absent = "离线环境缺少系统包，未安装 "
    call(["apt", "jq", "sqlite3"], absent + "sqlite3", failed=True)
    call(["apt", "--组", "基础"], absent + " ".join(BASIC[1:]), failed=True, packages=BASIC)
    call(["apt", "--组", "浏览器"], absent + "chromium", failed=True, packages=["chromium"])
    call(["rm", GO], "已移除离线安装记录 " + GO)
    call(["rm", GO], "没有这个工具链的安装记录", failed=True)
    call(["list"], inventory(False))
    stop = pc(step, key, [*SECOND, "vm", "stop"], "pc-vm-stop")
    check(stop["slot"] == 2 and stop["state"] == "off" and stop["requests"] == ["vm.stop"], stop)
    call(["apt", "jq"], "系统包记录已存在", cold=True)
    call(["list"], inventory(False))
    if arm64:
        call(["apt", "jq"], "系统包记录已存在", slot=1, cold=True)
    else:
        call(["add", GO], "安装记录已存在 go@1.26 1.26.11", slot=1, cold=True)
    call(["list"], inventory(True), slot=1)


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="assistant-toolchain-", dir=root) as tmp:
        with vm_session(binary, Path(tmp)) as step:
            key, other = prepare(step)
            print("1. 无权限、错站、回执不匹配和无效参数均被拒绝，未启动算力站。")
            # Inspect the built Linux program, not the Python host running it.
            with Path(binary).open("rb") as stream:
                header = stream.read(20)
            arm64 = header[:4] == b"\x7fELF" and header[18:20] == b"\xb7\x00"
            tools(step, key, other, arm64)
            print("2. 两个回合分别查回自己的任务。二号站客机重启后保留工具移除结果，一号站不受影响。")
            sync(step, key, FILES, [CONTENT])
            pc(step, key, ["pc", *READ])
            path = read(step, key, READ, CONTENT)
            collect(step, key, path, "核对记录.txt", CONTENT)
            deny(step, key, ["toolchain", "list"])
            step("dispatch-peek", "error")
            live, status = step("runtime-status"), step("status")
            check(sorted(s["slot"] for s in live["stations"]) == [1, 2]
                  and all(s["process"] and not s["outstanding"] for s in live["stations"])
                  and live["assistant"]["stats"]["submissions"] == 2 and not live["files"]["results"]
                  and status["slot"] == 1 and not status["pending"] and not status["notices"], (live, status))
            count = step.count
        print("3. 同一回合在二号站同步并取回附件，原私聊领取的文件与输入逐字节一致。")
    return count, 1


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-toolchain-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
