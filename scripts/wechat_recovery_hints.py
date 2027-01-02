"""Move pending group terminal prompts and private reconnect messages offline."""

import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))
from bootstrap import check
from bridge_files import tree
from demo import build
from group_waiting_transfer import GROUP, MEMBER, OTHER, PEER, TITLE, roster
from host_files import HISTORY, Lab, NORMAL, message
from turns import transfer
from workers import verify


BLOCKED = "agent-approval-prompt"
PROMPT = ("[群「项目组」的 codex] 智能体停住了：在问要不要批准执行命令或改文件。"
          "要你在 Orca 里它的终端上处理，或者发 /停 项目组 打断；处理完以后答复会自动发回来")
OFFLINE = ("微信桥还没连上工作区，这条没有转过去：通讯区里还没有 Orca 环境。"
           "到管理页面打开这个通讯区的「Orca 通道」开关，等它显示「已连到」目标工作区；"
           "之后半分钟内微信桥自己接上，不用重新登录桌面")
CONNECTED = "微信桥已经连上工作区，可以发了。没连上那段时间发的话没有转过去，要的话请重发"


def notice(step, kind, to, text):
    item = step("dispatch-peek", "notice")
    check(item["kind"] == kind and item["to"] == to and item["parts"] == [text]
          and "attachment" not in item, "待发文案或收件人不符")
    return item


def waiting(step):
    roster(step)
    task = message(step, "group-prompt", TITLE, "forward", sender=MEMBER, text="@助手 请核对进度")
    sent = step("assistant", id=task["id"], assistant={})
    check(sent["next"] == "wait" and sent["steps"].count("send") == 1 and sent["handle"], "原请求没有提交一次")
    verify(step, notice(step, "ack", GROUP, MEMBER + "：已开始处理"), TITLE, True)
    for _ in range(2):
        response = step("assistant", id=task["id"], assistant=dict(blocked=BLOCKED))
        check(response["steps"] == ["wait"] and response["handle"] == sent["handle"], "人工提示触发重复提交")
        step("advance", "flushed", seconds=10)
    item = notice(step, "blocked", PEER, PROMPT)
    check(item["request"] == sent["id"] and step("status")["notices"] == 1, "相同等待重复提示或任务串号")
    return sent, item


def move(lab, mode, source, target, entries, sent=None):
    folder = target.parent / (target.name + "-plain")
    before = tree(source)
    size = transfer(lab, mode + "-export", source, folder)
    files = tree(folder)
    check(HISTORY not in files and size == len(files) and tree(source) == before, "导出依赖历史或改变原记录")
    host = mode == "host"
    index = json.loads(files["study/bridges/ws02.json" if host else "snapshot.json"])
    root = ("home/ws02/" if host else "") + ".wxbridge/"
    rows = json.loads(files[root + "sendq.json"])
    check(len(rows) == len(entries) and len({it["id"] for it in rows}) == len(rows), "出箱数量或编号重复")
    for item, (to, text) in zip(rows, entries):
        check(item == dict(id=item["id"], to=to, text=text), "普通行中混入目标、类别或其他字段")
    if sent:
        (key, owner), = index["group_waiting"].items()
        request, = json.loads(files[root + "peers/g1/queue/codex.json"])
        check(key == rows[0]["id"] and owner["blocked"] == BLOCKED and owner["minutes"] == 0
              and owner["peer"] == GROUP and owner["member"] == MEMBER and owner["self"] == "助手"
              and owner["to"] == PEER and owner["to_slot"] == "1" and owner["slot"] == "g1"
              and owner["work"] == "ws01" and owner["comm"] == "ws02" and owner["agent"] == "codex"
              and request["state"] == "sent" and request["sender"] == MEMBER
              and request["id"] == sent["id"] == owner["request"]
              and request["before"]["handle"] == sent["handle"], "原群请求或双重授权不一致")
    else:
        first, second = [index["replies"][r["id"]] for r in rows]
        check(first["connection"] == dict(kind="not-ready", why="no-orca")
              and second["connection"] == dict(kind="connected")
              and all(c["to"] == OTHER and c["slot"] == "2" for c in (first, second)), "失去私聊槽位或原观察")
    check(transfer(lab, mode + "-import", folder, target) == size and tree(folder) == files, "重新打开时改变来源")
    return rows


def refuse(lab, source, tag):
    before = tree(source)
    for mode in ("host", "bridge"):
        target = source.parent / (tag + "-" + mode)
        lab.transfer(mode + "-export", source, target, False, reject=True)
        check(not target.exists() and tree(source) == before, "拒绝迁移时改变了存档")


def group_case(lab, root):
    source, first, second = (root / name for name in ("prompt", "whole", "bridge"))
    with lab.session(NORMAL, source) as step:
        sent, original = waiting(step)
    old = move(lab, "host", source, first, [(PEER, PROMPT)], sent)
    with lab.session(NORMAL, first) as step:
        middle = notice(step, "blocked", PEER, PROMPT)
        step("ack", "error", id=original["id"])
        verify(step, middle, TITLE, False)
    check(move(lab, "bridge", first, second, [(PEER, PROMPT)], sent) == old, "再次迁移变更待发提示")
    with lab.session(NORMAL, second) as step:
        current = notice(step, "blocked", PEER, PROMPT)
        step("ack", "error", id=middle["id"])
        active, = step("assistant-status", mode="collect")["items"]
        check(active["id"] == current["request"] and active["handle"] == sent["handle"]
              and active["thread"] == sent["thread"] and active["next"] == "wait", "丢失原终端状态")
        verify(step, current, OTHER, False)
        verify(step, current, PEER, True)
        done = step("assistant", id=active["id"], assistant=dict(answer="核对完成"))
        check(done["steps"] == ["wait", "after"] and done["handle"] == sent["handle"]
              and step("runtime-status")["assistant"]["stats"]["submissions"] == 0, "重新提交了已受理的请求")
        reply = step("dispatch-peek", "outbox")
        check(reply["to"] == GROUP and reply["parts"] == [MEMBER + "：核对完成"], "最终答复没有回到原群")
        verify(step, reply, PEER, False)
    with lab.session(NORMAL, second) as step:
        check(step("dispatch-peek", "outbox") == reply, "重开后答复发生变化")
        verify(step, reply, TITLE, True)
        step("dispatch-peek", "error")
    for store, change, stale in ((source, "member", original), (first, "primary", middle)):
        with lab.session(NORMAL, store) as step:
            roster(step, change)
            step("ack", "error", id=stale["id"])
            step("dispatch-peek", "error")
            roster(step)
        with lab.session(NORMAL, store) as step:
            step("dispatch-peek", "error")
            check(len(step("assistant-status")["items"]) == int(change == "primary"), "撤权后处理了错误的任务")


def wrong(step, item, status):
    row = step("drain", "drained", id=item["id"], delivery=[dict(title=TITLE)])
    check(row["status"] == status and row["done"] == (status == "failed")
          and row["reason"] == "switch", "错误会话没有按次数区分重试与失败")


def disconnected(step):
    roster(step)
    start = step("bridge-tick", tick=dict(connection=dict(environments=[])))
    check(start["why"] == "no-orca" and start["state"] == "not-ready", "未进入等待连接")
    msg = message(step, "offline-one", OTHER, "reply", text="私聊合成询问")
    check(msg["text"] == OFFLINE, "故障提示错误")
    return notice(step, "not-ready", OTHER, OFFLINE)


def reconnect(step):
    reload = step("bridge-tick", tick=dict(connection=dict(environments=["ws01"]), elapsed_ms=30000))
    check(reload["result"] == "reload" and reload["exit_code"] == 4, "未到达正常重载点")


def private_case(lab, root):
    source, first, second = (root / name for name in ("offline", "private", "recovered"))
    with lab.session(NORMAL, source) as step:
        stale = disconnected(step)
    refuse(lab, source, "still-down")
    with lab.session(NORMAL, source) as step:
        reconnect(step)
    refuse(lab, source, "reloading")
    with lab.session(NORMAL, source) as step:
        check(step("bridge-tick", tick={})["state"] == "running" and not step("assistant-status")["items"],
              "离线消息交给了助手或服务没有重开")
    entries = [(OTHER, OFFLINE), (OTHER, CONNECTED)]
    old = move(lab, "bridge", source, first, entries)
    with lab.session(NORMAL, first) as step:
        middle = notice(step, "not-ready", OTHER, OFFLINE)
        step("ack", "error", id=stale["id"])
    check(move(lab, "host", first, second, entries) == old, "迁移改变两个提示的顺序或编号")
    with lab.session(NORMAL, first) as step:
        step("roster", roster=dict(contacts=[dict(name=PEER)]))
        roster(step)
        step("ack", "error", id=middle["id"])
    with lab.session(NORMAL, first) as step:
        step("dispatch-peek", "error")
    with lab.session(NORMAL, second) as step:
        pending = notice(step, "not-ready", OTHER, OFFLINE)
        step("ack", "error", id=middle["id"])
        verify(step, pending, PEER, False)
        verify(step, pending, OTHER, True)
        restored = notice(step, "connected", OTHER, CONNECTED)
        wrong(step, restored, "retry")
        step("unsent", "error", id=restored["id"])
    refuse(lab, second, "retry")
    with lab.session(NORMAL, second) as step:
        wrong(step, restored, "failed")
    with lab.session(NORMAL, second) as step:
        saved = step("unsent", id=restored["id"])
        check(saved["text"] == CONNECTED and saved["to"] == OTHER, "未送达归档没有绑定原私聊")
        issue = step("dispatch-peek", "notice")
        check(issue["kind"] == "delivery-issue" and issue["to"] == OTHER and "unsent/" in issue["parts"][0],
              "未送达说明没有回到原私聊")
        wrong(step, issue, "retry")
        wrong(step, issue, "failed")
    with lab.session(NORMAL, second) as step:
        step("dispatch-peek", "error")
        check(step("delivery-status")["unsent"] == 1 and not step("assistant-status")["items"],
              "补充提示递归归档或脱机消息被重新提交")
        step("roster", roster=dict(contacts=[dict(name=PEER)]))
        roster(step)
        step("unsent", "error", id=restored["id"])


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="recovery-hints-", dir=work) as folder:
        root = Path(folder)
        lab = Lab(binary, root)
        group_case(lab, root)
        private_case(lab, root)
        return lab.count, lab.sessions


def upgrade(previous, binary, work):
    """Compare old exhausted receipts with a fresh second failure after reopening."""
    from upgrade_v71 import history

    with tempfile.TemporaryDirectory(prefix="upgrade-recovery-hints-", dir=work) as folder:
        root = Path(folder)
        old, current = Lab(previous, root), Lab(binary, root)
        for group in (True, False):
            for exhausted in (True, False):
                store = root / (("group" if group else "private") + ("-done" if exhausted else "-retry"))
                record = store / "session.json"
                with old.session(NORMAL, store) as step:
                    if group:
                        _, item = waiting(step)
                    else:
                        pending = disconnected(step)
                        step("ack", id=pending["id"])
                        reconnect(step)
                        check(step("bridge-tick", tick={})["state"] == "running", "旧版没有重开通信区")
                        item = notice(step, "connected", OTHER, CONNECTED)
                    wrong(step, item, "retry")
                    if exhausted:
                        wrong(step, item, "failed")
                    step("unsent", "error", id=item["id"])
                prefix = history(record)
                check(prefix and all(r["Revision"] == 44 and "RecoveryFailure" not in r for r in prefix)
                      and sum(r["Request"]["op"] == "drain" for r in prefix) == 1 + exhausted,
                      "旧程序的记录版本、失败次数或归档标记不符")
                with current.session(NORMAL, store) as step:
                    check(step("delivery-status")["unsent"] == 0, "重开时重新评价了旧失败")
                    step("unsent", "error", id=item["id"])
                    if exhausted:
                        step("dispatch-peek", "error")
                        step("drain", "error", id=item["id"], delivery=[dict(title=TITLE)])
                    else:
                        wrong(step, item, "failed")
                with current.session(NORMAL, store) as step:
                    if not exhausted:
                        saved = step("unsent", id=item["id"])
                        check(saved["text"] == item["parts"][0] and saved["to"] == item["to"],
                              "新版没有保留原收件人和失败正文")
                        followup = step("dispatch-peek", "notice")
                        check(followup["to"] == item["to"] and followup["kind"] == "delivery-issue"
                              and "unsent/" in followup["parts"][0], "升级后未产生唯一归档说明")
                        step("ack", id=followup["id"])
                    step("dispatch-peek", "error")
                with current.session(NORMAL, store) as step:
                    check(step("delivery-status")["unsent"] == int(not exhausted), "再次重开重复归档")
                    step("dispatch-peek", "error")
                events = history(record)
                marked = [r["Request"]["op"] for r in events if r.get("RecoveryFailure")]
                check(events[:len(prefix)] == prefix and marked == ([] if exhausted else ["drain"]),
                      "升级改写旧记录或给不相干事件添加了失败标记")
        return old.count + current.count, old.sessions + current.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-recovery-hints-") as folder:
        root = Path(folder).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"已核对群内等待人工处理与私聊重连的待发提示，完成 {count} 次交互、{sessions} 个会话。")
