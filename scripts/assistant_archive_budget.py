"""Pack a boundary-length member, cold-reopen the chat and unpack the issued ZIP."""

import base64
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))
from assistant_folder import SECOND, deny, get_member, listing
from assistant_pc import answer, pc, submit_message, unpacked_path
from assistant_put import put
from bootstrap import check
from chunks import PEER, station
from demo import build
from host_files import message
from reattach import supervised
from results import delivery

INPUT = {"a.txt": b"first\n", "b.txt": "第二份资料\n".encode()}
OTHER = "项目/说明.txt"


def source(size):
    prefix = "素材/" + ("样" * 76 + "/") * 4
    name = prefix + "a" * (size - len(prefix.encode("utf-8")) - 4) + ".txt"
    check(len(name.encode("utf-8")) == size, "路径长度不符")
    return name


def pack(step, checkpoint, *, legacy=False, size=981):
    check(legacy or size == 981, "新版测试只生成能解包的成员")
    key, files = submit_message(step, "codex", INPUT, "请将不同目录下的两份资料打包")
    check(step("station-mode", mode="multi")["slot"] == 1, "初始站点不符")
    oversized, selected = source(982), source(size)
    for src, dst, body in [(files[0], oversized, INPUT["a.txt"]), (files[1], OTHER, INPUT["b.txt"])]:
        put(step, key, [src], dst, [dst], [len(body)])
    if not legacy:
        before = checkpoint.read_bytes()
        for paths in ((oversized, OTHER), (OTHER, oversized)):
            deny(step, key, ["run", "ZIP打包", *paths, "--bg"])
        check(step.runs == 0 and checkpoint.read_bytes() == before,
              "超长成员已创建任务或改变待处理回合")
    if selected != oversized:
        put(step, key, [files[0]], selected, [selected], [len(INPUT["a.txt"])])
    argv = [*SECOND, "run", "ZIP打包", selected, OTHER]
    result = pc(step, key, argv, "completed")
    check(result["slot"] == 2 and result["exit_code"] == 0 and result["task"] == "ZIP打包" and result["requests"][0] == "run"
          and result["requests"][-1] == "get" and "put" not in result["requests"]
          and step.runs == 1, "调整路径后的提交次数或站点有误")
    return key, result, argv


def claim(step, request, *, legacy=False, size=981):
    check(not step("runtime-status")["stations"], "恢复历史时重新启动了站端")
    offer = answer(step, request)
    name = "packed-" + request[1]["job"] + ".zip"
    check(offer["file"]["name"] == name and offer["file"]["status"] == "offered", "缺少打包回执")
    result = message(step, "claim-boundary", PEER, "reply", text="/取 " + name)
    check(result["to"] == PEER and result["attachment"]["name"] == name, "领取会话或文件不符")
    raw = base64.b64decode(result["attachment"]["data"], validate=True)
    check(len(raw) == offer["file"]["size"], "文件长度不符")
    with zipfile.ZipFile(io.BytesIO(raw)) as package:
        check(package.namelist() == [source(size), OTHER], "成员顺序、逻辑路径或批次前缀不符")
        for member, body in zip(package.infolist(), INPUT.values(), strict=True):
            check(member.compress_type == zipfile.ZIP_DEFLATED and package.read(member) == body,
                  "打包方法或成员内容不符")
            if legacy:
                check(len(member.extra) == 9 and member.extra.startswith(b"UT\x05\x00\x01"),
                      "旧版成员丢失了扩展时间戳")
            else:
                check(member.date_time == (1980, 1, 1, 0, 0, 0) and not member.extra,
                      "新包保留了上传时间")
    delivery(step, result["receipt"], PEER, "ack")
    repeated = message(step, "again-boundary", PEER, "reply", text="/取 " + name)
    check("attachment" not in repeated and "receipt" not in repeated, "同一结果被重复领取")
    return raw


def unpack(step, raw):
    step("station-mode", mode="multi")
    key, paths = submit_message(step, "claude", {"回传.zip": raw}, "请解开已领取的资料")
    task = pc(step, key, [*SECOND, "run", "ZIP解包", *paths], "completed")
    check(task["slot"] == 2 and task["task"] == "ZIP解包" and step.runs == 1, "解包任务不符")
    root = unpacked_path(task, 2, sum(map(len, INPUT.values())))
    longest = root + source(981)
    check(len(longest.encode("utf-8")) == 1024, "解包路径未达到上限")
    check(listing(step, key, root + "项目/") == {"说明.txt": len(INPUT["b.txt"])}, "第二份文件丢失")
    get_member(step, (key, task["job"], longest, INPUT["a.txt"]), "data/transfer/out/临界结果.txt")


def exercise(binary, root):
    total = 0
    archives = []
    for _ in range(2):
        with tempfile.TemporaryDirectory(prefix="archive-round-", dir=root) as tmp:
            folder = Path(tmp)
            store = folder / "state"
            with supervised(binary, folder, store) as step:
                request = pack(step, store / "session.json")
                total += step.count
            with station(binary, folder, store) as step:
                archives.append(claim(step, request))
                total += step.count
    check(archives[0] == archives[1], "两次独立上传所得的 ZIP 字节不同")
    with tempfile.TemporaryDirectory(prefix="archive-unpack-", dir=root) as tmp:
        with supervised(binary, Path(tmp), Path(tmp) / "state") as step:
            unpack(step, archives[0])
            total += step.count
    print("两次独立打包、重开和领取的 ZIP 字节一致。982 字节的成员在提交前拒绝，981 字节的成员解包后为 1,024 字节。")
    return total, 5


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-archive-budget-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
