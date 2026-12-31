"""Back up two pending attachments and resume each on its original station."""

import argparse
import base64
from hashlib import sha256
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

sys.dont_write_bytecode = True
from bootstrap import check
from bridge_files import tree
from demo import build
from host_files import A, B, EMPTY, HISTORY, INDEX, STATE, USERS, Lab, message, panel, start_pair
from turns import transfer
from workers import verify


# Both peers submit an equally sized file with the same name and different bytes.
ROUTES = {A: ("ws01", "ws02", 2), B: ("ws03", "ws04", 1)}
NAME = "example.txt"
SOURCE = "data/transfer/in/" + NAME


def payload(peer):
    work, _, _ = ROUTES[peer]
    return ("sample-" + work).encode()


def submit(step, peer):
    work, comm, _ = ROUTES[peer]
    start_pair(step, work, comm, peer)
    if peer == A:
        panel(step, "/ws02/filelink", dict(on=True))
    packet = dict(name=NAME, data=base64.b64encode(payload(peer)).decode("ascii"))
    upload = message(step, "file-" + work, peer, "buffer", attachment=packet)
    check(upload["inbound"]["name"] == NAME, upload)
    message(step, "caption-" + work, peer, "buffer", text="@codex 核验")
    sent, = step("advance", "flushed", seconds=4)["items"]
    check(sent["work"] == work and sent["comm"] == comm and sent["peer"] == peer
          and sent["uploaded"] == sent["attachments"] == 1 and SOURCE in sent["body"], sent)
    result = step("assistant", id=sent["id"], assistant={})
    check(result["next"] == "wait" and result["can_compute"] and result["steps"].count("send") == 1, result)
    return {key: result[key] for key in ("id", "handle", "thread")}


def pending(step, peer, key):
    work, comm, slot = ROUTES[peer]
    view = step("status")
    check(view["work"] == work and view["comm"] == comm and view["slot"] == slot and view["pending"] == 1
          and view["files"] and view["linked"], view)
    runtime = step("runtime-status")
    check(not runtime["stations"] and runtime["files"]["in"] == 1
          and runtime["files"]["bytes"] == len(payload(peer)), runtime)
    item, = step("assistant-status", mode="collect")["items"]
    check(item["next"] == "wait" and item["can_compute"] and not item["has_result"]
          and all(item[k] == value for k, value in key.items()), item)


def complete(step, peer, keys, store):
    other = B if peer == A else A
    work, _, slot = ROUTES[peer]
    key = keys[peer]
    pending(step, peer, key)
    notice = step("dispatch-peek", "notice")
    check(notice["request"] == key["id"] and notice["to"] == peer and notice["kind"] == "ack", notice)
    step("ack", id=notice["id"])
    digest = sha256(payload(peer)).hexdigest()
    argv = ["pc", "--站", str(slot), "run", "文件校验", SOURCE, digest]

    def invoke(binding, action):
        request = dict(argv=argv, handle=binding["handle"], thread=binding["thread"])
        return step("assistant-pc", action, id=binding["id"], pc=request)

    before = tree(store)
    refused = invoke(keys[other], "error")
    check(not {"job", "requests", "result", "sha256"}.intersection(refused) and tree(store) == before,
          "拒绝跨区请求时改动了会话")
    result = invoke(key, "completed")
    trace = result["requests"]
    check(result["id"] == key["id"] and result["work"] == work and result["slot"] == slot
          and result["task"] == "文件校验" and result["exit_code"] == 0 and result["sha256"] == digest
          and result["size"] == len(payload(peer)) and trace[:2] == ["put", "run"]
          and all(x == "wait" for x in trace[2:]), result)
    done = step("assistant", id=key["id"], assistant=dict(use_result=True))
    check(done["next"] == "completed" and done["steps"] == ["wait", "after"]
          and done["handle"] == key["handle"], done)
    step("advance", "flushed", seconds=3)
    outgoing = step("dispatch-peek", "outbox")
    text, = outgoing["parts"]
    check(outgoing["request"] == key["id"] and outgoing["to"] == peer and NAME in text
          and digest in text and sha256(payload(other)).hexdigest() not in text, outgoing)
    verify(step, outgoing, other, False)
    verify(step, outgoing, peer, True)
    step("dispatch-peek", "error")
    check(step("status")["pending"] == 0, "已确认的请求仍在排队")


def reject_plain(lab, store, target):
    before = tree(store)
    lab.count += 1
    proc = subprocess.run([lab.binary, "-offline-host-export", store, target], cwd=lab.cwd, env=lab.env,
                          stdin=subprocess.DEVNULL, capture_output=True, timeout=45)
    check(proc.returncode == 1 and not proc.stdout and "通信区目录不完整" in proc.stderr.decode("utf-8"),
          (proc.returncode, proc.stderr))
    check(tree(store) == before and not target.exists(), "拒绝普通导出时改写了原仓或留下了残缺目录")


def inspect(files, active, visible, replay=None, *, single=False):
    index = json.loads(files[INDEX])
    hashes = {k: sha256(v).hexdigest() for k, v in files.items() if k != INDEX}
    check(index["sha256"] == hashes and index["active"] == ROUTES[active][1], "主机索引与目录不一致")
    expected = [ROUTES[replay][1]] if replay else []
    check(index.get("replay_only", []) == expected and (HISTORY in files) == bool(replay), "恢复方式不符")
    state = json.loads(files[STATE])["workspaces"]
    for peer in ([A] if single else [A, B]):
        work, comm, _ = ROUTES[peer]
        zone = state[comm]
        check(zone["target"] == work and zone["link"]["paired"] and zone["xfer"]["keyed"]
              and zone["state"] == ("running" if peer == active else "stopped"), (comm, zone["state"]))
        control = f"etc/workspace-mgr/wxbridge/{comm}/"
        check(files[control + "target-home"] == f"/home/{USERS[work]}\n".encode("ascii")
              and json.loads(files[control + "contacts.json"])["contacts"] == [dict(name=peer, agent="claude")],
              "通信区的工作区或原联系人发生变化")
        check((f"study/bridges/{comm}.json" in files) == (peer != replay), "通信区索引不符")
    inputs = {k: v for k, v in files.items() if "/data/transfer/in/" in k}
    wanted = {}
    if visible:
        work, _, _ = ROUTES[visible]
        wanted[f"home/{USERS[work]}/{SOURCE}"] = payload(visible)
    check(inputs == wanted, "同名入件的目录或内容不符")


def export(lab, store, target, *, active, visible, replay=None, single=False):
    before = tree(store)
    if single:
        count = transfer(lab, "host-export", store, target)
    else:
        op = "host-backup" if replay else "host-export"
        count = lab.transfer(op, store, target, bool(replay), active=ROUTES[active][1])["files"]
    files = tree(target)
    check(len(files) == count and tree(store) == before, "导出文件数不符或原仓发生变化")
    inspect(files, active, visible, replay, single=single)
    if replay:
        check(files[HISTORY] == base64.b64decode(json.loads(before["session.json"])["snapshot"], validate=True),
              "备份未保留完整历史")


def restore(lab, store, backup, target, active):
    before = tree(backup)
    report = lab.transfer("host-import", backup, target, True, active=ROUTES[active][1])
    check(report["files"] == len(before) and tree(backup) == before, "备份被改写")
    check((store / "session.json").read_bytes() == (target / "session.json").read_bytes(), "恢复前后会话不同")


def switch_to_alpha(step):
    panel(step, "/ws04/stop", {})
    panel(step, "/ws02/start", {})


def exercise(binary, root):
    lab = Lab(binary, root)
    restored = root / "restored"
    with tempfile.TemporaryDirectory(prefix="source-", dir=root) as tmp:
        base = Path(tmp)
        store = base / "source"
        with lab.session(EMPTY, store) as step:
            first = submit(step, A)
        export(lab, store, base / "alpha-live", active=A, visible=A, single=True)
        with lab.session(EMPTY, store) as step:
            panel(step, "/ws02/stop", {})
        reject_plain(lab, store, base / "alpha-stopped")
        print("1. 甲区运行时可普通导出。停机后入件仍待处理，普通导出被拒绝。")

        with lab.session(EMPTY, store) as step:
            second = submit(step, B)
        keys = {A: first, B: second}
        check(first["id"] != second["id"], "两个通信区复用了请求编号")
        reject_plain(lab, store, base / "beta-live")
        backup = base / "first-backup"
        export(lab, store, backup, active=B, visible=B, replay=A)
        restore(lab, store, backup, restored, B)

        # A second branch changes only the active communication area.
        switched = base / "switched"
        restore(lab, store, backup, switched, B)
        with lab.session(EMPTY, switched) as step:
            switch_to_alpha(step)
            pending(step, A, first)
        reject_plain(lab, switched, base / "alpha-live-again")
        other = base / "second-backup"
        export(lab, switched, other, active=A, visible=A, replay=B)
        restore(lab, switched, other, base / "second-restored", A)
        print("2. 两区各有一件待处理。切换运行中的通信区，两次备份都保留了两份请求。")

    check(not base.exists(), "原仓和备份目录未清理")
    with lab.session(EMPTY, restored) as step:
        complete(step, B, keys, restored)
        switch_to_alpha(step)
    export(lab, restored, root / "after-beta", active=A, visible=A)
    print("3. 乙区一号站完成校验。切回甲区后，普通导出只含甲区待处理的同名文件。")
    with lab.session(EMPTY, restored) as step:
        complete(step, A, keys, restored)
    export(lab, restored, root / "after-both", active=A, visible=None)
    print("4. 甲区二号站完成校验。两份回执只由原私聊确认，重复确认均被拒绝。")
    return lab.count, lab.sessions


def run(binary):
    """Run against a prebuilt station and remove all synthetic state."""
    with tempfile.TemporaryDirectory(prefix="two-pending-") as tmp:
        return exercise(Path(binary).resolve(strict=True), Path(tmp).resolve())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--station", type=Path, help="使用已编译的本机 station 程序")
    args = parser.parse_args()
    if args.station:
        count, sessions = run(args.station)
    else:
        with tempfile.TemporaryDirectory(prefix="two-pending-build-") as tmp:
            binary = Path(tmp).resolve() / ("station.exe" if os.name == "nt" else "station")
            build(binary)
            count, sessions = run(binary)
    print(f"通过 {count} 次离线交互、{sessions} 个会话进程。临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
