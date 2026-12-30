"""Stage private attachments, restart the workspace, then run from station paths."""

import base64
import hashlib
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND, deny, empty, listing, usage
from assistant_pc import answer, pc, submit_message
from bootstrap import check
from chunks import PEER, station
from demo import build
from host_files import message
from reattach import supervised
from results import delivery


SMALL = {"a.txt": "第一份资料。\n".encode(), "b.txt": b"Second attachment.\n"}
SIZES = {k: len(v) for k, v in SMALL.items()}
LARGE = b"".join(f"Row {i:05d} - sample text.\n".encode("ascii") for i in range(12_288))
DIGEST = hashlib.sha256(LARGE).hexdigest()
DEST = "素材/资料/"
ORIGINAL = "素材/待校验.txt"
ALIAS = "素材/别名.txt"
PATHS = [DEST + k for k in SMALL]
ARCHIVE = [*SECOND, "run", "ZIP打包", *reversed(PATHS), "--bg"]
CHECKSUM = [*SECOND, "run", "文件校验", ALIAS, DIGEST]


def put(step, key, sources, destination, paths, sizes, *, default=False, repeated=False):
    prefix = ["pc"] if default else SECOND
    reply = pc(step, key, [*prefix, "put", *sources, destination], "pc-put")
    trace = []
    for size in sizes:
        trace.extend(["put", "xfer.pc", "chunk", "commit"] if not repeated and size > 256 << 10 else ["put"])
    check(reply["slot"] == (1 if default else 2) and reply["paths"] == paths and reply["sizes"] == sizes
          and reply["requests"] == trace and reply["exit_code"] == 0 and reply["stdout"]
          and "job" not in reply, reply)
    if repeated:
        check("没有再传" in reply["stdout"], reply)


def inspect(step, pack, verify):
    check(listing(step, pack, "素材") == {"资料": None} and listing(step, pack, DEST) == SIZES,
          "二号站打包目录不符")
    usage(step, pack, None, 2, 2, sum(SIZES.values()))
    check(listing(step, pack, "素材", default=True) == {"一号站": None}, "一号站目录不符")
    check(listing(step, pack, "素材/一号站", default=True) == SIZES, "一号站附件不符")
    check(listing(step, verify, "素材") == {"别名.txt": len(LARGE)}, "校验回合看到的文件不符")
    usage(step, verify, ALIAS, 1, 0, len(LARGE))


def move(step, key, source, target):
    result = pc(step, key, [*SECOND, "mv", source, target], "pc-mv")
    check(result["slot"] == 2 and result["exit_code"] == 0 and result["requests"] == ["mv"]
          and source in result["stdout"] and target in result["stdout"], result)


def manage(step, pack, verify, paths):
    first, second = PATHS
    scratch = "素材/临时/"
    extra = "素材/副本.txt"
    renamed = "中间稿.txt"
    put(step, pack, paths, scratch, [scratch + k for k in SMALL], list(SIZES.values()))
    put(step, pack, paths[:1], extra, [extra], [SIZES["a.txt"]])
    deny(step, pack, ["mv", first, second])
    deny(step, pack, ["mv", first, "素材/未知目录/文件.txt"])
    deny(step, pack, ["mv", first, DEST + "改名.csv"])
    deny(step, verify, ["mv", first, ALIAS])
    deny(step, verify, ["rm", first])
    deny(step, pack, ["rm", "-r", "/"])
    deny(step, pack, ["rm", "-r", "素材"])
    deny(step, pack, ["rm", scratch.rstrip("/")])
    move(step, pack, first, DEST + renamed)
    move(step, pack, DEST + renamed, scratch)
    check(listing(step, pack, scratch) == {**SIZES, renamed: SIZES["a.txt"]}, "移动后的临时目录不符")
    deny(step, pack, ["ls", first, "--json"])
    move(step, pack, scratch + renamed, first)
    usage(step, pack, scratch, 2, 0, sum(SIZES.values()))
    cleared = pc(step, pack, [*SECOND, "rm", "-r", scratch.rstrip("/"), extra], "pc-rm")
    check(cleared["slot"] == 2 and cleared["exit_code"] == 0 and cleared["removed"] == 4
          and cleared["requests"] == ["rm", "rm"] and cleared["stdout"], cleared)
    missing = pc(step, pack, [*SECOND, "rm", "-f", extra], "pc-rm")
    check(missing["slot"] == 2 and missing["exit_code"] == missing["removed"] == 0
          and not missing["requests"] and not missing["stdout"], missing)
    move(step, verify, ORIGINAL, ALIAS)


def prepare(step):
    pack, paths = submit_message(step, "codex", SMALL, "请将两份资料暂存到二号站")
    command = ["put", *paths, DEST]
    deny(step, pack, command)
    check(step("station-mode", mode="multi")["slot"] == 1, "初始站点错误")
    pc(step, pack, ["pc", "--站", "3", *command])
    deny(step, dict(pack, thread="ext-claude"), command)
    deny(step, pack, ["put", "data/transfer/in/不存在.txt", DEST])
    deny(step, pack, ["put", *paths, "素材/../资料/"])
    step("file-unlink")
    deny(step, pack, command)
    step("file-link")
    check(not step("runtime-status")["stations"], "被拒绝的上传启动了站端")
    put(step, pack, paths, DEST, PATHS, list(SIZES.values()))
    check(listing(step, pack, DEST) == SIZES and not step.runs, "仅上传时发生了计算")
    return pack, paths


def stage(step, pack, paths, checkpoint):
    waiting, = step("assistant-status", mode="collect")["items"]
    check(waiting["can_compute"] and all(waiting[k] == v for k, v in pack.items()), waiting)
    empty(step, pack)
    pc(step, pack, ARCHIVE)
    check(not step("runtime-status")["stations"], "整站重启后恢复了旧文件")
    verify, source = submit_message(step, "claude", {"记录.txt": LARGE}, "请改名并核对摘要")
    before = checkpoint.read_bytes()
    deny(step, pack, ["put", *source, ALIAS])
    deny(step, verify, ["put", *paths, DEST])
    put(step, pack, paths, DEST, PATHS, list(SIZES.values()))
    put(step, verify, source, ORIGINAL, [ORIGINAL], [len(LARGE)])
    put(step, verify, source, ORIGINAL, [ORIGINAL], [len(LARGE)], repeated=True)
    manage(step, pack, verify, paths)
    empty(step, pack, default=True)
    pc(step, pack, ["pc", *ARCHIVE[3:]])
    put(step, pack, paths, "素材/一号站/", ["素材/一号站/" + k for k in SMALL], list(SIZES.values()), default=True)
    inspect(step, pack, verify)
    deny(step, pack, ["ls", ALIAS, "--json"])
    deny(step, verify, ["du", DEST, "--json"])
    deny(step, pack, ["run", "ZIP打包", PATHS[0], ALIAS])
    deny(step, verify, ["run", "文件校验", PATHS[0]])
    deny(step, pack, ["run", "ZIP打包", "素材/一号站/a.txt"])
    check(before == checkpoint.read_bytes(), "站端暂存文件被写入会话历史")
    step("file-unlink")
    deny(step, pack, ["rm", PATHS[0]])
    deny(step, verify, ["mv", ALIAS, ORIGINAL])
    pc(step, pack, ARCHIVE)
    pc(step, verify, CHECKSUM)
    step("file-link")
    row = step("restart-workspace", "restarted")
    check(row["stations"] == 2 and not row["jobs"] and not row["uploads"] and not step.runs, row)
    inspect(step, pack, verify)
    return verify


def compute(step, pack, verify):
    start = pc(step, pack, ARCHIVE, "submitted")
    check(start["slot"] == 2 and start["task"] == "ZIP打包" and start["requests"] == ["run"], start)
    deny(step, pack, ["rm", PATHS[0]])
    hashed = pc(step, verify, CHECKSUM, "completed")
    deny(step, verify, ["mv", ALIAS, ORIGINAL])
    trace = hashed["requests"]
    check(hashed["slot"] == 2 and hashed["task"] == "文件校验" and ALIAS.split("/")[-1] in hashed["result"]
          and DIGEST in hashed["result"] and trace[0] == "run" and set(trace[1:]) <= {"wait"}, hashed)
    done = pc(step, pack, [*SECOND, "wait", start["job"]], "completed")
    trace = done["requests"]
    check(done["slot"] == 2 and done["job"] == start["job"] and done["state"] == "done"
          and set(trace[:-1]) == {"wait"} and trace[-1] == "get" and step.runs == 2, done)
    name = f"packed-{done['job']}.zip"
    result = listing(step, pack, "成果")
    check(list(result) == [name] and result[name] > 0, result)
    return (pack, done, ARCHIVE), (verify, hashed, CHECKSUM), name, result[name]


def collect(step, pack, verify, name, size):
    offer = answer(step, pack)
    check(offer["file"]["name"] == name and offer["file"]["status"] == "offered"
          and offer["file"]["size"] == size, offer)
    claim = message(step, "claim", PEER, "reply", text="/取 " + name)
    check(claim["to"] == PEER and claim["attachment"]["name"] == name, "收件人或文件名不符")
    raw = base64.b64decode(claim["attachment"]["data"], validate=True)
    check(len(raw) == size, "站端记录与领取长度不符")
    with zipfile.ZipFile(io.BytesIO(raw)) as package:
        check(package.namelist() == list(reversed(SMALL)) and all(package.read(k) == v for k, v in SMALL.items()),
              "压缩包的顺序、名称或内容不符")
    delivery(step, claim["receipt"], PEER, "ack")
    check("file" not in answer(step, verify), "校验结果混入了压缩包")
    step("dispatch-peek", "error")
    live, route = step("runtime-status"), step("status")
    stats = live["assistant"]["stats"]
    check(not live["stations"] and not stats["submissions"] and stats["recovered"] == 2
          and not route["pending"] and not route["notices"] and route["slot"] == 1, (live, route))


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="put-", dir=root) as tmp:
        folder = Path(tmp)
        store = folder / "state"
        with supervised(binary, folder, store) as step:
            pack, paths = prepare(step)
            count = step.count
        with supervised(binary, folder, store) as step:
            verify = stage(step, pack, paths, store / "session.json")
            print("1. 整站重启清空暂存目录。重新上传、移动和清理副本后，管理进程重启保留两站各自的文件。")
            requests = compute(step, pack, verify)
            count += step.count
            print("2. 二号站按指定顺序打包，另一个回合校验改名后的 300 KiB 文件，执行任务时均未重复上传。")
        with station(binary, folder, store) as step:
            collect(step, *requests)
            count += step.count
            print("3. 原私聊领回 ZIP 和校验值，已逐项核对压缩包中的顺序、名称和内容。")
    return count, 3


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-put-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
