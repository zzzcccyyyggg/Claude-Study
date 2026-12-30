"""Move a synthetic communication directory, then finish a group question and a private ZIP."""

import base64
import hashlib
import io
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from bootstrap import check, reply_notice
from calibration import example
from chunks import PEER, station
from demo import build
from workers import GROUP, TITLE, verify


ADMIN = "值班员"
NAME = "日报.txt"
SAMPLES = {NAME: "第一份合成日报\n".encode(), "日报-2.txt": "第二份合成日报\n".encode()}
HISTORY = [dict(side="L", text="以前的私聊"), dict(side="R", text="已回复")]
ROOM = [dict(side="L", text="@助手 这条是旧问题")]
GROUP_PROMPT = f"群「{GROUP}」里 张三 的这句话没能复制到原文，我认出来的是：\n核对一下\n回 /确认 才交给这个群的智能体，10 分钟内有效"
GROUP_SENT = f"已交给群「{GROUP}」的智能体，答复会发到群里"
NO_PENDING = "没有等确认的消息（10 分钟内有效，可能已经过期）"


def confirm_notice(step, kind, to, text, *, wrong=None):
    note = step("dispatch-peek", "notice")
    check(note["kind"] == kind and note["to"] == to and note["parts"] == [text]
          and not note.get("request") and "attachment" not in note, note)
    if wrong:
        verify(step, note, wrong, False)
    verify(step, note, to, True)


def message(step, mid, text, title=PEER, action="reply"):
    return step("message", action, message=dict(id=mid, side="L", title=title, text=text))


def upload(step, mid, data):
    file = dict(name=NAME, data=base64.b64encode(data).decode("ascii"))
    return step("message", "buffer", message=dict(id=mid, title=PEER, side="L", attachment=file))["inbound"]


def prepare(step):
    private = [dict(name=p, agent="claude") for p in (PEER, ADMIN)]
    groups = [dict(name=GROUP, agent="codex", self="助手", members=["张三"])]
    step("roster", roster=dict(contacts=private, groups=groups))
    selected = message(step, "choose", "@codex")
    check(selected["to"] == PEER and selected["agent"] == "codex", selected)
    reply_notice(step, PEER, selected["text"], wrong=ADMIN)
    step("roster", roster=dict(contacts=private[::-1], groups=groups))
    step("mode", mode="auto", seq=17)
    step(**example())
    step("seen-load", seen=dict(title=PEER, bubbles=HISTORY))
    step("seen-load", seen=dict(title=ADMIN, bubbles=[]))
    step("seen-load", seen=dict(title=TITLE, group=True, bubbles=ROOM))
    request = message(step, "old", "核对值班记录", ADMIN, "forward")
    sent = step("assistant", id=request["id"], assistant={})
    check(sent["next"] == "wait" and sent["thread"] == "ext-claude-2", sent)
    pending = step("message", "reply", message=dict(
        id="group", title=TITLE, sender="张三", side="L", ocr="@助手 核对一下"))
    check(pending["reason"] == "pending" and pending["to"] == ADMIN and pending["text"] == GROUP_PROMPT, pending)
    check(upload(step, "first", SAMPLES[NAME])["name"] == NAME, "入件名称错误")
    check(step("status")["pending"] == 1, "待核对文字或未满期附件过早提交")
    return step("calibration")


def resume(step, calibration):
    check(step("calibration") == calibration, "五点校准未保留")
    step("mode", "error", mode="manual", seq=17)
    check(step("status")["mode"] == "auto", "重复的控制序号生效")
    files = step("runtime-status")["files"]
    check(files["disk"] and files["in"] == 1 and files["bytes"] == len(SAMPLES[NAME]), files)
    for title, rows in ((PEER, HISTORY), (TITLE, ROOM)):
        saved = step("seen-export", seen=dict(title=title, group=title == TITLE))
        check(saved["bubbles"] == rows, saved)
    repeated = step("bridge-tick", tick=dict(screen=dict(title=PEER, rows=HISTORY), failed=[ADMIN, GROUP]))
    check(repeated["alignment"] == "overlap" and not repeated["items"], repeated)
    held, = step("assistant-status")["items"]
    check(held["synthetic"] and held["next"] == "wait" and held["thread"] == "ext-claude-2", held)
    check(not step("assistant", assistant={})["items"], "已发送的问题被重复提交")
    note = step("dispatch-peek", "notice")
    check(note["kind"] == "ack" and note["to"] == ADMIN and note["request"] == held["id"], note)
    step("ack", id=note["id"])
    confirm_notice(step, "confirm-prompt", ADMIN, GROUP_PROMPT, wrong=PEER)
    done = step("assistant", id=held["id"], assistant=dict(answer="旧记录已经核对。"))
    check(done["steps"] == ["wait", "after"] and done["next"] == "completed", done)
    reply = step("dispatch-peek", "outbox")
    check(reply["to"] == ADMIN and reply["parts"] == ["[claude] 旧记录已经核对。"], reply)
    verify(step, reply, ADMIN, True)
    wrong = message(step, "former", "/确认")
    check(wrong["agent"] == "codex" and wrong["text"] == NO_PENDING, wrong)
    confirm_notice(step, "confirm-result", PEER, NO_PENDING)
    group = message(step, "accept", "/确认", ADMIN, "forward")
    check(group["body"] == "张三：核对一下" and group["thread"] == "ext-codex-g1"
          and group["peer"] == GROUP and not group["attachments"], group)
    check(group["to"] == ADMIN and group["text"] == GROUP_SENT, group)
    check(message(step, "again", "/确认", ADMIN)["text"] == NO_PENDING, "重复接受群消息")
    second = upload(step, "second", SAMPLES["日报-2.txt"])
    check(second["name"] == "日报-2.txt" and second["attempts"] == 2, second)
    message(step, "caption", "打包这两份日报", action="buffer")
    check(not step("advance", "flushed", seconds=3)["items"], "批次过早发出")
    batch, = step("advance", "flushed", seconds=1)["items"]
    check(batch["peer"] == PEER and batch["thread"] == "ext-codex" and batch["uploaded"] == 2
          and batch["body"] == "打包这两份日报 data/transfer/in/日报.txt data/transfer/in/日报-2.txt", batch)
    return group["id"], batch["id"]


def complete(step, group, private):
    for rid, peer in ((group, GROUP), (private, PEER)):
        sent = step("assistant", id=rid, assistant={})
        check(sent["next"] == "wait" and sent["can_compute"], sent)
        ack = step("dispatch-peek", "notice")
        check(ack["kind"] == "ack" and ack["to"] == peer and ack["request"] == rid, ack)
        step("ack", id=ack["id"])
        if peer == GROUP:
            confirm_notice(step, "confirm-sent", ADMIN, GROUP_SENT, wrong=TITLE)
            confirm_notice(step, "confirm-result", ADMIN, NO_PENDING)
    job = step("compute", "submitted", id=private, task="ZIP打包", mode="background")
    check(job["requests"] == ["put", "put", "run"], job)
    live = step("runtime-status")
    worker, = live["stations"]
    check(worker["process"] and worker["connected"] and worker["outstanding"]
          and live["assistant"]["active"] == 2 and live["transfer"]["connected"], live)
    result = step("wait", "completed", id=job["job"])
    check(result["id"] == private and result["requests"][-1] == "get", result)
    step("assistant", "error", id=group, assistant=dict(use_result=True))
    step("assistant", id=group, assistant=dict(answer="核对完成。"))
    reply = step("dispatch-peek", "outbox")
    check(reply["to"] == GROUP and reply["parts"] == ["张三：核对完成。"] and "attachment" not in reply, reply)
    verify(step, reply, PEER, False)
    verify(step, reply, TITLE, True)
    step("assistant", id=private, assistant=dict(use_result=True))
    step("advance", "flushed", seconds=3)
    offer = step("dispatch-peek", "outbox")
    check(offer["to"] == PEER and offer["file"]["status"] == "offered" and "attachment" not in offer, offer)
    return offer


def collect(step, offer):
    view = step("runtime-status")
    check(not view["stations"] and "assistant" not in view and view["files"]["results"] == 1, view)
    check(step("dispatch-peek", "outbox") == offer, "重启改变了未确认出件")
    step("ack", id=offer["id"])
    command = "/取 " + offer["file"]["name"]
    other = message(step, "other", command, ADMIN)
    check("attachment" not in other, "其他联系人领取了出件")
    reply_notice(step, ADMIN, other["text"])
    claim = message(step, "mine", command)
    check(claim["file"]["status"] == "queued", claim["file"])
    raw = base64.b64decode(claim["attachment"]["data"], validate=True)
    with zipfile.ZipFile(io.BytesIO(raw)) as archive:
        check(sorted(archive.namelist()) == sorted(SAMPLES), archive.namelist())
        for name, data in SAMPLES.items():
            check(archive.read(name) == data, name)
    proof = [dict(title=PEER, checks=[dict(changed=True, cleared=True)])]
    step("verify-delivery", "ack", id=claim["receipt"], delivery=proof)
    repeated = message(step, "redeliver", command)
    check("attachment" not in repeated, "重复领取了同一文件")
    reply_notice(step, PEER, repeated["text"])
    final = step("status")
    check(not final["pending"] and not final["notices"], final)


def tree(folder):
    return {p.relative_to(folder).as_posix(): p.read_bytes() for p in folder.rglob("*") if p.is_file()}


def inspect(files):
    def saved(name):
        return json.loads(files[".wxbridge/" + name + ".json"])

    index = json.loads(files["snapshot.json"])
    digests = {name: hashlib.sha256(data).hexdigest() for name, data in files.items() if name != "snapshot.json"}
    check(index["version"] == 2 and index["sha256"] == digests, "导出索引和文件内容不一致")
    receipt = index["input_receipts"][NAME]
    check(receipt["slot"] == "1" and receipt["binding"] and receipt["modified"], "私聊附件归属缺失")
    roster = json.loads(files["control/contacts.json"])
    check([p["name"] for p in roster["contacts"]] == [ADMIN, PEER], roster)
    check(saved("peers") == dict(slots={PEER: 1, ADMIN: 2}, next=3), "私聊换序改变了编号")
    check(saved("group-slots") == dict(slots={GROUP: 1}, next=2), "群聊编号错误")
    check(saved("route") == dict(current="codex", default="claude"), "旧联系人选择丢失")
    check(saved("peers/g1/route")["current"] == "codex", "群聊路由丢失")
    check(saved("bubbles") == HISTORY and saved("peers/g1/bubbles") == ROOM, "用于去重的历史气泡丢失")
    task, = saved("peers/2/queue/claude")
    notice, prompt = saved("sendq")
    check(task["state"] == "sent" and task["text"] == "核对值班记录" and task["before"], task)
    check(notice["to"] == ADMIN and notice["kind"] == "ack" and notice["target"] == "claude", notice)
    check(prompt == dict(id=prompt["id"], to=ADMIN, text=GROUP_PROMPT) and notice["id"] != prompt["id"], prompt)
    source = dict(kind="confirm-prompt", to=ADMIN, to_slot="2", peer=GROUP, slot="g1", member="张三", agent="codex")
    check(index["confirmations"] == {prompt["id"]: source}, "群提示丢失原成员或主控编号")
    pending = saved("peers/2/pending")
    check(pending["group"] == GROUP and pending["sender"] == "张三" and pending["target"] is None
          and pending["text"] == "张三：核对一下" and saved("pending") is None, pending)
    check(saved("batch")["items"] == [dict(kind="file", name=NAME)], "附件批次不完整")
    check(files["data/transfer/in/" + NAME] == SAMPLES[NAME], "入件内容错误")
    check(saved("modeseq") == dict(seq=17) and saved("layout") and saved("status")["contacts"] == 2,
          "控制或校准数据缺失")


def exercise(binary, root):
    total = 0
    fresh = root / "新仓"
    env = dict(os.environ, TEMP=str(root), TMP=str(root), TMPDIR=str(root))

    def transfer(action, source, target, reject=False):
        nonlocal total
        total += 1
        run = subprocess.run([binary, "-offline-" + action, source, target], cwd=root, env=env,
                             stdin=subprocess.DEVNULL, capture_output=True, timeout=45)
        if reject:
            check(run.returncode != 0 and not run.stdout, (action, run.returncode, run.stdout[:160]))
            return
        check(run.returncode == 0 and len(run.stdout.splitlines()) == 1,
              (action, run.returncode, run.stderr.decode("utf-8", errors="replace")))
        reply = json.loads(run.stdout)
        check(reply["action"] == action and reply["comm"] == "ws02" and reply["work"] == "ws01", reply)
        check(reply["files"] == len(tree(target if action == "bridge-export" else source)), reply)

    # Neither the exporting store nor its interchange directory survives this block.
    with tempfile.TemporaryDirectory(prefix="sources-", dir=root) as tmp:
        old, directory = Path(tmp) / "旧仓", Path(tmp) / "通信区"
        with station(binary, root, old) as step:
            calibration = prepare(step)
            total += step.count
        transfer("bridge-export", old, directory)
        files = tree(directory)
        inspect(files)
        print(f"1. 导出 {len(files)} 个文件，核对换序后的编号、助手选择、群聊确认和私聊附件。")
        transfer("bridge-import", directory, fresh)
        state = tree(fresh)
        transfer("bridge-import", directory, fresh, reject=True)
        transfer("bridge-export", old, directory, reject=True)
        check(tree(fresh) == state and tree(directory) == files, "重复导入或导出覆盖了现有内容")
        invalid = Path(tmp) / "无效目标"
        transfer("bridge-import", old, invalid, reject=True)
        transfer("bridge-export", directory, invalid, reject=True)
        # A separate synthetic native tree has no station-specific manifest.
        bare, alternate = Path(tmp) / "原格式", Path(tmp) / "独立副本"
        shutil.copytree(directory, bare, ignore=shutil.ignore_patterns("snapshot.json", NAME))
        transfer("bridge-import", bare, invalid, reject=True)
        check(not invalid.exists(), "无效输入创建了目标")
        relative = Path("data/transfer/in") / NAME
        shutil.copy2(directory / relative, bare / relative)
        transfer("bridge-import", bare, alternate)
        with station(binary, root, alternate) as step:
            check(step("runtime-status")["files"]["in"] == 1, "原格式未导入附件")
            check(step("assistant-status")["items"][0]["next"] == "wait", "原格式未保留已发状态")
            total += step.count
    check(not old.exists() and not directory.exists(), "临时源目录仍在")
    print("2. 验证原格式独立导入，拒绝覆盖、错误源目录及缺少的批次附件。旧仓和中转目录已移除。")

    with station(binary, root, fresh) as step:
        group, private = resume(step, calibration)
        total += step.count
    print("3. 新仓恢复待答请求，跳过重复画面。仅新首位联系人能确认群消息，同名附件自动改名并合并。")
    with station(binary, root, fresh) as step:
        offer = complete(step, group, private)
        total += step.count
    print("4. 重启后工作区分别处理群聊和私聊，独立算力站打包两份日报，群聊无法读取私聊结果。")
    with station(binary, root, fresh) as step:
        collect(step, offer)
        total += step.count
    print("5. 再次重启未重复执行任务。仅原发件人可领取 ZIP，两份附件逐字节一致。")
    return total


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-bridge-files-") as temp:
        root = Path(temp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count = exercise(binary, root)
    print(f"通过 {count} 次离线交互，临时目录已清理。")
