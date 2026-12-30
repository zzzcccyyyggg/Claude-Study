"""Verify per-turn project sync, conflict backups and private file collection."""

import base64
import hashlib
import os
from pathlib import Path
import sys
import tempfile
import time

sys.dont_write_bytecode = True
from assistant_folder import SECOND, deny, listing, usage
from assistant_pc import pc, submit_message
from assistant_put import put
from bootstrap import check
from chunks import PEER
from demo import build
from host_files import message
from results import delivery
from vm_files import policy, vm_session


ROOT = "data/transfer/in"
PROJECT = "/home/dev/项目/in"
ORIGINAL = "第一份合成资料。\n".encode()
EDITED = b"Edited fixture.\n"
DISTINCT = b"Another session.\n"
FILES = {"a.txt": ORIGINAL, "b.txt": EDITED, "copy.txt": EDITED}
OTHER = {"d.txt": DISTINCT, "c.txt": ORIGINAL}
READ = ["vm", "取", "项目/in/a.txt"]
SECOND_READ = ["vm", "取", "项目/in/d.txt"]
SYNC = ["sync", ROOT]


def sync(step, key, files, needed, *, dry=False, cold=False, conflict="", args=()):
    argv = list(args) or ["sync", *(["--试运行"] if dry else []), ROOT]
    result = pc(step, key, [*SECOND, *argv], "pc-sync")
    entries, needs, size = len(files), len(needed), sum(map(len, needed))
    backups = [conflict] if conflict else []
    ops = ["begin", "manifest", "plan"] + (["abort"] if dry else ["blob"] * needs + ["commit"])
    trace = ["status"] + (["vm.ensure"] if cold else []) + ["sync.project"] * len(ops)
    check(result["slot"] == 2 and result["project"] == "in" and result["path"] == PROJECT
          and result["exit_code"] == 0 and result["dry_run"] is dry and result["entries"] == entries
          and result["needs"] == needs and result["bytes"] == size and result["backups"] == backups
          and result["deletes"] == [] and result["ops"] == ops and result["requests"] == trace, result)
    if dry:
        expected = (f"试运行：清单 {entries} 项，预计传输 {needs} 份不同内容（{size} 字节），"
                    f"删除 0 项，备份 {len(backups)} 项")
    else:
        expected = f"已同步到 {PROJECT}，清单 {entries} 项，传输 {needs} 份内容，删除 0 项"
    if conflict and not dry:
        backup = result["backup_dir"]
        check(backup.startswith("/home/dev/.pc/sync/盖掉之前/"), result)
        expected += f"\n虚拟机里改过的文件已备份到 {backup}\n  {conflict}"
    else:
        check("backup_dir" not in result, result)
    check(result["stdout"] == expected, result)
    return result.get("backup_dir")


def prepare(step):
    check(step("station-mode", mode="multi")["slot"] == 1, "初始站点有误")
    connection = dict(environments=["ws01"], config=dict(outAuto=False))
    check(step("bridge-tick", tick=dict(connection=connection))["state"] == "running", "工作区未就绪")
    first, paths = submit_message(step, "codex", FILES, "请将这三份资料同步到客机")
    other, second = submit_message(step, "claude", OTHER, "请单独同步这两份资料")
    check(all(first[k] != other[k] for k in first), "两个请求未分开")
    policy(step, ["task"])
    deny(step, first, SYNC)
    policy(step, ["task", "native"])
    deny(step, first, ["sync", "data/transfer/out"])
    deny(step, first, ["sync", ROOT + "/a.txt"])
    deny(step, first, ["sync", "--未知", ROOT])
    deny(step, dict(first, thread=other["thread"]), SYNC)
    pc(step, first, ["pc", "--站", "3", *SYNC])
    step("file-unlink")
    deny(step, first, SYNC)
    step("file-link")
    check(not step("runtime-status")["stations"], "未获授权的同步启动了算力站")
    return first, paths, other, second


def read(step, key, command, data):
    item = pc(step, key, [*SECOND, *command], "pc-vm-get")
    trace = item["requests"]
    leaf = command[-1].rsplit("/", 1)[1]
    check(item["slot"] == 2 and item["exit_code"] == 0 and item["bytes"] == len(data)
          and trace == ["status", "vm.files.get"] and item["path"].startswith("成果/")
          and item["renamed"] is (item["path"] != "成果/" + leaf), item)
    usage(step, key, item["path"], 1, 0, len(data))
    return item["path"]


def edit_guest(step, key, local, leaf, data):
    source = "素材/修改.txt"
    put(step, key, [local], source, [source], [len(data)])
    edit = pc(step, key, [*SECOND, "vm", "放", "--yes", source, "项目/in/" + leaf], "pc-vm-put")
    check(edit["path"] == PROJECT + "/" + leaf and edit["requests"] == ["status", "vm.files.put"]
          and edit["bytes"] == len(data), edit)
    return source


def conflict(step, first, paths):
    edit_guest(step, first, paths[1], "a.txt", EDITED)
    sync(step, first, FILES, [ORIGINAL], dry=True, conflict="a.txt")
    changed = read(step, first, READ, EDITED)
    sync(step, first, FILES, [ORIGINAL], conflict="a.txt")
    sync(step, first, FILES, [])
    original = read(step, first, READ, ORIGINAL)
    check(changed != original and listing(step, first, "成果") ==
          {changed.split("/", 1)[1]: len(EDITED), original.split("/", 1)[1]: len(ORIGINAL)},
          "同步覆盖了先前取出的修改稿")
    return original


def backup_copy(step, other, paths, first):
    source = edit_guest(step, other, paths[0], "c.txt", DISTINCT)
    backup = sync(step, other, OTHER, [ORIGINAL], conflict="c.txt")
    saved = backup + "/c.txt"
    deny(step, first, ["vm", "取", saved])
    deny(step, other, ["vm", "放", "--yes", source, saved])
    deny(step, other, ["vm", "取", backup + "/d.txt"])
    return read(step, other, ["vm", "取", saved], DISTINCT)


def collect(step, key, path, name, data):
    argv = ["get", path, "data/transfer/out/" + name]
    reply = pc(step, key, [*SECOND, *argv], "pc-get")
    check(reply["slot"] == 2 and reply["path"] == path and reply["name"] == name
          and reply["size"] == len(data) and reply["requests"] == ["get"]
          and reply["sha256"] == hashlib.sha256(data).hexdigest(), reply)
    deny(step, key, argv)
    done = step("assistant", id=key["id"], assistant=dict(use_result=True))
    check(done["steps"] == ["wait", "after"] and done["next"] == "completed"
          and all(done[k] == v for k, v in key.items()), done)
    step("advance", "flushed", seconds=3)
    offer = step("dispatch-peek", "outbox")
    check(offer["to"] == PEER and offer["request"] == key["id"] and "attachment" not in offer
          and offer["file"]["status"] == "offered" and offer["file"]["name"] == name, offer)
    step("ack", id=offer["id"])
    claim = message(step, "claim-" + key["id"], PEER, "reply", text="/取 " + name)
    check(claim["to"] == PEER and claim["attachment"]["name"] == name
          and base64.b64decode(claim["attachment"]["data"], validate=True) == data, "私聊收到的内容不符")
    delivery(step, claim["receipt"], PEER, "ack")
    deny(step, key, SYNC)


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="assistant-sync-", dir=root) as tmp:
        with vm_session(binary, Path(tmp)) as step:
            first, paths, other, second_paths = prepare(step)
            distinct = [ORIGINAL, EDITED]
            sync(step, first, FILES, distinct, cold=True, dry=True,
                 args=["sync", "--带git", "--试运行", "--", "./data/transfer/in/"])
            deny(step, first, READ)
            sync(step, first, FILES, distinct)
            sync(step, first, FILES, [], args=["sync", "--带git", ROOT])
            print("1. 二号站试运行后没有写入项目。三份附件只上传两种内容，再次同步没有重复上传。")
            deny(step, other, READ)
            sync(step, other, OTHER, [DISTINCT, ORIGINAL])
            deny(step, first, SECOND_READ)
            deny(step, other, READ)
            pc(step, first, ["pc", *READ])
            original = conflict(step, first, paths)
            print("2. 客机改动触发冲突。试运行保留修改稿，正式同步备份后恢复了原件。")
            second = read(step, other, SECOND_READ, DISTINCT)
            deny(step, other, ["get", original])
            deny(step, first, ["get", second])
            # The local gateway counts every manifest and VM call against
            # the same one-second limit. Separate the two conflict rounds.
            time.sleep(1.1)
            backup = backup_copy(step, other, second_paths, first)
            collect(step, first, original, "还原稿.txt", ORIGINAL)
            collect(step, other, backup, "备份稿.txt", DISTINCT)
            step("dispatch-peek", "error")
            live, status = step("runtime-status"), step("status")
            worker, = live["stations"]
            check(worker["slot"] == 2 and worker["process"] and not worker["outstanding"]
                  and live["assistant"]["stats"]["submissions"] == 2 and not live["files"]["results"]
                  and not status["pending"] and not status["notices"], (live, status))
            count = step.count
        print("3. 另一回合从只读备份取出修改版。原私聊领回的原稿和备份稿均已核对摘要和字节。")
    return count, 1


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-sync-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
