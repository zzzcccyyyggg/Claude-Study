"""Compare old and new raw imports without changing already consumed v0.1.76 markers."""

import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile
import time

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check
from bridge_files import tree
from demo import build
from host_files import Lab, NORMAL
from turns import transfer
from wechat_group_mention import (CASES, CHOICE, GROUP, MEMBER, PEER, TEXT, inspect as inspect_mention,
                                  original as original_mention, roster, rules, screens)
from wechat_group_restart import BRIDGE, CONTACTS, MARKER, fixture, original, packed, pending, source_rules


V76 = "670723b3f2aa69944fcad09e7557a2531d653c11f310b1f63d2ea9453ccadfa2"


def checkpoint(store):
    raw = base64.b64decode(json.loads((store / "session.json").read_bytes())["snapshot"], validate=True)
    check(len(raw) > 32 and hashlib.sha256(raw[32:]).digest() == raw[:32], "会话摘要不符")
    return json.loads(raw[32:])


def with_history(lab, operation, source, target):
    lab.count += 1
    proc = subprocess.run([lab.binary, "-offline-" + operation, source, target],
                          cwd=lab.cwd, env=lab.env, stdin=subprocess.DEVNULL, capture_output=True, timeout=45)
    check(proc.returncode == 0 and len(proc.stdout.splitlines()) == 1, f"{operation} 未能保留原始历史")
    data = json.loads(proc.stdout)
    check(data["action"] == operation and data["history"] is True and data["cli"] == NORMAL
          and data["comm"] == "ws02" and data["work"] == "ws01" and data["routes"] == 1, "历史类型或配属变化")


def exercise_seed(before, after, raw, kind, notes, sent):
    root = before.cwd
    folder = root / ("input-" + kind)
    folder.mkdir(mode=0o700)
    for key, body in raw.items():
        path = folder / key
        path.parent.mkdir(parents=True, exist_ok=True, mode=0o700)
        with path.open("xb") as stream:
            stream.write(body)
    for variant in ("old-empty", "old-event", "current"):
        state = root / f"{kind}-{variant}"
        current = variant == "current"
        owner = after if current else before
        check(transfer(owner, kind + "-import", folder, state) == len(raw), "输入文件数量错误")
        initial = checkpoint(state)
        tag = kind.title()
        check(initial["SeedRevision"] == 44 and not initial["Events"]
              and initial[tag].get("group_notices", False) is current, "无法区分同一修订号的新旧初次导入")
        if current:
            # An older program must not silently consume or drop the new notice.
            before.reject_type(NORMAL, state)
        if variant == "old-event":
            with before.session(NORMAL, state) as step:
                pending(step, [], [])
                step("advance", "flushed", seconds=1)
        old = checkpoint(state)
        prior = old["Events"] or []
        check(len(prior) == int(variant == "old-event"), "旧版事件数错误")
        backup, recovered = root / (state.name + "-backup"), root / (state.name + "-restored")
        with_history(owner, "host-backup", state, backup)
        original_bytes = tree(backup)
        with_history(after, "host-import", backup, recovered)
        check(tree(backup) == original_bytes and checkpoint(recovered) == old, "恢复改变原始备份或事件")
        for target in (state, recovered):
            with after.session(NORMAL, target) as step:
                if current:
                    note = pending(step, notes, sent)
                    step("ack", id=note["id"])
                else:
                    pending(step, [], [])
                    step("advance", "flushed", seconds=2)
            with after.session(NORMAL, target) as step:
                pending(step, notes if current else [], [])
            final = checkpoint(target)
            expected = ["dispatch-peek", "ack"] if current else ["advance"]
            appended = [event["Request"]["op"] for event in final["Events"][len(prior):]]
            check(final[tag] == old[tag] and final["Events"][:len(prior)] == prior
                  and appended == expected, (kind, variant, appended, "改写种子或重复恢复了旧标记"))
        check(checkpoint(state) == checkpoint(recovered), "直接重开与备份恢复分叉")
        check(tree(folder) == raw, "导入或恢复改写了原目录")


def legacy_mention(before, after, state, expected, notice):
    # The previous exporter had no way to encode an unconfirmed warning.
    # The upgraded exporter obtains its group from the original screen event.
    root = before.cwd
    before.transfer("host-export", state, root / "unsupported", False, reject=True)
    transfer(after, "host-export", state, root / "adopted")
    transfer(after, "host-import", root / "adopted", root / "new-queue")
    with after.session(NORMAL, root / "new-queue") as step:
        new = inspect_mention(step, expected)
        check(new["id"] != notice["id"], "普通迁移复用了历史确认号")
        step("ack", "error", id=notice["id"])
        step("ack", id=new["id"])
        inspect_mention(step, [])

    group = dict(name=GROUP, self="助手", members=[MEMBER, "李四"], **CHOICE)
    first = dict(name=PEER)
    for label, contacts, groups in (
        ("order", [dict(name="编辑"), first], [group]),
        ("member", [first], [dict(group, members=[MEMBER])]),
        ("drop", [first], []),
    ):
        for owner in (before, after):
            earlier = owner is before
            dest = root / (label + ("-earlier" if earlier else "-later"))
            shutil.copytree(state, dest)
            with owner.session(NORMAL, dest) as step:
                step("roster", roster=dict(contacts=contacts, groups=groups))
                if earlier:
                    check(inspect_mention(step, expected) == notice, "旧版行为与原留存不符")
                else:
                    inspect_mention(step, [])
                roster(step)
            with after.session(NORMAL, dest) as step:
                inspect_mention(step, [])
                step("ack", "error", id=notice["id"])
                step("advance", "flushed", seconds=1)
            with after.session(NORMAL, dest) as step:
                inspect_mention(step, [])
            end = checkpoint(dest)["Events"]
            check(sum(bool(e.get("MentionUpgrade")) for e in end) == 1, "升级边界未保存或重复写入")


def exercise_mention(before, after):
    old_text = "群「项目组」的提醒已不在当前画面，请联系发言人再 @ 一次。"
    previous, visible, via, _ = CASES["missed"]
    alignment, seen, sent = original_mention(rules(), previous, visible, via)
    check(sent == [dict(to=PEER, text=TEXT)], "原文群提醒不一致")
    for kind, owner, expected in (("previous", before, [dict(to=PEER, text=old_text)]),
                                   ("current", after, sent)):
        state = owner.cwd / ("mention-" + kind)
        with owner.session(NORMAL, state) as step:
            notice = screens(step, previous, visible, via, (alignment, seen, expected))
        prior = checkpoint(state)
        marked = [e for e in prior["Events"] if e.get("MentionNotice")]
        check(len(marked) == int(owner is after), "提及事件缺少新旧投影标志")
        if owner is after:
            before.reject_type(NORMAL, state)
        else:
            legacy_mention(before, after, state, expected, notice)
        backup, recovered = owner.cwd / ("mention-backup-" + kind), owner.cwd / ("mention-copy-" + kind)
        with_history(owner, "host-backup", state, backup)
        with_history(after, "host-import", backup, recovered)
        check(checkpoint(recovered) == prior, "恢复时改写提及问答")
        for target in (state, recovered):
            with after.session(NORMAL, target) as step:
                check(inspect_mention(step, expected) == notice, "重开后替换了原有提醒")
                step("ack", id=notice["id"])
                inspect_mention(step, [])
            with after.session(NORMAL, target) as step:
                inspect_mention(step, [])
            tail = checkpoint(target)["Events"]
            check(tail[:len(prior["Events"])] == prior["Events"] and tail[-1]["Request"]["op"] == "ack",
                  "旧确认记录被替换")
        check(checkpoint(state) == checkpoint(recovered), "提及确认后的两份历史不一致")
        transfer(after, "host-export", state, owner.cwd / ("finished-" + kind))


def exercise(binary, root, previous):
    if os.name != "nt":
        raise RuntimeError("旧版程序对照仅支持 Windows x64")
    data = previous.read_bytes()
    check(hashlib.sha256(data).hexdigest() == V76, "只接受本项目已核验的 v0.1.76 离线体验包 station.exe")
    with tempfile.TemporaryDirectory(prefix="upgrade-v76-", dir=root) as tmp:
        work = Path(tmp).resolve()
        old = work / "station-v76.exe"
        with old.open("xb") as stream:
            stream.write(data)
        before, after = Lab(old, work), Lab(binary, work)
        files = fixture(before)
        now = int(time.time())
        marker = dict(t=now - 10, text="核对数据")
        files[MARKER] = packed(marker)
        notes, sent = original(source_rules(), json.loads(files[CONTACTS]), marker, now)
        check(notes == ["restarted"] and len(sent) == 1, "原版没有产生唯一提示")
        bridge = {"control/contacts.json": files[CONTACTS]}
        bridge.update({".wxbridge/" + name[len(BRIDGE):]: body for name, body in files.items()
                       if name.startswith(BRIDGE)})
        exercise_seed(before, after, files, "host", notes, sent)
        exercise_seed(before, after, bridge, "bridge", notes, sent)
        exercise_mention(before, after)
        return before.count + after.count, before.sessions + after.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--v76-station", type=Path, required=True, help="本项目 v0.1.76 体验包的 station.exe")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="offline-notice-upgrade-") as tmp:
        root = Path(tmp).resolve()
        station = root / "station.exe"
        build(station)
        count, sessions = exercise(station, root, args.v76_station)
    print("主机与独立通信区保留原有记录，旧群提及提醒保持原措辞。新标记只提示一次，旧版拒绝读取新语义。")
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
