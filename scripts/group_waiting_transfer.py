"""Move a group reminder and its completed station self-test through two offline stores."""

import hashlib
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))
from assistant_multi_get import OTHER
from assistant_pc import pc
from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, INDEX, Lab, NORMAL, message
from turns import transfer
from workers import GROUP, TITLE, verify


MEMBER = "张三"
WAITING = "[群「项目组」的 codex] 还在处理（已 3 分钟）"
RESULT = "算力站自检已完成。"
COMMAND = ["pc", "--站", "2", "run", "自检"]


def roster(step, revoke=None):
    names = [OTHER, PEER] if revoke == "primary" else [PEER, OTHER]
    members = ["李四"] if revoke == "member" else [MEMBER, "李四"]
    group = dict(name=GROUP, self="助手", members=members, agent="codex")
    return step("roster", roster=dict(contacts=[dict(name=name) for name in names], groups=[group]))


def reminder(step, request):
    row = step("dispatch-peek", "notice")
    check(row["to"] == PEER and row["kind"] == "waiting" and row["request"] == request
          and row["parts"] == [WAITING] and "attachment" not in row, "群等待提示未回到原主控私聊")
    return row


def prepare(step):
    roster(step)
    check(step("bridge-tick", tick={})["state"] == "running", "通信区未就绪")
    step("station-mode", mode="multi")
    task = message(step, "group-request", TITLE, "forward", sender=MEMBER, text="@助手 请在二号站做自检")
    check(task["peer"] == GROUP and task["thread"] == "ext-codex-g1" and task["position"] == 1
          and task["work"] == "ws01" and task["comm"] == "ws02", "群请求未进入预期工作区")
    sent = step("assistant", id=task["id"], assistant={})
    check(sent["next"] == "wait" and sent["steps"].count("send") == 1 and sent["can_compute"]
          and sent["thread"] == task["thread"] and sent["handle"], "助手未按原群提交一次")
    start = step("dispatch-peek", "notice")
    check(start["request"] == task["id"] and start["to"] == GROUP and start["kind"] == "ack"
          and start["parts"] == [MEMBER + "：已开始处理"], "开始提示的发话人或收件人错误")
    verify(step, start, TITLE, True)
    # This fixed task runs in the offline station worker. No external
    # terminal or live service is invoked by the pc argument list.
    result = pc(step, sent, COMMAND, "completed")
    check(result["slot"] == 2 and result["task"] == "自检" and result["result"] == RESULT
          and result["requests"][0] == "run" and set(result["requests"][1:]) <= {"wait"},
          "二号站自检没有按预期完成")
    slot, = step("runtime-status")["stations"]
    check(slot["slot"] == 2 and slot["process"] and slot["connected"] and not slot["outstanding"],
          "自检没有经过二号站进程")
    step("advance", "flushed", seconds=180)
    wait = step("assistant", id=task["id"], assistant={})
    check(wait["steps"] == ["wait"] and wait["signals"] == ["waiting"] and wait["has_result"]
          and not wait["can_compute"] and wait["handle"] == sent["handle"], "等待提示丢失或自检结果被覆盖")
    return sent, reminder(step, task["id"])


def migrate(lab, mode, source, target, sent):
    folder = lab.cwd / (mode + "-plain")
    before = tree(source)
    count = transfer(lab, mode + "-export", source, folder)
    files = tree(folder)
    check(HISTORY not in files and tree(source) == before and len(files) == count, "普通导出改写源记录或依赖历史")
    host = mode == "host"
    if host:
        index = json.loads(files[INDEX])
        check(not index.get("with_history") and not index.get("replay_only"), "整机导出依赖历史回放")
    else:
        index = json.loads(files["snapshot.json"])
    outer = INDEX if host else "snapshot.json"
    check(index["sha256"] == {k: hashlib.sha256(v).hexdigest() for k, v in files.items() if k != outer},
          "目录校验值与文件不符")
    prefix = ("home/ws02/" if host else "") + ".wxbridge/"
    meta = json.loads(files["study/bridges/ws02.json" if host else "snapshot.json"])
    notice, = json.loads(files[prefix + "sendq.json"])
    check(notice == dict(id=notice["id"], text=WAITING, to=PEER), "群等待提示丢失或混入额外的队列字段")
    (nid, owner), = meta["group_waiting"].items()
    check(nid == notice["id"] and owner["to"] == PEER and owner["peer"] == GROUP and owner["member"] == MEMBER
          and owner["self"] == "助手" and owner["agent"] == "codex" and owner["minutes"] == 3
          and owner["comm"] == "ws02" and owner["work"] == "ws01" and owner["slot"] == "g1"
          and owner["to_slot"] == "1" and owner["binding"], "索引丢失群成员、主控或工作区归属")
    request, = json.loads(files[prefix + "peers/g1/queue/codex.json"])
    check(request["state"] == "sent" and request["id"] == owner["request"] == sent["id"]
          and request["sender"] == MEMBER and request["before"]["handle"] == sent["handle"],
          "已提交的群请求被重新排队或换了句柄")
    (rid, task), = meta["tasks"].items()
    result = task["result"]
    check(rid == request["id"] and task["thread"] == sent["thread"] and task["slot"] == owner["slot"]
          and result["answer"] == RESULT and result["task"] == "自检" and result["slot"] == 2
          and result["binding"] and not result.get("files") and not task.get("can_compute"),
          "二号站结果与原群请求脱离")
    check(transfer(lab, mode + "-import", folder, target) == count and tree(folder) == files, "普通导入修改了来源目录")
    return notice, owner, request, task


def reopened(step, sent, stale):
    live = step("runtime-status")
    check(not live["stations"] and "assistant" not in live, "重开时重新启动了助手或二号站")
    active, = step("assistant-status", mode="collect")["items"]
    check(active["thread"] == sent["thread"] and active["handle"] == sent["handle"]
          and active["next"] == "wait" and active["has_result"] and not active["can_compute"]
          and active["synthetic"], "恢复时没有保留原回执或重复开放计算")
    row = reminder(step, active["id"])
    check(row["id"] != stale["id"], "旧会话确认编号被复用")
    step("ack", "error", id=stale["id"])
    verify(step, row, TITLE, False)
    pc(step, active, COMMAND)
    return row


def revoke(lab, store, change, pending):
    with lab.session(NORMAL, store) as step:
        check(reminder(step, pending["request"]) == pending, "重开改变了主控的待发提示")
        result = roster(step, change)
        check(result["discarded"] == int(change == "member"), "仅更换主控不应取消群任务")
        step("ack", "error", id=pending["id"])
        step("dispatch-peek", "error")
        if change == "member":
            step("assistant", "error", id=pending["request"], assistant=dict(use_result=True))
        roster(step)
    with lab.session(NORMAL, store) as step:
        step("dispatch-peek", "error")
        check(len(step("assistant-status")["items"]) == int(change == "primary"),
              "恢复名单后出现错误的群任务或旧提示")
        check(not step("runtime-status")["stations"], "撤权期间重复执行了二号站任务")


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="group-wait-", dir=work) as raw:
        root = Path(raw)
        lab = Lab(binary, root)
        source, host, bridge = root / "source", root / "host", root / "bridge"
        with lab.session(NORMAL, source) as step:
            sent, first = prepare(step)
        print("1. 张三在群内请求二号站自检。开始提示回原群，三分钟等待提示进入主控私聊。")

        original = migrate(lab, "host", source, host, sent)
        with lab.session(NORMAL, host) as step:
            middle = reopened(step, sent, first)
        copied = migrate(lab, "bridge", host, bridge, sent)
        check(original == copied, "连续普通迁移改变了待发编号、群归属或二号站结果")
        with lab.session(NORMAL, bridge) as step:
            current = reopened(step, sent, middle)
            verify(step, current, OTHER, False)
            verify(step, current, PEER, True)
            step("advance", "flushed", seconds=10)
            done = step("assistant", id=current["request"], assistant=dict(use_result=True))
            check(done["steps"] == ["wait", "after"] and done["next"] == "completed"
                  and done["handle"] == sent["handle"] and done["thread"] == sent["thread"],
                  "恢复后未沿用原助手句柄或重复提交")
            reply = step("dispatch-peek", "outbox")
            check(reply["to"] == GROUP and reply["parts"] == [MEMBER + "：" + RESULT]
                  and reply["request"] == current["request"] and "attachment" not in reply, "自检答复错投或附带文件")
            verify(step, reply, PEER, False)
            runtime = step("runtime-status")
            check(not runtime["stations"] and runtime["assistant"]["stats"]["submissions"] == 0,
                  "领取结果时重算或重提了请求")
        with lab.session(NORMAL, bridge) as step:
            check(step("dispatch-peek", "outbox") == reply, "重开改变了待确认的群答复")
            verify(step, reply, TITLE, True)
            step("dispatch-peek", "error")
        with lab.session(NORMAL, bridge) as step:
            step("dispatch-peek", "error")
            check(not step("assistant-status")["items"] and not step("runtime-status")["stations"],
                  "最终确认后恢复了已经完成的请求")
        print("2. 普通整机和通信区连续迁移。主控确认提示后，二号站原结果只回原群，重启不重发。")

        # The original and intermediate stores remain separate from the
        # completed branch. Exercise both withdrawal paths without replaying
        # a second submission or creating any additional station work.
        revoke(lab, source, "member", first)
        revoke(lab, host, "primary", middle)
        print("3. 撤销张三或更换主控后拒发旧提示，恢复原名单也不会让提示重新出现。")
        return lab.count, lab.sessions


if __name__ == "__main__":
    with tempfile.TemporaryDirectory(prefix="offline-group-wait-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        events, sessions = exercise(binary, root)
    print(f"通过 {events} 次交互和 {sessions} 个外层会话。")
