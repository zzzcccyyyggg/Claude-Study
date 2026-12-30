"""Check file authorization and resume a group answer from two history-free exports."""

import base64
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_pc import answer, pc, submit_message
from bootstrap import check, reply_notice
from bridge_files import GROUP_SENT, confirm_notice, tree
from chunks import PEER
from demo import build
from host_files import HISTORY, INDEX, Lab, NORMAL, message
from native_targets import FILES, claim_zip
from turns import transfer
from workers import GROUP, TITLE


def file_link(step, action, keyed):
    argv = ["status", "ws02"] if action == "status" else ["filelink", action, "ws02"]
    reply = step("admin", admin=dict(argv=argv))
    check(reply["ok"], reply)
    comm = reply["data"]
    check(comm["id"] == "ws02" and comm["target"] == "ws01" and comm["link"]["paired"]
          and comm["xfer"] == dict(enabled=action != "remove", keyed=keyed), comm)


def check_grant(step, keyed):
    file_link(step, "status", keyed)
    reply = step("admin", admin=dict(argv=["files-info", "ws01"]))
    check(reply["ok"] and reply["data"]["id"] == "ws01", reply)
    files = reply["data"]["files"]
    comments = [item["comment"] for item in files["keys"]]
    check(files["ok"] and comments == (["xfer-ws02"] if keyed else []), files)


def private_denied(step, mid, name):
    reply = message(step, mid, PEER, "reply", text="/取 " + name)
    check(reply["to"] == PEER and reply["file"]["reason"] == "not-found"
          and "attachment" not in reply and "receipt" not in reply, reply)
    return reply["text"]


def requests(step):
    prompt = "请自检并给出文字说明"
    mention = "@助手 " + prompt
    pending = message(step, "group", TITLE, "reply", sender="张三", ocr=mention, notified=mention)
    check(pending["reason"] == "pending" and pending["to"] == PEER and pending["peer"] == GROUP
          and "张三" in pending["text"] and prompt in pending["text"], pending)
    confirm_notice(step, "confirm-prompt", PEER, pending["text"], wrong=TITLE)
    turn = message(step, "confirm", PEER, "forward", text="/确认")
    check(turn["thread"] == "ext-codex-g1" and turn["body"] == "张三：" + prompt
          and turn["to"] == PEER and turn["peer"] == GROUP and turn["attachments"] == 0, turn)
    sent = step("assistant", id=turn["id"], assistant={})
    check(sent["next"] == "wait" and sent["can_compute"] and sent["steps"].count("send") == 1
          and sent["thread"] == turn["thread"] and sent["id"] == turn["id"], sent)
    group = {k: sent[k] for k in ("id", "handle", "thread")}
    ack = step("dispatch-peek", "notice")
    check(ack["kind"] == "ack" and ack["request"] == group["id"] and ack["to"] == GROUP, ack)
    step("ack", id=ack["id"])
    check(turn["text"] == GROUP_SENT, turn)
    confirm_notice(step, "confirm-sent", PEER, GROUP_SENT, wrong=TITLE)

    private, inputs = submit_message(step, "claude", FILES, "把两份私聊附件打包")
    check(all(private[k] != group[k] for k in group), (private, group))
    pack = ["pc", "run", "ZIP打包", *inputs]
    pc(step, group, pack)
    health = pc(step, group, ["pc", "run", "自检"], "completed")
    check(health["task"] == "自检" and health["slot"] == 1 and health["result"]
          and health["requests"][0] == "run" and set(health["requests"][1:]) <= {"wait"}, health)
    job = pc(step, private, pack, "completed")
    check(job["slot"] == 1 and job["task"] == "ZIP打包" and job["job"] != health["job"]
          and job["requests"][:3] == ["put", "put", "run"] and job["requests"][-1] == "get", job)
    offer = answer(step, (private, job, pack))
    name = offer["file"]["name"]
    refused = message(step, "group-get", TITLE, "reply", sender="张三", text="@助手 /取 " + name)
    check(refused["to"] == GROUP and "attachment" not in refused and "receipt" not in refused, refused)
    reply_notice(step, GROUP, refused["text"], wrong=PEER, title=TITLE)
    claim_zip(step, offer, job)
    reply_notice(step, PEER, private_denied(step, "repeat", name))
    live = step("runtime-status")
    worker, = live["stations"]
    check(worker["process"] and worker["connected"] and not worker["outstanding"]
          and live["assistant"]["stats"]["submissions"] == 2 and live["assistant"]["active"] == 1
          and not live["files"]["results"], live)
    return group, health["result"]


def evidence(title, text):
    before = [dict(side="L", text="合成前文")]
    return [dict(title=title, before=before, checks=[dict(after=before + [dict(side="R", text=text)])])]


def drain(step, item, index, text, status, done):
    result = step("drain", "drained", id=item["id"], index=index, delivery=evidence(TITLE, text))
    check(result["status"] == status and result["done"] is done and result["delay_ms"] == 1500
          and result["index"] == index and result["id"] == item["id"], result)


def archive(step, text):
    record, = step("archive-list", mode="outbox")["entries"]
    check(record["folder"] == "outbox" and record["to"] == GROUP and "text" not in record, record)
    full = step("archive-read", mode="outbox", id=record["name"])
    check(full["text"] == text and full["to"] == GROUP and full["name"] == record["name"],
          "群答复全文或收件人有误")
    return record


def prepare(step):
    key, result = requests(step)
    # The assistant composes a synthetic report around the actual station result.
    # Natural paragraph boundaries leave the self-check in the first unsent part.
    sections = ["甲" + "第一段记录🙂" * 192, result + "第二段变更🙂" * 192,
                "丙" + "第三段记录🙂" * 192, "丁" + "完整原稿🙂" * 315]
    text = "\n\n".join(sections)
    done = step("assistant", id=key["id"], assistant=dict(answer=text))
    check(done["next"] == "completed" and done["steps"] == ["wait", "after"]
          and all(done[k] == v for k, v in key.items()), done)
    item = step("dispatch-peek", "outbox")
    parts = item["parts"]
    entry = archive(step, text)
    check(len(text) > 4500 and item["truncated"] and len(parts) == 3 and item["to"] == GROUP
          and item["request"] == key["id"] and item["id"] == entry["id"], entry)
    check(parts[0] == "张三（1/3）：" + sections[0] and parts[1] == "张三（2/3）：" + sections[1]
          and parts[2].startswith("张三（3/3）：") and "outbox/" + entry["name"] in parts[2]
          and str(len(text)) in parts[2], "群答复分段、字数或全文提示不符")
    drain(step, item, 0, parts[0], "sent", False)
    step("drain", "error", id=item["id"], index=0, delivery=evidence(TITLE, parts[0]))
    drain(step, item, 1, parts[1], "wait", False)
    step("advance", "flushed", seconds=2)
    state = step("delivery-status")
    left = step("dispatch-peek", "outbox")
    check(not state["delay_ms"] and not state["unsent"] and left["index"] == 1
          and left["id"] == item["id"] and left["parts"] == parts[1:], state)
    return entry, text, parts[1:]


def inspect(files, mode, entry, text, remaining):
    check(HISTORY not in files, "普通导出意外包含完整历史")
    if mode == "host":
        index = json.loads(files[INDEX])
        check(not index.get("with_history") and not index.get("replay_only"), "主机导出依赖回放")
    base = ("home/ws02/" if mode == "host" else "") + ".wxbridge/"
    slots = json.loads(files[base + "group-slots.json"])["slots"]
    slot = f"g{slots[GROUP]}"
    path = base + f"peers/{slot}/outbox/{entry['name']}"
    check([p for p in files if "/outbox/" in p] == [path] and files[path] == text.encode("utf-8"),
          "群全文丢失、内容不同或写入了其他人的目录")
    queue = json.loads(files[base + "sendq.json"])
    check([part["text"] for part in queue] == remaining and len({part["id"] for part in queue}) == 2
          and all(part["kind"] == "answer" and part["to"] == GROUP and part["target"] == "codex"
                  and "path" not in part for part in queue), "导出时重复第一段、顺序改变或收件人不符")
    meta = json.loads(files["study/bridges/ws02.json" if mode == "host" else "snapshot.json"])
    owners = [dict(id=row["id"], slot=slot, peer=GROUP, member="张三", target="codex", part=i, total=3)
              for i, row in enumerate(queue, 2)]
    check(meta["group_parts"] == owners, "群成员、分段序号或回执编号与发送队列不一致")


def notice(step, text):
    item = step("dispatch-peek", "notice")
    check(item["kind"] == "answer" and item["to"] == GROUP and item["parts"] == [text]
          and "attachment" not in item, "发送队列顺序或群答复发生变化")
    return item


def resume(lab, state, entry, text, remaining):
    name = entry["name"]
    second, last = remaining
    with lab.session(NORMAL, state) as step:
        live = step("runtime-status")
        check(not live["stations"] and "assistant" not in live, "导入时重新启动了任务")
        check(archive(step, text) == entry, "导入改变了群存档的归属、名称或保存时间")
        missing = private_denied(step, "private-get", name)
        item = notice(step, second)
        wrong = step("verify-delivery", "unconfirmed", id=item["id"], delivery=evidence(PEER, second))
        check(wrong["state"]["reason"] == "wrong-chat" and notice(step, second) == item,
              "私聊画面推进了群答复")
        # Imported sendq entries are individual notices, each with a local index of zero.
        drain(step, item, 0, second, "sent", True)
        step("drain", "error", id=item["id"], index=0, delivery=evidence(TITLE, second))
        end = notice(step, last)
        check(end["id"] != item["id"], "两个分段共用一个回执编号")
        drain(step, end, 0, last, "wait", False)
    with lab.session(NORMAL, state) as step:
        check(step("delivery-status")["delay_ms"] == 1500, "重启丢失了发送间隔")
        check(notice(step, last) == end, "重启丢失或重复了待发段")
        step("advance", "flushed", seconds=2)
        drain(step, end, 0, last, "sent", True)
        step("ack", "error", id=end["id"])
        reply_notice(step, PEER, missing, wrong=TITLE)
        step("dispatch-peek", "error")
    with lab.session(NORMAL, state) as step:
        step("dispatch-peek", "error")
        status, live = step("status"), step("runtime-status")
        check(status["linked"] and status["files"] and not status["pending"] and not status["notices"] and not live["stations"]
              and "assistant" not in live, (status, live))
        check(archive(step, text) == entry, "投递结束后没有保留原全文及保存时间")
        reply_notice(step, PEER, private_denied(step, "still-private", name))
        roster = dict(contacts=[dict(name=PEER, agent="claude")],
                      groups=[dict(name=GROUP, agent="codex", self="助手", members=["李四"])])
        step("roster", roster=roster)
        step("archive-read", "error", mode="outbox", id=name)
        check(not step("archive-list", mode="outbox")["entries"], "成员撤权后仍可读取旧群全文")
        file_link(step, "remove", False)
        file_link(step, "add", False)
    with lab.session(NORMAL, state) as step:
        check_grant(step, False)
        attachment = dict(name="新增.txt", data=base64.b64encode(b"test\n").decode("ascii"))
        dropped = message(step, "unkeyed", PEER, "drop", attachment=attachment)
        check(dropped["reason"] == "file-link" and "inbound" not in dropped, dropped)


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="replies-", dir=root) as tmp:
        folder = Path(tmp)
        lab = Lab(binary, folder)
        modes = ("bridge", "host")
        with tempfile.TemporaryDirectory(dir=folder) as transit:
            with tempfile.TemporaryDirectory(dir=folder) as src:
                source = Path(src) / "state"
                with lab.session(NORMAL, source) as step:
                    check_grant(step, True)
                    file_link(step, "add", True)
                    file_link(step, "add", True)
                with lab.session(NORMAL, source) as step:
                    check_grant(step, True)
                    report = prepare(step)
                before = tree(source)
                for mode in modes:
                    directory = Path(transit) / mode
                    count = transfer(lab, mode + "-export", source, directory)
                    files = tree(directory)
                    check(len(files) == count and tree(source) == before, "导出改变了原仓或文件数量不符")
                    inspect(files, mode, *report)
            print("1. 重复开启文件通道并重启后，群助手完成站端自检，私聊助手打包两份附件并交回原私聊。群长答复首段已确认。")
            for mode in modes:
                directory = Path(transit) / mode
                files = tree(directory)
                count = transfer(lab, mode + "-import", directory, folder / mode)
                check(count == len(files) and tree(directory) == files, "导入修改了中转目录")
        check(not Path(src).exists() and not Path(transit).exists(), "仍然依赖原仓或中转目录")
        for index, mode in enumerate(modes, 2):
            resume(lab, folder / mode, *report)
            print(f"{index}. {mode} 迁移后仅向原群投递剩余两段。已核对全文、发送间隔和成员撤权。移除再开启文件通道后，未授权附件被拒收。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-replies-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
