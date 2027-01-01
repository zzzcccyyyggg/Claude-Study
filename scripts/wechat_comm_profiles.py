"""Migrate a host through group-only, private-only, off and combined messaging profiles."""

import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from assistant_folder import SECOND
from assistant_host_refresh import FULL, private_blocked, refresh
from assistant_messages import send
from assistant_pc import pc
from bootstrap import check
from bridge_files import tree
from demo import build
from host_files import HISTORY, Lab, NORMAL, message, panel
from turns import transfer
from wechat_hint_transfer import CHOICE, GROUP, MEMBER, PEER, TITLE, hint, roster


BOTH = "private,group"
CONTACTS = [dict(name=PEER, agent="claude")]
GROUPS = [dict(name=GROUP, self="助手", members=[MEMBER, "李四"], **CHOICE)]


def limits(mode):
    return FULL.replace(BOTH, mode)


def view(step, mode):
    api = step("panel-api", api=dict(method="GET", path="/api/host"))
    check(api["ok"] and api["status"] == 200, "无法读取主机配置")
    features = api["data"]["features"]
    check(features["valid"] and features["comm"] == (mode != "off")
          and features["private"] == ("private" in mode) and features["group"] == ("group" in mode),
          "功能开关与刷新配置不同")
    workspace = panel(step, "/ws02")
    check(workspace["target"] == "ws01" and workspace["contacts"] == CONTACTS
          and workspace["groups"] == GROUPS, "工作区记录中的名单、助手或模型丢失")
    route = step("status")
    check(route["work"] == "ws01" and route["comm"] == "ws02"
          and route["files"] == (mode != "off"), "文件通道状态不符")


def migrate(lab, state, mode):
    folder = lab.cwd / ("export-" + mode)
    target = lab.cwd / ("import-" + mode)
    count = transfer(lab, "host-export", state, folder)
    files = tree(folder)
    check(HISTORY not in files and len(files) == count and
          files["etc/workspace-mgr/limits.conf"].decode() == limits(mode), "普通导出混入会话或改变配置")
    effective = dict(contacts=CONTACTS if "private" in mode else [])
    if "private" not in mode:
        effective["private"] = False
    if "group" in mode:
        effective["groups"] = GROUPS
    else:
        effective["group"] = False
    control = json.loads(files["etc/workspace-mgr/wxbridge/ws02/contacts.json"])
    check(control == effective, "下发给微信桥的通讯录含已关闭的渠道或遗漏启用的渠道")
    check(transfer(lab, "host-import", folder, target) == count and tree(folder) == files,
          "普通导入改写了源目录")
    return target


def model_error(step, key, *, private):
    task = message(step, key, TITLE, "forward", sender=MEMBER, text="@助手 确认任务")
    step("act", "completed", id=task["id"], answer="Unknown model")
    body = step("dispatch-peek", "outbox")
    check(body["to"] == GROUP and body["parts"] == [MEMBER + "：Unknown model"], "群里的答复归属不符")
    step("ack", id=body["id"])
    if private:
        notice = hint(step, task["id"])
        step("ack", id=notice["id"])
    step("dispatch-peek", "error")


def group_station(step):
    task = message(step, "station", TITLE, "forward", sender=MEMBER, text="@助手 在二号站自检")
    key = send(step, task, MEMBER + "：在二号站自检", "ext-codex-g1")
    argv = [*SECOND, "run", "自检"]
    pc(step, key, argv)
    check(not step("runtime-status")["stations"], "缺少迁移后的来源标记时启动了站端")
    pending, = step("assistant-status", mode="collect")["items"]
    check(pending["origin"] and pending["can_compute"] and all(pending[k] == v for k, v in key.items()),
          "丢失本群请求的来源标记")
    payload = {k: pending[k] for k in ("thread", "handle", "origin")}
    result = step("assistant-pc", "completed", id=key["id"], pc=dict(payload, argv=argv))
    check(result["work"] == "ws01" and result["id"] == key["id"], "算力请求串到了其他工作区")
    check(result["slot"] == 2 and result["exit_code"] == 0 and result["result"] == "算力站自检已完成。"
          and result["requests"].count("run") == 1, "未按预期完成二号站自检")
    reply = step("assistant", id=key["id"], assistant=dict(use_result=True))
    check(reply["next"] == "completed" and reply["handle"] == key["handle"], "群答复回到其他请求")
    step("advance", "flushed", seconds=3)
    row = step("dispatch-peek", "outbox")
    check(row["to"] == GROUP and row["parts"] == [MEMBER + "：" + result["result"]]
          and row["request"] == key["id"], "二号站结果没有交给原群成员")
    step("ack", id=row["id"])
    step("dispatch-peek", "error")


def exercise(binary, root):
    lab = Lab(binary, root)
    state = root / "初始"
    with lab.session(NORMAL, state) as step:
        roster(step)
        check(step("bridge-tick", tick={})["state"] == "running", "通信区未就绪")
        step("station-mode", mode="multi")
        view(step, BOTH)
        refresh(step, limits("group"), comm=1)
        view(step, "group")

    state = migrate(lab, state, "group")
    with lab.session(NORMAL, state) as step:
        view(step, "group")
        private_blocked(step, "private-disabled")
        model_error(step, "g1", private=False)
        group_station(step)
        refresh(step, limits("private"), comm=1)
        view(step, "private")

    state = migrate(lab, state, "private")
    with lab.session(NORMAL, state) as step:
        view(step, "private")
        step("dispatch-peek", "error")
        row = message(step, "group-disabled", TITLE, "drop", sender=MEMBER, text="@助手 还在吗")
        check(row["reason"] == "unknown-peer" and "id" not in row and "to" not in row,
              "停用群仍有收件权限")
        request = message(step, "private", PEER, "forward", text="@claude 请确认")
        step("act", "completed", id=request["id"], answer="仅私聊")
        body = step("dispatch-peek", "outbox")
        check(body["to"] == PEER and body["parts"] == ["[claude] 仅私聊"], "私聊答复发错会话")
        step("ack", id=body["id"])
        refresh(step, limits("off"), comm=1)
        view(step, "off")

    state = migrate(lab, state, "off")
    with lab.session(NORMAL, state) as step:
        view(step, "off")
        for name, title, extra in (("off-private", PEER, {}), ("off-group", TITLE, dict(sender=MEMBER))):
            row = message(step, name, title, "drop", text="@助手 还在吗", **extra)
            check(row["reason"] == "unavailable" and "id" not in row and "to" not in row,
                  "全部停用时仍产生任务")
        refresh(step, FULL, comm=1)
        view(step, BOTH)

    state = migrate(lab, state, BOTH)
    with lab.session(NORMAL, state) as step:
        view(step, BOTH)
        step("dispatch-peek", "error")
        model_error(step, "g2", private=True)
    print("四次普通整机迁移保持联系人和群名单，只有启用的渠道能收件。群自检结果交给原群，恢复私聊不补发旧提示。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-comm-profiles-") as tmp:
        root = Path(tmp).resolve()
        station = root / ("station.exe" if os.name == "nt" else "station")
        build(station)
        count, sessions = exercise(station, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
