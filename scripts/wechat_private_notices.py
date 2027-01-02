"""Replay low-space and failed file notices in a private, paused offline bridge."""

import json
from pathlib import Path
import sys
import tempfile
from types import MethodType, SimpleNamespace

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check
from demo import build
from host_files import B, HISTORY, Lab, NORMAL, message
from turns import A, CONTACTS, finish, publish, scan, transfer
from wechat_source_compare import extract
from workers import GROUP, TITLE, verify


NAME = "合成报告.txt"
GROUPS = [dict(name=GROUP, agent="codex", self="助手", members=["张三"])]
REASONS = ("missing", "unsure", "switch", "error", "not-pasted", "not-sent")


def original():
    # Only fixed observations. No disk reads, deletion, UI, sender or
    # deployment store is available to the selected methods.
    clock = SimpleNamespace(ms=0, free=None, present=False)
    calls, notices, notes, scans = [], [], [], []
    output = SimpleNamespace(record=lambda store, direction, name, status, wall: calls.append((store.root, status)),
                             drop_staged=lambda *_: None)
    paths = SimpleNamespace(join=lambda *p: "/".join(p), isfile=lambda _: clock.present)
    methods = extract("bridge.py", "housekeep _tell _file_crashed _file_switch_failed _send_file _ui_problem _send_failed",
                      "HOUSEKEEP_EVERY DISK_LOW_MB DISK_TELL_EVERY SEND_TRIES", owner="Bridge",
                      os=SimpleNamespace(path=paths), outfiles=output, id=id, getattr=getattr,
                      free_mb=lambda _: clock.free, prune=lambda folder, now: scans.append(folder))

    def peer(name):
        def record(text, kind=None):
            notices.append(dict(to=name, text=text, kind=kind))
        return SimpleNamespace(name=name, is_group=name == GROUP, store=SimpleNamespace(root=name),
                               outbox=SimpleNamespace(put=record))

    peers = [peer(A), peer(B), peer(GROUP)]
    worker = SimpleNamespace(peers=peers, store=peers[0].store, peer=peers[1], admin=peers[0],
                             outbox=SimpleNamespace(done=lambda _: None), _by_name=lambda name: peers[1] if name == B else None,
                             _note=notes.append, log=lambda *_: None, clock=lambda: clock.ms / 1000,
                             wall=lambda: clock.ms / 1000, housekept_at=None, disk_told_at=None, send_fails=0)
    worker._tell = MethodType(methods._tell, worker)
    worker._ui_problem = MethodType(methods._ui_problem, worker)

    def low(elapsed_ms, free):
        clock.ms += elapsed_ms
        clock.free = free
        start, count, old = len(scans), len(notices), len(notes)
        methods.housekeep(worker)
        if start == len(scans):
            return None
        check(scans[start:] == [name + "/" + sub for name in (A, B, GROUP)
                                for sub in ("held", "outbox", "unsent")], "治理对象或次序变化")
        return dict(dropped=0, low=notes[old:] == ["disk-low"], notices=len(notices)-count)

    def file(reason):
        clock.present = reason != "missing"
        worker.ui = SimpleNamespace(send_file=lambda *_: "unsure" if reason == "unsure" else "failed",
                                    problem=dict(why=reason))
        item = dict(id="fake", to=B, text=NAME, kind="file", path="memory")
        if reason == "switch":
            # The dispatcher calls this helper on the last failed switch.
            methods._file_switch_failed(worker, item, B)
        else:
            for _ in range(1 if reason in ("missing", "unsure") else 2):
                if reason == "error":
                    methods._file_crashed(worker, item)
                else:
                    methods._send_file(worker, item, B)
        status = "unsure" if reason == "unsure" else "failed"
        check(calls == [(B, status)] and len(notices) == 1 and notices[0]["kind"] == "notice",
              "原始附件说明或日志有误")
        # An explicit notice must stop after two failures. No archive
        # method, clock formatter or writable path is provided.
        for _ in range(2):
            methods._send_failed(worker, dict(id="issue", **notices[0]), "switch")
        check(len(notices) == 1 and worker.send_fails == 0, "原版提示派生了第二条说明")

    return low, file, notices


def roster(step, contacts=CONTACTS):
    result = step("roster", roster=dict(contacts=contacts, groups=GROUPS))
    check(result["contacts"] == len(contacts) and result["groups"] == 1, result)


def pause(step):
    step("mode", mode="manual", seq=1)
    step("dispatch-peek", "error")


def sample(step, low, elapsed, free):
    result = step("bridge-tick", tick=dict(elapsed_ms=elapsed, free_mb=free))
    check(result["state"] == "paused" and result.get("housekeeping") == low(elapsed, free), result)


def observe_file(step, reason):
    finish(step, B, answer="已核对乙方任务。")
    data = publish(step, NAME)
    scan(step)
    item = step("dispatch-peek", "notice")
    check(item["kind"] == "output" and item["to"] == B and item["attachment"]["data"] == data, item)
    evidence = dict(title=B)
    if reason == "switch":
        evidence["title"] = TITLE
    elif reason == "unsure":
        evidence["checks"] = [dict(cleared=True)]
    elif reason == "not-pasted":
        evidence["not_pasted"] = True
    elif reason == "not-sent":
        evidence["checks"] = [{}, {}]
    obs = dict(mode=reason) if reason in ("error", "missing") else dict(delivery=[evidence])
    if reason not in ("missing", "unsure"):
        retry = step("drain", "drained", id=item["id"], **obs)
        check(retry["status"] == "retry" and not retry["done"], retry)
        step("advance", "flushed", seconds=2)
    end = step("drain", "drained", id=item["id"], **obs)
    check(end["done"] and end["status"] == ("unsure" if reason == "unsure" else "failed")
          and end["reason"] == reason, end)
    step("advance", "flushed", seconds=2)
    return data


def migrate(lab, src, folder, mode, expected, previous=None):
    directory, target = folder / mode, folder / (mode+"-store")
    count = transfer(lab, mode + "-export", src, directory)
    root = directory / "home/ws02" if mode == "host" else directory
    check(not (directory / HISTORY).exists() and (root / ".wxbridge/pause").is_file(), "没有保留暂停或夹带历史")
    queue = (root / ".wxbridge/sendq.json").read_bytes()
    rows = json.loads(queue)
    check(len(rows) == len(expected) and all(set(item) == {"id", "kind", "to", "text"} for item in rows)
          and [dict(to=item["to"], text=item["text"], kind=item["kind"]) for item in rows] == expected,
          "原版收件人、种类、文字或顺序不符")
    check(len({item["id"] for item in rows}) == len(rows) and (previous is None or previous == queue),
          "跨两次迁移后待发编号或内容改变")
    check(transfer(lab, mode + "-import", directory, target) == count, mode)
    return target, queue


def clock_boundary(lab, folder):
    low, _, expected = original()
    store = folder / "source"
    with lab.session(NORMAL, store) as step:
        roster(step)
        pause(step)
        hour = 3600000
        for elapsed, free in [(0, 500), (hour-1, 499), (1, 499), (hour, 50)]:
            sample(step, low, elapsed, free)
    with lab.session(NORMAL, store) as step:
        for _ in range(10):
            sample(step, low, hour, 50)
        sample(step, low, hour-1, 0)
        sample(step, low, 1, 0)
        check([r["to"] for r in expected] == [A, B, A, B], "原版节流边界改变")
        step("dispatch-peek", "error")
    target, _ = migrate(lab, store, folder, "bridge", expected)
    with lab.session(NORMAL, target) as step:
        step("mode", mode="auto", seq=2)
        for original_row in expected:
            n = step("dispatch-peek", "notice")
            check(n["kind"] == "disk-low" and n["to"] == original_row["to"]
                  and n["parts"] == [original_row["text"]], n)
            verify(step, n, n["to"], True)
        step("dispatch-peek", "error")


def round_trip(lab, folder, reason):
    low, file, expected = original()
    source = folder / "source"
    with lab.session(NORMAL, source) as step:
        roster(step)
        data = observe_file(step, reason)
        file(reason)
        pause(step)
        sample(step, low, 0, 499)
        step("dispatch-peek", "error")
    check([r["to"] for r in expected] == [B, A, B], "群被误当成文件联系人")
    bridge, rows = migrate(lab, source, folder, "bridge", expected)
    with lab.session(NORMAL, bridge) as step:
        step("dispatch-peek", "error")
        denied = message(step, "paused", B, "drop", text="/取 " + NAME)
        check(denied["reason"] == "paused" and "attachment" not in denied, denied)
    host, _ = migrate(lab, bridge, folder, "host", expected, rows)
    with lab.session(NORMAL, host) as step:
        step("dispatch-peek", "error")
        step("mode", mode="auto", seq=2)
        alert = step("dispatch-peek", "notice")
        check(alert["kind"] == "delivery-issue" and alert["to"] == B and alert["parts"] == [expected[0]["text"]]
              and not any(k in alert for k in ("attachment", "file", "receipt")), alert)
        verify(step, alert, TITLE, False)
        step("file-unlink")
        step("ack", "error", id=alert["id"])
        other = step("dispatch-peek", "notice")
        check(other["kind"] == "disk-low" and other["to"] == A and other["parts"] == [expected[1]["text"]], other)
        verify(step, other, A, True)
        step("file-link")
    with lab.session(NORMAL, host) as step:
        check(step("dispatch-peek", "notice") == alert, "重启后附件说明或收件人改变")
        if reason == "switch":
            roster(step, [CONTACTS[0]])
            roster(step)
            step("ack", "error", id=alert["id"])
        else:
            for state in ("retry", "failed"):
                result = step("drain", "drained", id=alert["id"], delivery=[dict(title=A)])
                check(result["status"] == state and result["done"] == (state == "failed"), result)
            step("unsent", "error", id=alert["id"])
            low_msg = step("dispatch-peek", "notice")
            check(low_msg["kind"] == "disk-low" and low_msg["to"] == B and low_msg["parts"] == [expected[2]["text"]],
                  low_msg)
            verify(step, low_msg, B, True)
        step("dispatch-peek", "error")
        check(step("delivery-status")["unsent"] == 0, "提醒失败后意外归档")
    with lab.session(NORMAL, host) as step:
        step("dispatch-peek", "error")
        if reason == "unsure":
            claim = message(step, "explicit", B, "reply", text="/取 " + NAME)
            check(claim["to"] == B and claim["attachment"]["data"] == data, claim)
            step("verify-delivery", "ack", id=claim["receipt"],
                 delivery=[dict(title=B, checks=[dict(changed=True, cleared=True)])])
            step("ack", "error", id=claim["receipt"])
            step("dispatch-peek", "error")


def exercise(binary, work):
    lab = Lab(binary, work)
    for name in (*REASONS, "clock"):
        with tempfile.TemporaryDirectory(prefix="notice-"+name+"-", dir=work) as tmp:
            if name == "clock":
                clock_boundary(lab, Path(tmp))
            else:
                round_trip(lab, Path(tmp), name)
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-private-notices-") as tmp:
        root = Path(tmp).resolve()
        station = root / "station.exe"
        build(station)
        count, sessions = exercise(station, root)
    print(f"已核对六类附件说明、低磁盘提醒和手动暂停，完成 {count} 次交互、{sessions} 个会话。")
