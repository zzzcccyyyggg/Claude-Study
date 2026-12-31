"""Retry a private ZIP directory on the same supervised station and deliver only its top level."""

import base64
from hashlib import sha256
import io
import json
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND
from assistant_multi_get import OTHER, OUT, denied
from assistant_pc import pc, submit_message, unpacked_path
from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, Lab, NORMAL, message
from reattach import supervised
from results import delivery
from turns import transfer


# The station lists each directory by name. Child directories follow the
# root files. The two receipts with the same basename must stay independent.
MEMBERS = {
    "01-回执.txt": b"public receipt\n",
    "02-明细.csv": b"id,qty\nA,2\n",
    "03-说明.txt": b"ready\n",
    "04-空.txt": b"",
    "内部/01-回执.txt": b"internal receipt\n",
    "内部/02-核对.txt": b"private notes\n",
    "内部/03-底稿.txt": b"working copy\n",
}
VISIBLE = {name: data for name, data in MEMBERS.items() if data and "/" not in name}
PRIVATE = {name: data for name, data in MEMBERS.items() if "/" in name}
# Notices follow the first successful write, including the later retry.
OFFERED = ["01-回执.txt", "03-说明.txt", "02-明细.csv"]
DROPPED = "本地算力站不在线（电脑没开机、没联网，或还没配对）\n没做完的再运行一次同样的命令会接着做（做好的不会重复传）。"
FAILED = {"write": "这里写不了", "failed": "收到的内容和校验对不上，再试一次"}


def prepare(step):
    step("station-mode", mode="multi")
    step("roster", roster=dict(contacts=[dict(name=PEER, agent="claude"), dict(name=OTHER, agent="codex")]))
    config = dict(environments=["ws01"], config=dict(outAuto=False))
    check(step("bridge-tick", tick=dict(connection=config))["state"] == "running", "通信区未就绪")
    archive = io.BytesIO()
    with zipfile.ZipFile(archive, "w") as package:
        for name, data in MEMBERS.items():
            package.writestr(zipfile.ZipInfo("交付/" + name), data)
    key, paths = submit_message(step, "claude", {"项目.zip": archive.getvalue()}, "取回交付目录，内部文件只留在工作区")
    task = pc(step, key, [*SECOND, "run", "ZIP解包", *paths], "completed")
    folder = unpacked_path(task, len(MEMBERS), sum(map(len, MEMBERS.values()))) + "交付"
    return key, task["job"], [*SECOND, "get", "-r", folder, OUT.rstrip("/")]


def fetch(step, project, states, summary, faults=(), exit_code=0):
    key, job, argv = project
    request = dict(thread=key["thread"], handle=key["handle"], argv=argv)
    if faults:
        request["tree_events"] = [dict(index=index, code=code) for index, code in faults]
    result = step("assistant-pc", "pc-get", id=key["id"], pc=request)
    check(result["job"] == job and result["work"] == "ws01" and result["slot"] == 2
          and result["id"] == key["id"] and result["exit_code"] == exit_code, result)
    check(result.get("stderr", "") == (DROPPED if exit_code == 3 else ""), result.get("stderr"))
    rows = result["files"]
    check([item["state"] for item in rows] == states.split(), rows)
    lines = ["跳过 04-空.txt（链接、特殊文件或名字这里放不了）"]
    for i, (item, (name, data)) in enumerate(zip(rows, MEMBERS.items()), 1):
        src, dest = argv[-2] + "/" + name, OUT + name
        check(item["path"] == src and item["local"] == dest and item["name"] == name.split("/")[-1], item)
        state = item["state"]
        reason = dict(faults).get(i)
        check(item.get("reason") == reason, item)
        if state in ("done", "kept"):
            check(item["size"] == len(data) and item["sha256"] == sha256(data).hexdigest(), item)
        else:
            check("size" not in item and "sha256" not in item, item)
        if state == "done":
            lines.append(f"已取到 {dest}（{len(data)} B）")
        elif state == "failed":
            lines.append(f"没取到 「{src}」：{FAILED[reason]}")
        attempted = state == "done" or reason in ("failed", "offline")
        check(item["requests"] == (["get"] if attempted else []), item)
    check(result["stdout"] == "\n".join([*lines, summary]), (result["stdout"], lines, summary))
    return [row["local"] for row in rows if row["state"] == "done"]


def restart(step, expected):
    previous = step("runtime-status")["files"]["results"]
    result = step("restart-workspace", "restarted")
    check(result["stations"] == step.runs == 1 and not result["jobs"] and not result["uploads"], result)
    check(previous == step("runtime-status")["files"]["results"] == expected, "重启改变了暂存的顶层文件")


def resume(step, project, snapshot):
    received = fetch(step, project, "done failed done skipped done offline",
                     "共：取到 3 个（38 B），跳过 1 个，失败 1 个。", [(2, "write"), (6, "offline")], 3)
    restart(step, 2)
    key, _, argv = project
    before = snapshot.read_bytes()
    pc(step, dict(key, handle="term_other"), argv)
    pc(step, key, ["pc", "--站", "1", *argv[3:]])
    check(snapshot.read_bytes() == before, "拒绝其他终端和其他站点时改动了存档")
    received += fetch(step, project, "kept done kept skipped kept failed done",
                      "共：取到 2 个（24 B），跳过 1 个，本地已经有的没覆盖 3 个（要覆盖加 -f），失败 1 个。",
                      [(6, "failed")], 1)
    restart(step, 3)
    received += fetch(step, project, "kept kept kept skipped kept done kept",
                      "共：取到 1 个（14 B），跳过 1 个，本地已经有的没覆盖 5 个（要覆盖加 -f）。")
    repeated = fetch(step, project, "kept kept kept skipped kept kept kept",
                     "共：取到 0 个（0 B），跳过 1 个，本地已经有的没覆盖 6 个（要覆盖加 -f）。")
    check(not repeated and step.runs == 1 and sorted(received) == sorted(OUT + n for n, b in MEMBERS.items() if b),
          "解包任务或已成功取回的文件发生重复传输")


def migrate(lab, store, target, project):
    key, job, argv = project
    folder = target.parent / "directory"
    count = transfer(lab, "host-export", store, folder)
    files = tree(folder)
    root = "home/ws01/" + OUT
    top = {k[len(root):]: data for k, data in files.items() if k.startswith(root)}
    check(HISTORY not in files and top == VISIBLE, "顶层出件含有私有或空文件")
    result = json.loads(files["study/bridges/ws02.json"])["tasks"][key["id"]]["result"]["tree"]
    saved = result["files"]
    expected = {OUT + name: (argv[-2] + "/" + name, data) for name, data in PRIVATE.items()}
    actual = {item["path"]: (item["source"], base64.b64decode(item["bytes"], validate=True)) for item in saved}
    check(result["job"] == job and len(saved) == len(PRIVATE) and actual == expected, "工作区子目录或文件内容不符")
    check(transfer(lab, "host-import", folder, target) == count and tree(folder) == files, "迁移改写来源")


def present(step):
    check(not step("runtime-status")["stations"], "迁移后重新打开了算力站")
    pending, = step("assistant-status", mode="collect")["items"]
    check(pending["has_result"] and not pending["can_compute"] and pending["origin"], pending)
    text = "请领取 " + " ".join(OUT + name for name in VISIBLE) + "，内部材料 " + OUT + "内部/02-核对.txt"
    done = step("assistant", id=pending["id"], assistant=dict(answer=text))
    check(done["next"] == "completed", done)
    step("advance", "flushed", seconds=3)
    offers = []
    for i in range(len(VISIBLE) + 1):
        record = step("dispatch-peek", "outbox" if not i else "notice")
        check(record["to"] == PEER and "attachment" not in record, record)
        name = record["file"]["name"]
        if name in VISIBLE:
            check(record["file"]["status"] == "offered" and record["file"]["size"] == len(VISIBLE[name])
                  and "/取 " + name in record["parts"][-1], record)
            offers.append(name)
        else:
            check(name == "内部/02-核对.txt" and record["file"].get("reason") == "not-found"
                  and "只发直接放在 out/ 里的文件" in record["parts"][0] and "receipt" not in record, record)
        step("ack", id=record["id"])
    check(offers == OFFERED, offers)
    step("dispatch-peek", "error")


def claim(step):
    denied(step, "not-nested", PEER, "02-核对.txt")
    denied(step, "not-empty", PEER, "04-空.txt")
    for name in reversed(OFFERED):
        content = VISIBLE[name]
        denied(step, "other-" + name, OTHER, name)
        got = message(step, "claim-" + name, PEER, "reply", text="/取 " + name)
        check(got["to"] == PEER and got["attachment"]["name"] == name
              and base64.b64decode(got["attachment"]["data"], validate=True) == content, name)
        delivery(step, got["receipt"], OTHER, "unconfirmed")
        delivery(step, got["receipt"], PEER, "ack")
        denied(step, "again-" + name, PEER, name)
    step("dispatch-peek", "error")
    check(not step("status")["pending"] and not step("runtime-status")["stations"], "仍有任务或重复计算")


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="tree-resume-", dir=root) as tmp:
        folder = Path(tmp)
        target = folder / "imported"
        lab = Lab(binary, folder)
        with tempfile.TemporaryDirectory(dir=folder) as original:
            store = Path(original) / "source"
            with supervised(binary, folder, store) as step:
                project = prepare(step)
                resume(step, project, store / "session.json")
                count = step.count
            print("1. 二号站解包一次。两次重启工作区，四轮取回分别新增 3、2、1、0 份文件。")
            migrate(lab, store, target, project)
        with lab.session(NORMAL, target) as step:
            present(step)
        print("2. 迁移后核对三份顶层文件和三份私有文件。微信只提示领取顶层三件。")
        with lab.session(NORMAL, target) as step:
            claim(step)
        print("3. 原私聊反序领回三件。逐件拒绝其他联系人领取、代确认和重复领取。")
    return count + lab.count, 1 + lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-tree-resume-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
