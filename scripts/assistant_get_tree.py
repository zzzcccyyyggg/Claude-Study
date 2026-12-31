"""Receive a project ZIP, select a directory and deliver only its top-level files."""

import base64
import hashlib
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


MEMBERS = {
    "初稿/汇总.txt": b"draft\n",
    "交付/汇总.txt": b"published\n",
    "交付/明细.csv": b"item,units\nred,4\n",
    "交付/甲/汇总.txt": b"first\n",
    "交付/乙/汇总.txt": b"second\n",
    "交付/甲/内部.txt": b"private note\n",
    "交付/零字节.txt": b"",
}
VISIBLE = {"明细.csv": MEMBERS["交付/明细.csv"], "汇总.txt": MEMBERS["交付/汇总.txt"]}
OUT_ROOT = OUT.rstrip("/")


def archive():
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w") as package:
        for name, data in MEMBERS.items():
            package.writestr(zipfile.ZipInfo(name), data)
        package.writestr(zipfile.ZipInfo("交付/空目录/"), b"")
    return buf.getvalue()


def select(step, snapshot):
    step("station-mode", mode="multi")
    step("roster", roster=dict(contacts=[dict(name=PEER, agent="claude"), dict(name=OTHER, agent="codex")]))
    connection = dict(environments=["ws01"], config=dict(outAuto=False))
    check(step("bridge-tick", tick=dict(connection=connection))["state"] == "running", "微信桥未就绪")
    key, paths = submit_message(step, "claude", {"项目.zip": archive()}, "用交付目录里的版本替换初稿，分组资料留在工作区")
    task = pc(step, key, [*SECOND, "run", "ZIP解包", *paths], "completed")
    root = unpacked_path(task, len(MEMBERS), sum(map(len, MEMBERS.values())))

    def get(name, dest, flag="-r"):
        r = pc(step, key, [*SECOND, "get", flag, root + name, dest], "pc-get")
        check(r["exit_code"] == 0 and r["slot"] == 2 and r["job"] == task["job"], r)
        for f in r["files"]:
            check(f["path"].startswith(root + name + "/"), f)
            data = MEMBERS[f["path"][len(root):]]
            if f["state"] == "skipped":
                check(not data and not f["requests"], f)
                continue
            if f["state"] == "kept" and f["local"] == OUT + "汇总.txt":
                data = MEMBERS["初稿/汇总.txt"]
            check(f["sha256"] == hashlib.sha256(data).hexdigest() and f["size"] == len(data), f)
            check(f["requests"] == (["get"] if f["state"] == "done" else []), f)
        return r

    private = get("交付", OUT)
    check(all(f["local"].startswith(OUT + "交付/") for f in private["files"])
          and step("runtime-status")["files"]["results"] == 0, "带斜杠的目标泄露了嵌套文件")
    draft, = get("初稿", OUT_ROOT)["files"]
    check(draft["local"] == OUT + "汇总.txt", draft)
    before = snapshot.read_bytes()
    for args in [["pc", "get", "-r", root + "交付", OUT_ROOT],
                   [*SECOND, "get", "-r", root + "交付", OUT + "../in"]]:
        pc(step, key, args)
    check(snapshot.read_bytes() == before, "被拒的请求改变了已有文件或历史")
    wrong = pc(step, key, [*SECOND, "get", "-r", root + "交付/汇总.txt", OUT_ROOT], "pc-get")
    check(wrong["exit_code"] == 1 and "是文件，不是文件夹" in wrong["stderr"]
          and not wrong["files"] and not wrong["stdout"], wrong)
    restarted = step("restart-workspace", "restarted")
    check(restarted["stations"] == 1 and not restarted["jobs"], restarted)
    mixed = get("交付", OUT_ROOT, "--recursive")
    check("本地已经有的没覆盖 1 个" in mixed["stdout"]
          and [f["local"] for f in mixed["files"] if f["state"] == "kept"] == [OUT + "汇总.txt"], mixed)
    step("advance", "flushed", seconds=2)
    final = get("交付", OUT_ROOT, "-rf")
    check(sum(f["state"] == "done" for f in final["files"]) == 5 and "跳过 1 个" in final["stdout"], final)
    check(step.runs == 1 and step("runtime-status")["files"]["results"] == 2, "预期一次解包、两份出件")
    return key["id"]


def migrate(lab, source, target, request):
    export = source.parent / "directory"
    count = transfer(lab, "host-export", source, export)
    files = tree(export)
    prefix = "home/ws01/" + OUT
    selected = {k[len(prefix):]: data for k, data in files.items() if k.startswith(prefix)}
    check(HISTORY not in files and selected == VISIBLE, "迁移暴露子目录或带入初稿")
    result = json.loads(files["study/bridges/ws02.json"])["tasks"][request]["result"]
    saved = result["tree"]["files"]
    private = {row["path"]: base64.b64decode(row["bytes"], validate=True) for row in saved}
    wanted = {OUT + k: v for k, v in MEMBERS.items() if k.startswith("交付/") and v}
    wanted.update({OUT + k[3:]: v for k, v in MEMBERS.items() if k.startswith("交付/") and k.count("/") > 1})
    check(len(saved) == len(wanted) == 8 and private == wanted, "工作区中的两份同名文件或目录层级已变化")
    check(transfer(lab, "host-import", export, target) == count and tree(export) == files, "迁移改写来源")


def present(step):
    check(not step("runtime-status")["stations"], "普通导入重新提交了任务")
    pending, = step("assistant-status", mode="collect")["items"]
    check(pending["has_result"] and not pending["can_compute"] and pending["origin"], pending)
    text = "可领取 " + " ".join(OUT + name for name in VISIBLE) + "，另见 " + OUT + "甲/内部.txt"
    done = step("assistant", id=pending["id"], assistant=dict(answer=text))
    check(done["next"] == "completed", done)
    step("advance", "flushed", seconds=3)
    items = []
    for i in range(3):
        item = step("dispatch-peek", "outbox" if i == 0 else "notice")
        check(item["to"] == PEER and "attachment" not in item, item)
        items.append(item)
        step("ack", id=item["id"])
    visible = [item for item in items if item["file"]["status"] == "offered"]
    check([item["file"]["name"] for item in visible] == list(VISIBLE), "交付顺序或收件名称错误")
    for item in visible:
        name = item["file"]["name"]
        check(item["file"]["size"] == len(VISIBLE[name]) and "/取 " + name in item["parts"][-1], item)
    missing, = [item for item in items if item["file"].get("reason") == "not-found"]
    check(missing["kind"] == "output" and missing["file"]["name"] == "甲/内部.txt"
          and "只发直接放在 out/ 里的文件" in missing["parts"][0] and "receipt" not in missing, missing)
    step("dispatch-peek", "error")


def claim(step):
    denied(step, "not-owner", OTHER, "汇总.txt")
    denied(step, "not-selected", PEER, "内部.txt")
    denied(step, "not-returned", PEER, "零字节.txt")
    for name, content in reversed(VISIBLE.items()):
        response = message(step, "take-" + name, PEER, "reply", text="/取 " + name)
        attachment = response["attachment"]
        check(response["to"] == PEER and attachment["name"] == name
              and base64.b64decode(attachment["data"], validate=True) == content, name)
        delivery(step, response["receipt"], OTHER, "unconfirmed")
        delivery(step, response["receipt"], PEER, "ack")
        denied(step, "repeat-" + name, PEER, name)
    step("dispatch-peek", "error")
    check(not step("status")["pending"], "还有未完成请求")


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="tree-", dir=root) as tmp:
        folder = Path(tmp)
        target = folder / "imported"
        lab = Lab(binary, folder)
        with tempfile.TemporaryDirectory(dir=folder) as original:
            store = Path(original) / "source"
            with supervised(binary, folder, store) as step:
                request = select(step, store / "session.json")
                count = step.count
            print("1. 二号站只解包一次。重启工作区，默认保留初稿，显式覆盖后换成正式版本。")
            migrate(lab, store, target, request)
        with lab.session(NORMAL, target) as step:
            present(step)
        print("2. 移走原存档，工作区保留八份私有副本。微信只收到两份顶层文件的领取提示。")
        with lab.session(NORMAL, target) as step:
            claim(step)
        print("3. 原私聊反序领回正式汇总和明细。内部资料、空文件和他人领取均被拒绝。")
        return count + lab.count, 1 + lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-get-tree-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
