"""Resume two independent offline assistant turns without resubmitting either."""

import hashlib
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from bootstrap import check
from chunks import NAME, PEER, enqueue, sample, station
from demo import build


GROUP = "项目组"
TITLE = "项目组(3)"


def verify(step, item, title, correct):
    before = [dict(side="L", text="合成前文")]
    after = before + [dict(side="R", text=item["parts"][0])]
    receipt = step("verify-delivery", "ack" if correct else "unconfirmed", id=item["id"],
                   delivery=[dict(title=title, before=before, checks=[dict(after=after)])])
    check(receipt["id"] == item["id"], receipt)
    if correct:
        step("ack", "error", id=item["id"])
    else:
        check(receipt["state"]["reason"] == "wrong-chat", receipt)
        check(step("dispatch-peek", item["action"]) == item, "错误会话推进了回执")


def check_worker(view, active, calls, submissions, recovered):
    worker = view["assistant"]
    check(worker["connected"] and worker["active"] == active and
          worker["stats"] == dict(calls=calls, submissions=submissions, recovered=recovered), worker)


def resume(step, sent, **observation):
    done = step("assistant", id=sent["id"], assistant=observation)
    check(done["next"] == "completed" and done["steps"] == ["wait", "after"]
          and not done["can_compute"] and not done["has_result"], done)
    for key in ("id", "handle", "thread", "choice"):
        check(done[key] == sent[key], (key, sent, done))
    step("assistant", "error", id=sent["id"], assistant=observation)


def exercise(binary, root):
    state = root / "state"
    data = sample(350000)
    digest = hashlib.sha256(data).hexdigest()
    total = 0

    def runtime():
        view = step("runtime-status")
        check(view["work"] == "ws01" and view["comm"] == "ws02" and view["transfer"]["connected"], view)
        files = view["files"]
        check(files["disk"] and files["in"] == 1 and files["bytes"] == len(data)
              and not files["results"] and not files["workspace"], files)
        return view

    with station(binary, root, state) as step:
        private = enqueue(step, data)
        peer = step("message", "forward", message=dict(id="group", title=TITLE, side="L",
                    sender="张三", text="@助手 合成测试是否已经登记"))
        group = peer["id"]
        check(peer["peer"] == GROUP and peer["agent"] == "codex" and
              peer["position"] == 1 and private != group, peer)
        sent = {r["id"]: r for r in step("assistant", assistant={})["items"]}
        check(set(sent) == {private, group} and sent[private]["handle"] != sent[group]["handle"]
              and sent[private]["thread"] != sent[group]["thread"] == peer["thread"], sent)
        for item in sent.values():
            check(item["steps"] == ["open", "list", "create", "before", "idle", "send"]
                  and item["choice"]["agent"] == "codex" and item["next"] == "wait"
                  and item["can_compute"] and not item["has_result"], item)
        for rid, to in ((private, PEER), (group, GROUP)):
            note = step("dispatch-peek", "notice")
            check(note["kind"] == "ack" and note["request"] == rid and note["to"] == to, note)
            step("ack", id=note["id"])
        step("dispatch-peek", "error")
        pending = step("assistant-status")
        check(len(pending["items"]) == 2 and all(r["next"] == "wait" and r["synthetic"]
              for r in pending["items"]), pending)
        check_worker(runtime(), active=2, calls=10, submissions=2, recovered=0)
        total += step.count
    print("1. 合成私聊附件和群聊问题分别进入两个队列，两个助手回合各提交一次。")

    with station(binary, root, state) as step:
        check(step("assistant-status") == pending, "重启后两个请求的状态发生变化")
        check(not step("assistant", assistant={})["items"], "已提交的请求被再次派发")
        check("assistant" not in runtime(), "回放期间启动了助手进程")
        job = step("compute", "completed", id=private, task="文件校验", params=[digest])
        trace = job["requests"]
        expected = f"{NAME} 共 {len(data)} 字节，SHA-256 为 {digest}"
        check(job["id"] == private and job["work"] == "ws01" and job["job"] and job["result"] == expected
              and trace[:5] == ["put", "xfer.pc", "chunk", "commit", "run"]
              and all(t == "wait" for t in trace[5:]), job)
        # Only the private turn owns this result.
        step("assistant", "error", id=group, assistant=dict(use_result=True))
        answer = "已登记群里的合成测试。"
        resume(step, sent[group], answer=answer)
        live = runtime()
        slot, = live["stations"]
        check(slot["process"] and slot["connected"] and not slot["outstanding"] and slot["slot"] == job["slot"], slot)
        check_worker(live, active=0, calls=2, submissions=0, recovered=1)
        reply = step("dispatch-peek", "outbox")
        check(reply["request"] == group and reply["to"] == GROUP and reply["parts"] == ["张三：" + answer]
              and "attachment" not in reply, reply)
        verify(step, reply, PEER, False)
        total += step.count
    print("2. 重启后算力站校验了私聊附件。群聊只恢复等待和读取答复，无法领取私聊结果。")

    with station(binary, root, state) as step:
        live = runtime()
        check(not live["stations"] and "assistant" not in live, "回放重复启动了算力或助手进程")
        check(step("dispatch-peek", "outbox") == reply, "待确认的群聊回执已改变")
        verify(step, reply, TITLE, True)
        remaining, = step("assistant-status")["items"]
        check(remaining["id"] == private and remaining["has_result"] and not remaining["can_compute"]
              and remaining["next"] == "wait", remaining)
        step("compute", "error", id=private, task="文件校验", params=[digest])
        resume(step, sent[private], use_result=True)
        live = runtime()
        check(not live["stations"], "领取原结果时重复启动了算力站")
        check_worker(live, active=0, calls=2, submissions=0, recovered=1)
        receipt = step("dispatch-peek", "outbox")
        check(receipt["request"] == private and receipt["to"] == PEER and
              receipt["parts"] == ["[codex] " + expected] and "attachment" not in receipt, receipt)
        verify(step, receipt, TITLE, False)
        verify(step, receipt, PEER, True)
        total += step.count
    print("3. 再次重启后按原回执确认群聊。私聊复用了原校验结果，两个会话都拒绝了错误的收件人。")

    with station(binary, root, state) as step:
        check(not step("assistant-status")["items"] and not step("assistant", assistant={})["items"],
              "确认后仍有待处理请求")
        step("dispatch-peek", "error")
        step("ack", "error", id=reply["id"])
        step("ack", "error", id=receipt["id"])
        final = step("status")
        check(not final["pending"] and not final["notices"], final)
        live = runtime()
        check(not live["stations"] and "assistant" not in live, "已确认回合重新启动了工作进程")
        total += step.count
    return total


def main():
    with tempfile.TemporaryDirectory(prefix="offline-workers-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        total = exercise(binary, root)
    print(f"通过 {total} 次离线交互和 3 次站端重启。助手恢复了两个回合，算力站只执行一次。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
