"""Follow synthetic copy, OCR and notification evidence through a local ZIP delivery."""

import base64
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_pc import answer, pc
from bootstrap import check, reply_notice
from bridge_files import GROUP_SENT, NO_PENDING, confirm_notice
from chunks import PEER, station
from demo import build
from host_files import message
from integrated_route import GROUP
from native_targets import FILES, claim_zip


def send(step, task, body, thread="ext-claude"):
    peer = "项目组" if thread == "ext-codex-g1" else PEER
    check(task["action"] == "forward" and task["position"] == 1 and task["peer"] == peer
          and task["work"] == "ws01" and task["comm"] == "ws02" and task["thread"] == thread
          and task["body"] == body and task["session"], task)
    sent = step("assistant", id=task["id"], assistant={})
    check(sent["id"] == task["id"] and sent["thread"] == thread and sent["handle"]
          and sent["next"] == "wait" and sent["steps"].count("send") == 1
          and sent["choice"]["agent"] == task["agent"] and sent["can_compute"], sent)
    note = step("dispatch-peek", "notice")
    check(note["request"] == task["id"] and note["kind"] == "ack" and note["to"] == peer, note)
    step("ack", id=note["id"])
    return {k: sent[k] for k in ("id", "thread", "handle")}


def finish_text(step, task, key):
    check(task["attachments"] == 0, task)
    reply = "已核对 " + key["id"]
    done = step("assistant", id=key["id"], assistant=dict(answer=reply))
    check(done["next"] == "completed" and all(done[k] == v for k, v in key.items()), done)
    check(not step("advance", "flushed", seconds=3)["items"], "意外产生了第二条请求")
    item = step("dispatch-peek", "outbox")
    check(item["to"] == task["peer"] and item["request"] == key["id"]
          and reply in "".join(item["parts"]) and "attachment" not in item, item)
    if task["peer"] != PEER:
        check(item["parts"][0].startswith("张三："), item)
    step("ack", id=item["id"])


def text_turn(step, task, body, thread="ext-claude"):
    finish_text(step, task, send(step, task, body, thread))


def screens(step):
    def tick(elapsed_ms=1000, **observations):
        row = step("bridge-tick", tick=dict(elapsed_ms=elapsed_ms, **observations))
        check(row["state"] == "running" and not row["why"], row)
        return row

    def read(rows, *, repeat=False):
        # Force an idle reread so deduplication is exercised on an unchanged frame.
        row = tick(elapsed_ms=61000 if repeat else 1000, screen=dict(title=PEER, rows=rows))
        check(row["read"] and row["alignment"] == "overlap" and row["to"] == PEER, row)
        return row["items"]

    baseline = [dict(side="L", text="已处理的消息"), dict(side="R", text="先前的答复")]
    connection = dict(restart=True, environments=["ws01"], config=dict(quote="inline", outAuto=False))
    first = tick(connection=connection, screen=dict(title=PEER, rows=baseline))
    old = dict(side="L", sender="张三", text="@助手 先前的群消息")
    group = tick(screen=dict(title=GROUP, group=True, rows=[old]))
    for row in (first, group):
        check(row["alignment"] == "first" and not row["items"], row)
    selected = tick(unread=[PEER])
    check(selected["selection"] == "switch-unread" and selected["to"] == PEER, selected)
    check(not read(baseline), "初始画面被重复处理")

    # The bubble stays visible while the copy is retried on the next observation.
    wrong = dict(side="L", ocr="请核对屏幕上的记录", copied="其他对话中的文字")
    retry, = read(baseline + [wrong])
    check(retry["action"] == "retry" and "id" not in retry, retry)
    visible = baseline + [dict(wrong, copied="请核对屏幕上的纪录", retried=True)]
    recovered, = read(visible)
    text_turn(step, recovered, "请核对屏幕上的纪录")
    check(not read(visible, repeat=True), "重试成功后重复处理了同一气泡")

    # Two copies of the first bubble are already available. Process the next
    # bubble once, in order, even though it addresses a different assistant.
    visible.extend([
        dict(side="L", ocr="@codex 核对第二份记录", copied="复制到了旧消息",
             retry_copy="@codex 核对第二份纪录"),
        dict(side="L", text="@claude 处理下一条消息"),
    ])
    second, third = read(visible)
    codex = send(step, second, "核对第二份纪录", "ext-codex")
    claude = send(step, third, "处理下一条消息", "ext-claude")
    check(codex["handle"] != claude["handle"] and len({t["id"] for t in (recovered, second, third)}) == 3,
          (codex, claude))
    finish_text(step, second, codex)
    finish_text(step, third, claude)
    check(not read(visible, repeat=True), "重复画面产生了额外请求")


def pending(step, item, peer, body, *context):
    check(item["reason"] == "pending" and item["peer"] == peer and item["to"] == PEER
          and all(word in item["text"] for word in (body, "/确认", *context)) and "id" not in item, item)
    state = step("status")
    check(not state["pending"] and state["notices"] == 1, state)
    confirm_notice(step, "confirm-prompt", PEER, item["text"], wrong=GROUP if peer != PEER else None)


def private_reply(step, mid, text):
    reply = message(step, mid, PEER, "reply", text=text)
    check(reply["to"] == reply["peer"] == PEER and reply["text"] and "id" not in reply, reply)
    if text in ("/确认", "/取消"):
        expected = "已取消等确认的消息" if text == "/取消" else NO_PENDING
        check(reply["text"] == expected, reply)
        confirm_notice(step, "confirm-result", PEER, expected)
    else:
        reply_notice(step, PEER, reply["text"])


def private_messages(step):
    body = "仅从屏幕读到的内容"
    pending(step, message(step, "ocr", PEER, "reply", ocr=body), PEER, body)
    text_turn(step, message(step, "confirmed", PEER, "forward", text="/确认"), body)
    private_reply(step, "confirmed-again", "/确认")

    # A truncated notification must not corroborate even a very similar OCR reading.
    body = "请把昨天最后一份归档列表按日期排序"
    pending(step, message(step, "truncated", PEER, "reply", ocr=body, notified=body + "…"), PEER, body)
    private_reply(step, "cancel", "/取消")
    private_reply(step, "cancelled", "/确认")

    # The second copy agrees with OCR and outranks a competing notification.
    divider = "\n-\x1c-\x1c-\x1c-\n"
    visible = "「甲：昨天发的通知」" + divider + "请核对记录[OK]"
    copied = "「甲：昨天发的通知[微笑]」" + divider + "请核对纪录[OK][握手]"
    evidence = dict(ocr=visible, notified=visible)
    message(step, "quote", PEER, "retry", **evidence, copied="另一条旧消息")
    task = message(step, "quote", PEER, "forward", **evidence, copied=copied, retried=True)
    text_turn(step, task, "上一条你说的：昨天发的通知\n请核对纪录[OK]")

    # The length limit is measured inside the brackets, before stripping spaces.
    private_reply(step, "card", "[Contact Card]")
    ordinary = "[ Contact Card]"
    text_turn(step, message(step, "long", PEER, "forward", text=ordinary), ordinary)


def group_messages(step):
    for mid, sender, reason, fields in (
        ("stranger", "未登记", "unknown-peer", dict(text="@助手 请求")),
        ("unknown", "", "not-member", dict(text="@助手 请求")),
        ("quote-only", "张三", "no-at", dict(text="「甲：@助手 旧消息」\n- - - -\n这次没有提及")),
        ("notice-only", "张三", "no-at", dict(ocr="正文", notified="@助手 正文")),
        ("other", "张三", "no-at", dict(text="@别人 请回复")),
    ):
        item = message(step, mid, GROUP, "drop", sender=sender, **fields)
        check(item["reason"] == reason and "to" not in item and "id" not in item, item)

    # Even an exact notification cannot turn a group OCR reading into a trusted request.
    visible = "@助手 核对群消息"
    item = message(step, "group-ocr", GROUP, "reply", sender="张三", ocr=visible, notified=visible)
    pending(step, item, "项目组", "核对群消息", "项目组", "张三")
    task = message(step, "accept-group", PEER, "forward", text="/确认")
    check(task["to"] == PEER and task["text"] == GROUP_SENT, task)
    key = send(step, task, "张三：核对群消息", "ext-codex-g1")
    confirm_notice(step, "confirm-sent", PEER, GROUP_SENT, wrong=GROUP)
    finish_text(step, task, key)
    visible = "「甲：旧消息」\n- - - -\n＠ 助手 请看正文"
    task = message(step, "member", GROUP, "forward", sender="张三", ocr=visible, copied=visible + "[微笑]")
    text_turn(step, task, "张三：请看正文", "ext-codex-g1")


def archive(step):
    paths = []
    for index, (name, data) in enumerate(FILES.items()):
        attachment = dict(name=name, data=base64.b64encode(data).decode("ascii"))
        receipt = message(step, f"file-{index}", PEER, "buffer", attachment=attachment)
        check(receipt["inbound"]["name"] == name and receipt["agent"] == "claude", receipt)
        paths.append("data/transfer/in/" + name)
    # Only the notification supplies the exact caption that should reach Codex.
    evidence = dict(ocr="@codex 请帮我打包两份附件", copied="@claude 早上好",
                    notified="@codex 请帮忙打包两份附件[握手]")
    message(step, "pack", PEER, "retry", **evidence)
    check(not step("status")["pending"], "冲突尚未重试就提交了附件")
    buffered = message(step, "pack", PEER, "buffer", **evidence, retried=True)
    duplicate = message(step, "pack", PEER, "drop", **evidence, retried=True)
    check(buffered["agent"] == "codex" and duplicate["reason"] == "duplicate", (buffered, duplicate))
    task, = step("advance", "flushed", seconds=4)["items"]
    check(task["uploaded"] == task["attachments"] == len(paths), task)
    key = send(step, task, "请帮忙打包两份附件 " + " ".join(paths), "ext-codex")
    check(not step("runtime-status")["stations"], "任务提交前已启动算力站")
    command = ["pc", "run", "ZIP打包", *paths]
    packed = pc(step, key, command, "completed")
    check(packed["task"] == "ZIP打包" and packed["slot"] == 1 and packed["job"]
          and packed["requests"][:3] == ["put", "put", "run"] and packed["requests"][-1] == "get", packed)
    offer = answer(step, (key, packed, command))
    get = "/取 " + offer["file"]["name"]
    denied = message(step, "group-get", GROUP, "reply", sender="张三", text="@助手 " + get)
    check(denied["to"] == "项目组" and "attachment" not in denied and "receipt" not in denied, denied)
    reply_notice(step, "项目组", denied["text"], wrong=PEER, title=GROUP)
    claim_zip(step, offer, packed)
    repeat = message(step, "again", PEER, "reply", text=get)
    check("attachment" not in repeat and "receipt" not in repeat, repeat)
    reply_notice(step, PEER, repeat["text"])


def exercise(binary, root):
    with station(binary, root) as step:
        screens(step)
        print("1. 跨帧复制重试和同帧二次复制均已核对，后续气泡按顺序交给各自的助手，重复画面没有重发。")
        private_messages(step)
        print("2. 私聊核对了识别确认、截断通知、复制重试、引用内联及表情和占位符。")
        group_messages(step)
        print("3. 群聊只接受登记成员的正文提及。群通知不能代替复制，主控确认后仍回原群。")
        archive(step)
        live, state = step("runtime-status"), step("status")
        check(live["assistant"]["stats"]["submissions"] == 9 and not live["files"]["results"]
              and not state["pending"] and not state["notices"], (live, state))
        print("4. 私聊重试后按完整通知选择 Codex，算力站打包两份附件，原私聊领取并核对 ZIP。")
        return step.count, 1


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-messages-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
