"""Exercise one offline route from an observed screen to a verified ZIP receipt."""
import base64
from contextlib import contextmanager
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from demo import build
from bootstrap import check, reply_notice
from chunks import NAME, PEER, station
from host_files import message
from results import delivery, sample

CAPTION = "请把新收到的合成文本打包"
OLD = [dict(side="L", text="@codex 已处理的旧问题"), dict(side="R", text="此前已完成")]
GROUP = "项目组(3)"


def tick(step, rows=None, ms=1000, **values):
    if rows is not None:
        values["screen"] = dict(title=PEER, rows=rows)
    row = step("bridge-tick", tick=dict(elapsed_ms=ms, dispatch=True, **values))
    check(row["result"] == "running" and row["state"] == "running", "bridge tick stopped")
    return row


def observed_text(step, item, before):
    check(item["to"] == PEER and item["parts"], "wrong text destination")
    for index, text in enumerate(item["parts"]):
        after = before + [dict(side="R", text=text)]
        # Delivery evidence is plain text. Intake can also include OCR and fetch data.
        view = [dict(side=r["side"], text=r.get("text", r.get("ocr", ""))) for r in before]
        evidence = dict(title=PEER, before=view, checks=[dict(after=view + [after[-1]])])
        receipt = dict(id=item["id"], index=index, evidence=evidence)
        result = tick(step, before, ms=3000, receipt=receipt, failed=["项目组"])
        sent = result["delivery"]
        check(sent["status"] == "sent" and sent["index"] == index and sent["id"] == item["id"]
              and sent["done"] == (index == len(item["parts"]) - 1) and not result["assistants"], result)
        before = after
    return before


def exercise(binary, root):
    counts = []
    store = root / "host"

    @contextmanager
    def session():
        with station(binary, root, store) as step:
            yield step
            counts.append(step.count)
        check({p.name for p in root.iterdir()} == {store.name}, "temporary worker files remain")

    content = sample()
    new = OLD + [dict(side="L", ocr=NAME), dict(side="L", text="@codex " + CAPTION)]
    incoming = [*OLD, dict(new[-2], fetch=dict(kind="file", name=NAME, ready_ms=1000,
                                              data=base64.b64encode(content).decode("ascii"))), new[-1]]
    group = dict(title=GROUP, group=True, rows=[dict(side="L", sender="张三", text="@助手 较早的消息")])
    with session() as step:
        route = step("status")
        check(route["linked"] and route["mode"] == "auto" and route["files"] and not route["pending"], route)
        check(not step("runtime-status")["stations"], "station started without a job")
        for initial in (tick(step, OLD), tick(step, screen=group)):
            check(initial["alignment"] == "first" and initial["selection"] == "prime"
                  and not initial["items"] and not initial["assistants"], "old bubbles dispatched")
        switch = tick(step, unread=[PEER])
        check(switch["selection"] == "switch-unread" and switch["to"] == PEER, switch)
        check(not tick(step, OLD)["items"], "baseline was dispatched")
        read = tick(step, incoming)
        first, second = read["items"]
        check(read["alignment"] == "overlap" and first["action"] == second["action"] == "buffer"
              and not read["assistants"] and second["agent"] == "codex", "bad attachment batch")
        fetch = first["inbound"]
        check(fetch["name"] == NAME and fetch["attempts"] == 1 and fetch["polls"] == 2
              and fetch["elapsed_ms"] == 1000, fetch)
        duplicate = tick(step, incoming)
        check(not duplicate["items"] and not duplicate["assistants"], "repeated screen dispatched")
        dispatched = tick(step, ms=4000)
        task, = dispatched["items"]
        sent, = dispatched["assistants"]
        rid = task["id"]
        check(task["peer"] == PEER and task["action"] == "forward" and task["work"] == route["work"]
              and task["comm"] == route["comm"] and task["attachments"] == task["uploaded"] == 1
              and task["thread"] == sent["thread"] == "ext-codex"
              and task["body"] == CAPTION + " data/transfer/in/" + NAME, task)
        check(sent["id"] == rid and sent["next"] == "wait" and sent["can_compute"]
              and sent["steps"] == ["open", "list", "create", "before", "idle", "send"], sent)
        live = step("runtime-status")
        check(live["transfer"]["connected"] and live["files"]["disk"] and live["files"]["in"] == 1
              and live["assistant"]["connected"] and live["assistant"]["stats"]["submissions"] == 1
              and not live["stations"], live)
        check([p.read_bytes() for p in root.glob("wscompute-xfer-*/in/*") if p.is_file()] == [content],
              "attachment changed or duplicated on disk")
        early = step("dispatch-peek", "notice")
        check(early["kind"] == "ack" and early["request"] == rid, early)
        with_ack = observed_text(step, early, new)
        request = dict(id=rid, task="ZIP打包", mode="background")
        job = step("compute", "submitted", **request)
        jid = job["job"]
        check(jid and job["requests"] == ["put", "xfer.pc", "chunk", "commit", "run"], job)
        worker, = step("runtime-status")["stations"]
        check(worker["process"] and worker["connected"] and worker["outstanding"]
              and worker["slot"] == job["slot"] == route["slot"] == 1
              and len(list(root.glob("zones-slot-*"))) == 1, worker)
        step("compute", "error", **request)
        result = step("wait", "completed", id=jid)
        trace = result["requests"]
        check(result["id"] == rid and result["job"] == jid and result["work"] == task["work"]
              and result["state"] == "done" and result["receiver_process"] is True and result["resumed_blocks"] == 0
              and trace[-4:] == ["get", "xfer.pc", "want", "sum"] and trace[:-4]
              and all(t == "wait" for t in trace[:-4]), result)
        live = step("runtime-status")
        size = live["files"]["bytes"] - len(content)
        check(live["files"]["results"] == 1 and not live["stations"][0]["outstanding"]
              and size > 256 * 1024 and str(size) in result["result"], live)
        step("wait", "error", id=jid)

    with session() as step:
        live = step("runtime-status")
        check(not live["stations"] and "assistant" not in live and live["files"]["results"] == 1, live)
        pending, = step("assistant-status", mode="collect")["items"]
        check(pending["id"] == rid and pending["has_result"] and not pending["can_compute"], pending)
        step("compute", "error", **request)
        observation = {key: pending[key] for key in ("id", "thread", "handle")}
        check(all(sent[key] == value for key, value in observation.items()), pending)
        done, = tick(step, ms=3000, collect=[dict(observation, use_result=True)])["assistants"]
        check(done["next"] == "completed" and done["handle"] == sent["handle"]
              and done["id"] == rid and done["steps"] == ["wait", "after"], done)
        offer = step("dispatch-peek", "outbox")
        check(offer["request"] == rid and offer["downloaded"] and offer["file"]["status"] == "offered"
              and offer["file"]["size"] == size and result["result"] in "".join(offer["parts"])
              and "attachment" not in offer, offer)
        with_offer = observed_text(step, offer, with_ack)
        filename = offer["file"]["name"]
        cmd = "/取 " + filename
        refused = message(step, "group", GROUP, "reply", sender="张三", text="@助手 " + cmd)
        reply_notice(step, "项目组", refused["text"])
        check("attachment" not in refused and "receipt" not in refused, "group received a private file")
        visible = with_offer + [dict(side="L", text=cmd)]
        response = tick(step, visible, failed=["项目组"])
        claim, = response["items"]
        check(not response["assistants"] and claim["to"] == PEER and claim["file"]["status"] == "queued"
              and claim["attachment"]["name"] == filename, "wrong attachment or recipient")
        raw = base64.b64decode(claim["attachment"]["data"], validate=True)
        check(len(raw) == size, "ZIP size mismatch")
        with zipfile.ZipFile(io.BytesIO(raw)) as z:
            check(z.namelist() == [NAME] and z.read(NAME) == content, "ZIP content mismatch")
        receipt = claim["receipt"]
        wrong = delivery(step, receipt, "其他会话", "unconfirmed")
        check(wrong["state"]["reason"] == "wrong-chat", wrong)
        live = step("runtime-status")
        stats = live["assistant"]["stats"]
        check(not live["stations"] and stats["submissions"] == 0 and stats["recovered"] == 1, live)

    with session() as step:
        check(delivery(step, receipt, PEER, "ack")["id"] == receipt, "valid receipt lost on restart")
        delivery(step, receipt, PEER, "error")
        repeat = message(step, "again", PEER, "reply", text=cmd)
        reply_notice(step, PEER, repeat["text"])
        check("attachment" not in repeat and "receipt" not in repeat, "ZIP claimed twice")
        journal = message(step, "journal", PEER, "reply", text="/文件")["text"]
        reply_notice(step, PEER, journal)
        check(filename in journal and "已发出" in journal, journal)
        step("dispatch-peek", "error")
        live = step("runtime-status")
        status = step("status")
        check(not live["stations"] and not live["files"]["results"] and not status["pending"]
              and not status["notices"], "pending result or repeated work")

    check(counts == [18, 13, 11], counts)
    print(f"1. 切回未读私聊，{fetch['polls']} 次检查后收到 {len(content)} 字节附件。重复画面未触发第二次派发。")
    print(f"2. {task['comm']} 将文字与文件交给 {task['work']}，站点 {worker['slot']} 返回 {size} 字节 ZIP。")
    print("   站端请求顺序为 " + " → ".join(job["requests"] + trace))
    print("3. 第一次重启后，主循环核对原请求和终端，只收回已有成果，原私聊领取并解包。拒绝群聊冒领和其他会话确认。")
    print("4. 第二次重启后确认原回执，拒绝重复确认与重复领取。")
    return sum(counts), len(counts)


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-integrated-") as tmp:
        binary = Path(tmp).resolve() / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        root = binary.parent / "session"
        root.mkdir()
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次离线交互，启动了 {sessions} 个会话进程，临时目录已清理。")
