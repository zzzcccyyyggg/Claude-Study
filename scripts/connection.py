"""Check bridge connection retries, offline input and one verified file digest."""

import base64
from contextlib import contextmanager
import hashlib
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from bootstrap import check
from chunks import PEER, station
from demo import build
from integrated_route import GROUP, OLD, observed_text


def tick(step, rows=None, ms=1000, **fields):
    if rows is not None:
        fields["screen"] = dict(title=PEER, rows=rows)
    return step("bridge-tick", tick=dict(elapsed_ms=ms, dispatch=True, **fields))


def notice(step, kind):
    item = step("dispatch-peek", "notice")
    check(item["kind"] == kind and item["to"] == PEER and item["parts"], item)
    step("ack", id=item["id"])
    step("dispatch-peek", "error")
    return item


def idle(step):
    state, live = step("status"), step("runtime-status")
    check(state["linked"] and not state["pending"] and not state["notices"], state)
    check(not live["stations"] and "assistant" not in live, live)


def exercise(binary, root):
    store = root / "state"
    expected = set(root.iterdir()) | {store}
    counts = []

    @contextmanager
    def session():
        with station(binary, root, store) as step:
            yield step
            counts.append(step.count)
        check(set(root.iterdir()) == expected, "退出后有临时文件残留")

    group = dict(title=GROUP, group=True, rows=[dict(side="L", sender="张三", text="此前的消息")])
    waiting = OLD + [dict(side="L", text="@codex 校验离线时的问题")]
    again = waiting + [dict(side="L", text="@codex 现在可以校验了吗")]
    with session() as step:
        route = step("status")
        check(route["work"] == "ws01" and route["comm"] != route["work"]
              and route["mode"] == "auto" and route["linked"] and route["files"], route)
        empty = tick(step, OLD, connection=dict(environments=[], config={}, no_peers=True))
        check(empty["state"] == "not-ready" and empty["why"] == "no-peers"
              and not empty["read"] and not empty["items"], empty)
        native = step("bridge-status-file")
        check(native["version"] == "D5" and native["why"] == "no-peers"
              and native["contacts"] == native["groups"] == native["sendq"] == 0
              and type(native["queued"]) is int and native["queued"] == 0
              and native["current"] is None and native["lastIn"] is None, native)
        before = tick(step, waiting, ms=4999, connection=dict(environments=[], config={}))
        check(before["why"] == "no-peers" and not before["read"] and not before["exit_code"], before)
        changed = tick(step, ms=1)
        check(changed["exit_code"] == 4 and changed["result"] == "reload", changed)
        first = tick(step, OLD)
        check(first["state"] == "not-ready" and first["why"] == "no-orca"
              and first["selection"] == "prime" and not first["items"], first)
        native = step("bridge-status-file")
        check(native["why"] == "no-orca" and native["contacts"] == native["groups"] == 1
              and native["current"] is None and native["queued"] == {}, native)
        baseline = tick(step, screen=group)
        check(baseline["why"] == "no-orca" and not baseline["items"], baseline)
        blocked = tick(step, waiting)
        entry, = blocked["items"]
        check(blocked["state"] == "not-ready" and blocked["why"] == "no-orca"
              and entry["reason"] == "not-ready" and not blocked.get("assistants"), blocked)
        warning = notice(step, "not-ready")
        # The environment changes at 29.999 s. Keep the original probe deadline.
        early = tick(step, again, ms=27999, connection=dict(environments=[route["work"]], config={}),
                     failed=["项目组"])
        check(early["state"] == "not-ready" and early["why"] == "no-orca" and early["read"]
              and not early["recheck"] and not early["exit_code"] and not early.get("assistants"), early)
        step("dispatch-peek", "error")
        idle(step)
        status = step("bridge-status")
        check(status["state"] == "not-ready" and status["why"] == "no-orca", status)

    with session() as step:
        check(step("bridge-status") == status, "重启后丢失连接故障状态")
        reload = tick(step, ms=1)
        check(reload["recheck"] and reload["result"] == "reload" and reload["exit_code"] == 4
              and not reload["items"] and not reload.get("assistants"), reload)
        connected = notice(step, "connected")
        check(connected["id"] != warning["id"], "恢复提示复用了故障提示编号")
        ready = tick(step, again, failed=["项目组"])
        check(ready["state"] == "running" and ready["why"] == "" and not ready["items"]
              and not ready["assistants"], ready)
        idle(step)
        check(not step("jobs")["jobs"], "离线问题生成了算力站任务")
        print("1. 空名单等待 5 秒重载，断连期间两次询问只提示一次。重启后到第 30 秒恢复，旧消息没有转交助手。")

        name = "重连校验.txt"
        data = "只校验恢复后新收到的附件。\n".encode()
        digest = hashlib.sha256(data).hexdigest()
        caption = "请校验这份新附件"
        visible = again + [dict(side="L", ocr=name), dict(side="L", text="@codex " + caption)]
        file = dict(kind="file", name=name, ready_ms=1000, data=base64.b64encode(data).decode("ascii"))
        incoming = again + [dict(visible[-2], fetch=file), visible[-1]]
        buffered = tick(step, incoming, failed=["项目组"])
        check([x["action"] for x in buffered["items"]] == ["buffer", "buffer"]
              and not buffered["assistants"], buffered)
        flushed = tick(step, ms=4000)
        request, = flushed["items"]
        sent, = flushed["assistants"]
        rid = request["id"]
        check(request["action"] == "forward" and request["comm"] == route["comm"]
              and request["work"] == route["work"] and request["peer"] == PEER
              and request["uploaded"] == 1 and request["body"] == caption + " data/transfer/in/" + name
              and sent["id"] == rid and sent["thread"] == "ext-codex" and sent["next"] == "wait"
              and sent["steps"].count("send") == 1 and sent["can_compute"], flushed)
        ack = notice(step, "ack")
        check(ack["request"] == rid, ack)
        task = dict(id=rid, task="文件校验", params=[digest])
        job = step("compute", "completed", **task)
        trace = job["requests"]
        check(job["slot"] == route["slot"] and job["job"] and trace[:2] == ["put", "run"]
              and all(op == "wait" for op in trace[2:])
              and job["result"] == f"{name} 共 {len(data)} 字节，SHA-256 为 {digest}", job)
        step("compute", "error", **task)
        key = {k: sent[k] for k in ("id", "thread", "handle")}
        completed, = tick(step, ms=3000, collect=[dict(key, use_result=True)])["assistants"]
        check(completed["next"] == "completed" and completed["steps"] == ["wait", "after"]
              and all(completed[k] == v for k, v in key.items()), completed)
        answer = step("dispatch-peek", "outbox")
        check(answer["to"] == PEER and answer["request"] == rid
              and job["result"] in "".join(answer["parts"]), answer)
        delivered = observed_text(step, answer, visible)
        step("dispatch-peek", "error")
        live = step("runtime-status")
        worker, = live["stations"]
        check(worker["process"] and worker["slot"] == job["slot"] and not worker["outstanding"]
              and live["assistant"]["stats"]["submissions"] == 1, live)
        print(f"2. 新附件经 {route['comm']} 转交 {route['work']}，站点 {job['slot']} 返回正确的 SHA-256，原私聊已确认。")

    with session() as step:
        replay = tick(step, delivered, ms=60000, failed=["项目组"])
        check(replay["read"] and replay["state"] == "running" and replay["why"] == ""
              and not replay["items"] and not replay["assistants"], replay)
        step("compute", "error", **task)
        step("ack", "error", id=answer["id"])
        step("dispatch-peek", "error")
        idle(step)
    print("3. 再次重启后强制重读同一画面，没有重复投递、计算或确认。")
    return sum(counts), len(counts)


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-connection-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
