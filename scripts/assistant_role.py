"""Migrate two synthetic communication roles and finish one private ZIP job."""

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
from assistant_multi_get import denied
from bootstrap import check
from bridge_files import confirm_notice, tree
from demo import build
from host_files import (A, B, DATA, EMPTY, INDEX, NAME, NORMAL, REVIEW, Lab,
                        inspect, inventory, message, panel, prepare, status)
from reattach import supervised
from results import delivery, present


SYSTEM = "etc/systemd/system/"
DROP = ".d/50-workspace-comm.conf"
DESKTOP = "-desktop.service" + DROP


def roles(files):
    check(json.loads(files[INDEX]).get("with_roles") is True, "未标记通信区角色文件")
    expected = set()
    for comm in ("ws02", "ws04"):
        service = "[Service]\nOOMScoreAdjust=800\n"
        env = service + "Environment=WS_ROLE=comm\n"
        control = f"/etc/workspace-mgr/wxbridge/{comm}"
        plan = {".slice": "[Slice]\nCPUWeight=20\n", ".service": service,
                "-setup.service": env,
                "-desktop.service": env + f"BindReadOnlyPaths={control}:/tmp/.wxbridge-control\n"}
        for unit, body in plan.items():
            path = SYSTEM + comm + unit + DROP
            expected.add(path)
            marker, comment, payload = files[path].decode("utf-8").split("\n", 2)
            check(marker == "# managed-by: workspace-mgr" and comment.startswith("# 通讯区")
                  and payload == body, path)
    check({k for k in files if k.startswith("etc/systemd/")} == expected,
          "四份角色文件必须按通信区编号生成，工作区不应包含角色文件")
    return expected


def reindex(folder):
    files = tree(folder)
    index = json.loads(files[INDEX])
    index["sha256"] = {k: hashlib.sha256(v).hexdigest() for k, v in files.items() if k != INDEX}
    (folder / INDEX).write_bytes(json.dumps(index, ensure_ascii=False, separators=(",", ":")).encode())


def synchronize(lab, bundle, legacy, files):
    root = bundle.parent
    both = ["ws02", "ws04"]

    def sync(source, name, updated, reload_required):
        target = root / name
        before = tree(source)
        report = lab.transfer("host-role-sync", source, target, False)
        check(report["updated"] == updated and report["reload_required"] == reload_required, report)
        check(tree(source) == before and tree(target) == files, "角色同步修改了源目录或未恢复完整快照")
        return target

    generated = sync(legacy, "generated", both, both)
    sync(generated, "unchanged", [], [])

    # Keep every indexed hash correct while pointing the desktop at another route.
    a, b = (SYSTEM + comm + DESKTOP for comm in ("ws02", "ws04"))
    (bundle / b).write_bytes(files[a])
    reindex(bundle)
    bad = tree(bundle)
    hashes = json.loads(bad[INDEX])["sha256"]
    check(hashes[b] == hashes[a] != json.loads(files[INDEX])["sha256"][b], "桌面配置摘要未更新")
    dest = root / "rejected"
    for command in ("host-role-import", "host-import"):
        lab.transfer(command, bundle, dest, False, reject=True)
        check(not dest.exists() and tree(bundle) == bad, "错绑控制目录的导入留下了改动")

    # A stale control directory needs repair but does not require a unit reload.
    control = bundle / "etc/workspace-mgr/wxbridge/ws02"
    (control / "contacts.json").unlink()
    (control / "target-home").write_bytes(b"/home/workbeta\n")
    (control / "off").write_bytes(b"")
    reindex(bundle)
    return sync(bundle, "repaired", both, ["ws04"])


def migrate(lab, folder, target):
    with tempfile.TemporaryDirectory(prefix="source-", dir=folder) as tmp:
        root = Path(tmp)
        old, plain, archive = root / "old", root / "plain", root / "archive"
        legacy, invalid = root / "legacy", root / "invalid"
        with lab.session(EMPTY, old) as step:
            sent = prepare(step)
        before = tree(old)
        snapshot = base64.b64decode(json.loads(before["session.json"])["snapshot"], validate=True)
        lab.transfer("host-export", old, legacy, False)
        original = tree(legacy)
        check("with_roles" not in json.loads(original[INDEX])
              and not any(k.startswith("etc/systemd/") for k in original), "旧导出格式发生变化")
        lab.transfer("host-role-import", legacy, invalid, False, reject=True)
        check(not invalid.exists(), "缺角色文件却写入了目标仓")

        for bundle, history, restored in ((plain, False, target), (archive, True, root / "replay")):
            op = "host-role-backup" if history else "host-role-export"
            report = lab.transfer(op, old, bundle, history)
            files = tree(bundle)
            check(report["files"] == len(files) and tree(old) == before, "导出文件计数错误或原仓被改动")
            inspect(files, sent, snapshot if history else None)
            paths = roles(files)
            if not history:
                check(set(files) == set(original) | paths, "普通目录新增了无关文件")
                bundle = synchronize(lab, bundle, legacy, files)
            command = "host-import" if history else "host-role-import"
            result = lab.transfer(command, bundle, restored, history)
            check(tree(bundle) == files and result["files"] == len(files), "导入改变了源目录或漏读文件")
            if history:
                with lab.session(EMPTY, restored) as step:
                    inventory(step)
                    status(step, B, 1)
                    check(not step("runtime-status")["stations"], "历史恢复误启动了站点")
    check(not root.exists(), "旧仓或导出目录未清理")
    return sent


def pack(step, sent):
    status(step, B, 1)
    inventory(step)
    restarted = step("restart-workspace", "restarted")
    check(not any(restarted[k] for k in ("stations", "jobs", "uploads")), restarted)
    item, = step("assistant-status", mode="collect")["items"]
    check(item["thread"] == sent["thread"] and item["handle"] == sent["handle"]
          and item["next"] == "wait" and item["can_compute"] and not item["has_result"], item)
    check(not step("assistant", assistant={})["items"], "迁移后重复提交了乙区请求")
    notice = step("dispatch-peek", "notice")
    check(notice["request"] == item["id"] and notice["kind"] == "ack" and notice["to"] == B, notice)
    step("ack", id=notice["id"])
    command = {k: item[k] for k in ("handle", "thread", "origin") if k in item}
    command["argv"] = ["pc", "run", "ZIP打包", "data/transfer/in/" + NAME]
    job = step("assistant-pc", "completed", id=item["id"], pc=command)
    trace = job["requests"]
    check(job["work"] == "ws03" and job["slot"] == 1 and job["task"] == "ZIP打包"
          and job["id"] == item["id"] and trace[:2] == ["put", "run"] and trace[-1] == "get"
          and set(trace[2:-1]) <= {"wait"} and step.runs == 1, job)
    return item, f"packed-{job['job']}.zip"


def collect(step, item, name):
    offer = present(step, item)
    check(offer["file"]["name"] == name and "/取 " + name in offer["parts"][-1], offer)
    step("ack", id=offer["id"])
    panel(step, "/ws04/stop", {})
    panel(step, "/ws02/start", {})
    status(step, A, 0)
    confirm_notice(step, "confirm-prompt", A, REVIEW, wrong=B)
    panel(step, "/ws02/filelink", dict(on=True))
    denied(step, "other-route", A, name)
    panel(step, "/ws02/stop", {})
    panel(step, "/ws04/start", {})
    status(step, B, 0)
    reply = message(step, "claim", B, "reply", text="/取 " + name)
    check(reply["to"] == B and reply["attachment"]["name"] == name, "领取人或文件名错误")
    raw = base64.b64decode(reply["attachment"]["data"], validate=True)
    check(len(raw) == offer["file"]["size"], "交付字节数不符")
    with zipfile.ZipFile(io.BytesIO(raw)) as archive:
        check(archive.namelist() == [NAME] and archive.read(NAME) == DATA, "乙区 ZIP 内的文件不符")
    delivery(step, reply["receipt"], A, "unconfirmed")
    delivery(step, reply["receipt"], B, "ack")
    denied(step, "repeat", B, name)
    step("dispatch-peek", "error")
    check(not step("runtime-status")["stations"], "领取时重新启动了算力站")


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="roles-", dir=root) as tmp:
        folder = Path(tmp)
        lab, target = Lab(binary, folder), folder / "restored"
        sent = migrate(lab, folder, target)
        print("1. 仅两个通信区各有四份角色文件。控制目录错绑后重算摘要仍被拒绝，同步修复后可迁移。")
        with supervised(binary, folder, target) as step:
            result = pack(step, sent)
            count = step.count
        print("2. 删除旧仓后重启工作区，乙区助手通过已配对的一号站打包一次，甲区待确认消息独立保留。")
        with lab.session(NORMAL, target) as step:
            collect(step, *result)
        print("3. 冷启动后甲区开通文件权限仍不能领取乙区成果。乙区原私聊取回 ZIP，内容核对通过。")
    return count + lab.count, lab.sessions + 1


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-role-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
