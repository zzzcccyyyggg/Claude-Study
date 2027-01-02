"""Compare offline recovery of a synthetic group marker with two archived bridge methods.

No deployment package is imported. Only verified AST selections run, with
in-memory stores, a synthetic clock and recording outboxes. All station
input directories are created here, from an offline two-area fixture.
"""

import argparse
import ast
import json
import os
from pathlib import Path
import sys
import tempfile
import time
from types import MethodType, SimpleNamespace

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, INDEX, Lab, NORMAL, STATE
from turns import transfer
from wechat_comm_profiles import limits
from wechat_hint_transfer import roster
from wechat_source_compare import SOURCE, extract
from workers import GROUP, TITLE, verify


PRIMARY = "编辑"
BRIDGE = "home/ws02/.wxbridge/"
CONTROL = "etc/workspace-mgr/wxbridge/ws02/"
CONTACTS = CONTROL + "contacts.json"
PRIVATE_SLOTS = BRIDGE + "peers.json"
GROUP_SLOTS = BRIDGE + "group-slots.json"
MARKER = BRIDGE + "peers/g7/inflight.json"
SENDQ = BRIDGE + "sendq.json"
PROFILE = "etc/workspace-mgr/limits.conf"
BASE = (STATE, PROFILE, CONTACTS, CONTROL + "target-home", "study/stations/ws01.json",
        "run/workspace-compute/ws01/stations.json", "var/lib/workspace-compute/ws01/policy.json",
        "var/lib/workspace-compute/ws01/stations.json")


def packed(obj):
    return json.dumps(obj, ensure_ascii=False).encode("utf-8")


def source_rules():
    # extract checks the archive path, size and digest before selecting
    # just these methods and a constant. Never construct the real Bridge.
    rules = extract("bridge.py", "_recover_inflight _tell", "INFLIGHT_STALE", owner="Bridge")
    code = ast.parse((SOURCE / "bridge.py").read_bytes())
    bridge, = [n for n in code.body if isinstance(n, ast.ClassDef) and n.name == "Bridge"]
    init, = [n for n in bridge.body if isinstance(n, ast.FunctionDef) and n.name == "__init__"]
    assignment, = [n for n in init.body if n.lineno == 221]
    # Verify the exact primary-selection expression without running __init__.
    want = ast.parse("self.admin = next((p for p in self.peers if not p.is_group), None)").body[0]
    check(ast.dump(assignment) == ast.dump(want) and rules.INFLIGHT_STALE == 86400, "原版主控顺序或过期规则变化")
    return rules


def original(rules, contacts, marker, now):
    notes, sent = [], []

    def peer(name, group=False):
        data = {"inflight.json": marker} if group else {}
        store = SimpleNamespace(load=lambda key, default: data.get(key, default), remove=data.pop)
        outbox = SimpleNamespace(put=lambda text, kind: sent.append(dict(to=name, text=text, kind=kind)))
        return SimpleNamespace(name=name, is_group=group, store=store, outbox=outbox)

    peers = [peer(c["name"]) for c in contacts["contacts"]]
    group, = contacts["groups"]
    peers.append(peer(group["name"], group=True))
    admin = next((p for p in peers if not p.is_group), None)
    worker = SimpleNamespace(peers=peers, admin=admin, _note=notes.append, log=lambda *args: None, wall=lambda: now)
    worker._tell = MethodType(rules._tell, worker)
    rules._recover_inflight(worker)
    check(peers[-1].store.load("inflight.json", None) is None, "原版未消费中断标记")
    before = notes.copy(), sent.copy()
    rules._recover_inflight(worker)
    check((notes, sent) == before, "原版重复发送了中断提示")
    return notes, sent


def fixture(lab):
    initial, exported = lab.cwd / "initial", lab.cwd / "profile"
    with lab.session(NORMAL, initial) as step:
        roster(step, primary=PRIMARY)
    transfer(lab, "host-export", initial, exported)
    snapshot = tree(exported)
    # Only copy explicitly named synthetic host/control files. No route
    # index, generated queue, session history or user-supplied home.
    files = {key: snapshot[key] for key in BASE}
    config = json.loads(files[CONTACTS])
    check(files[PROFILE].decode() == limits("private,group")
          and [c["name"] for c in config["contacts"]] == [PRIMARY, PEER]
          and [g["name"] for g in config["groups"]] == [GROUP], "双渠道和下发名单不匹配")
    files[PRIVATE_SLOTS] = packed(dict(slots={PEER: 1, PRIMARY: 4}, next=5))
    files[GROUP_SLOTS] = packed(dict(slots={"旧群": 1, GROUP: 7}, next=8))
    return files


def import_raw(lab, name, files):
    folder, state = lab.cwd / ("raw-" + name), lab.cwd / ("state-" + name)
    folder.mkdir(mode=0o700)
    for key, data in files.items():
        dest = folder / key
        dest.parent.mkdir(mode=0o700, parents=True, exist_ok=True)
        with dest.open("xb") as stream:
            stream.write(data)
        dest.chmod(0o600)
    check(transfer(lab, "host-import", folder, state) == len(files) and tree(folder) == files,
          f"{name} 初次导入时改写了原目录或漏读文件")
    return state


def pending(step, notes, sent, *, private=2):
    route, bridge, delivery = step("status"), step("bridge-status"), step("delivery-status")
    runtime = step("runtime-status")
    check(route["work"] == "ws01" and route["comm"] == "ws02" and route["linked"]
          and route["pending"] == 0 and route["notices"] == bridge["sendq"] == len(sent)
          and not any(bridge["queued"].values()) and not runtime["stations"] and "assistant" not in runtime
          and not any(runtime.get("files", {}).get(k) for k in ("in", "workspace", "results", "bytes")),
          "恢复提示触发了任务，或出现多余的待发项")
    check(bridge["contacts"] == private and bridge["groups"] == 1 and not bridge["contacts_bad"]
          and bridge["notes"] == notes and (delivery["problems"] or []) == notes,
          "当前渠道、微信桥记录或送达问题不符")
    if not sent:
        step("dispatch-peek", "error")
        return
    expected, = sent
    note = step("dispatch-peek", "notice")
    check(note["kind"] == "restarted" and note["id"] and not note.get("request")
          and note["to"] == expected["to"] == PRIMARY and note["parts"] == [expected["text"]]
          and not {"file", "attachment", "receipt", "sender"}.intersection(note),
          "中断提示正文、种类或原主控不符")
    return note


def ordinary(lab, state, name, expected):
    exported, target = lab.cwd / ("plain-" + name), lab.cwd / ("cold-" + name)
    count = transfer(lab, "host-export", state, exported)
    files = tree(exported)
    check(count == len(files) and INDEX in files and HISTORY not in files and MARKER not in files,
          "普通导出保留了旧标记或混入历史")
    check(json.loads(files[PRIVATE_SLOTS])["slots"] == {PEER: 1, PRIMARY: 4}
          and json.loads(files[GROUP_SLOTS])["slots"] == {"旧群": 1, GROUP: 7}, "原有槽位归属变化")
    queue = json.loads(files[SENDQ])
    check(len(queue) == len(expected), "普通导出遗漏或重复排队")
    for item, source in zip(queue, expected):
        check(item.get("id") and item == dict(source, id=item["id"]) and item["kind"] == "notice",
              "原生发送队列中的收件人、种类或正文不符")
    check(transfer(lab, "host-import", exported, target) == count and tree(exported) == files,
          "冷迁移改写了普通目录")
    return target


def positive(lab, files, notes, sent):
    state = import_raw(lab, "fresh", files)
    with lab.session(NORMAL, state) as step:
        old = pending(step, notes, sent)
        verify(step, old, TITLE, False)
        verify(step, old, PEER, False)
    with lab.session(NORMAL, state) as step:
        check(pending(step, notes, sent) == old, "重开后补发或替换了原提示")

    cold = ordinary(lab, state, "waiting", sent)
    with lab.session(NORMAL, cold) as step:
        # This directory carries a queued notice, not an unconsumed marker.
        new = pending(step, [], sent)
        check(new["id"] != old["id"], "普通迁移沿用了原会话的确认编号")
        step("ack", "error", id=old["id"])
        verify(step, new, TITLE, False)
        verify(step, new, PRIMARY, True)
        pending(step, [], [])
    with lab.session(NORMAL, cold) as step:
        step("ack", "error", id=new["id"])
        pending(step, [], [])
    finished = ordinary(lab, cold, "finished", [])
    with lab.session(NORMAL, finished) as step:
        pending(step, [], [])

    # Independently revoke the original pending item by changing only
    # contact order. Both people and their slot numbers still exist.
    config = json.loads(files[CONTACTS])
    with lab.session(NORMAL, state) as step:
        step("roster", roster=dict(config, contacts=config["contacts"][::-1]))
        step("ack", "error", id=old["id"])
        pending(step, notes, [])
        step("roster", roster=config)
    with lab.session(NORMAL, state) as step:
        step("ack", "error", id=old["id"])
        pending(step, notes, [])
    check(tree(lab.cwd / "raw-fresh") == files, "重开或迁移改写了原始输入")


def exercise(binary, work):
    rules = source_rules()
    lab = Lab(binary, work)
    base = fixture(lab)
    now = int(time.time())
    for name in ("fresh", "empty-text", "expired", "group-only"):
        files = base.copy()
        config = json.loads(files[CONTACTS])
        if name == "group-only":
            config.update(private=False, contacts=[])
            files[PROFILE], files[CONTACTS] = limits("group").encode(), packed(config)
        age = rules.INFLIGHT_STALE + 60 if name == "expired" else 10
        marker = dict(t=now - age, text="" if name == "empty-text" else "核对数据")
        files[MARKER] = packed(marker)
        notes, sent = original(rules, json.loads(files[CONTACTS]), json.loads(files[MARKER]), now)
        check(notes == ([] if name == "expired" else ["restarted"])
              and len(sent) == (1 if name in ("fresh", "empty-text") else 0), "原版恢复分支变化")
        if name == "fresh":
            positive(lab, files, notes, sent)
        else:
            state = import_raw(lab, name, files)
            with lab.session(NORMAL, state) as step:
                pending(step, notes, sent, private=len(config["contacts"]))

    # These are stricter offline evidence requirements. There is no
    # original author identity to infer from a bare t/text marker.
    for name in ("no-control", "no-private-table", "shared-private", "shared-group"):
        files = base.copy()
        files[MARKER] = packed(dict(t=now - 10, text="核对数据"))
        if name == "no-control":
            del files[CONTACTS], files[CONTROL + "target-home"]
        elif name == "no-private-table":
            del files[PRIVATE_SLOTS]
        elif name == "shared-private":
            files[PRIVATE_SLOTS] = packed(dict(slots={PEER: 1, PRIMARY: 4, "旧称": 4}, next=5))
        else:
            files[GROUP_SLOTS] = packed(dict(slots={"旧群": 1, GROUP: 7, "曾用群名": 7}, next=8))
        state = import_raw(lab, name, files)
        with lab.session(NORMAL, state) as step:
            pending(step, [], [])
    print("原文四组与离线恢复一致，四组来源不足的目录均未发送。群中断只提示原主控，冷迁移换发回执，变更主控撤销旧提示。")
    return lab.count, lab.sessions


def run(binary):
    with tempfile.TemporaryDirectory(prefix="offline-group-restart-") as tmp:
        return exercise(Path(binary).resolve(strict=True), Path(tmp).resolve())


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--station", type=Path, help="使用已编译的本项目离线 station 程序")
    args = parser.parse_args()
    if args.station:
        count, sessions = run(args.station)
    else:
        with tempfile.TemporaryDirectory(prefix="offline-group-build-") as tmp:
            binary = Path(tmp).resolve() / ("station.exe" if os.name == "nt" else "station")
            build(binary)
            count, sessions = run(binary)
    print(f"通过 {count} 次离线交互、{sessions} 个会话进程。临时目录已清理。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
