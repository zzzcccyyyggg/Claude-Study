"""Verify migration of pending disk and private file notices created in v0.1.78."""

import argparse
import hashlib
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check
from bridge_files import tree
from demo import build
from host_files import Lab, NORMAL
from upgrade_v76 import checkpoint, with_history
from wechat_paused_outputs import upgrade as upgrade_paused_outputs
from wechat_private_notices import REASONS, migrate, observe_file, original, pause, roster, sample, verify


V78 = "086773dc782466b94a4826357102b7cc9507e6f60fb89f930b56334381f281cf"


def deliver(lab, store, expected):
    with lab.session(NORMAL, store) as step:
        step("dispatch-peek", "error")
        step("mode", mode="auto", seq=2)
        for i, row in enumerate(expected):
            note = step("dispatch-peek", "notice")
            kind = "delivery-issue" if len(expected) == 3 and i == 0 else "disk-low"
            check(note["kind"] == kind and note["parts"] == [row["text"]] and note["to"] == row["to"]
                  and not any(field in note for field in ("attachment", "receipt", "file")),
                  "升级后的提示类型、收件人或原文有误")
            verify(step, note, row["to"], True)
        step("dispatch-peek", "error")
    with lab.session(NORMAL, store) as step:
        step("dispatch-peek", "error")
        check(step("delivery-status")["unsent"] == 0, "提示被重复归档")


def compare(before, after, root, reason):
    low, file, expected = original()
    source, backup, restored = [root / name for name in ("source", "backup", "restored")]
    with before.session(NORMAL, source) as step:
        roster(step)
        if reason != "disk":
            observe_file(step, reason)
            file(reason)
        pause(step)
        sample(step, low, 0, 499)
        step("dispatch-peek", "error")
    old = checkpoint(source)
    for kind in ("host", "bridge"):
        before.transfer(kind+"-export", source, root / ("old-"+kind), False, reject=True)
    with_history(before, "host-backup", source, backup)
    saved = tree(backup)
    with_history(after, "host-import", backup, restored)
    check(checkpoint(source) == old == checkpoint(restored), "恢复改写旧记录")
    check(len(expected) == (2 if reason == "disk" else 3), "待发数量不符")
    # Ordinary exports should now carry only the public notice plus the
    # metadata required to reconstruct its cause. Older programs must not
    # consume the new private binding as an unbound message.
    bridge, rows = migrate(after, source, root, "bridge", expected)
    host, _ = migrate(after, restored, root, "host", expected, rows)
    for kind in ("host", "bridge"):
        before.transfer(kind+"-import", root / kind, root / ("downgrade-"+kind), False, reject=True)
    check(checkpoint(source) == old == checkpoint(restored), "普通迁移改写源历史")
    for target in (source, restored, bridge, host):
        deliver(after, target, expected)
    check(tree(backup) == saved, "升级改写旧版完整备份")
    prior = old["Events"]
    new = checkpoint(source)
    check(new["Events"][:len(prior)] == prior and new == checkpoint(restored),
          "直接重开和还原备份分叉或旧事件被替换")


def exercise(binary, root, previous):
    if os.name != "nt":
        raise RuntimeError("旧版程序对照仅支持 Windows x64")
    data = previous.read_bytes()
    check(hashlib.sha256(data).hexdigest() == V78, "只接受本项目已核验的 v0.1.78 离线体验包 station.exe")
    with tempfile.TemporaryDirectory(prefix="upgrade-v78-", dir=root) as tmp:
        work = Path(tmp).resolve()
        old = work / "station-v78.exe"
        with old.open("xb") as stream:
            stream.write(data)
        before, after = Lab(old, work), Lab(binary, work)
        for reason in ("disk", *REASONS):
            folder = work / reason
            folder.mkdir()
            compare(before, after, folder, reason)
        extra, sessions = upgrade_paused_outputs(old, binary, work)
        check((extra, sessions) == (40, 10), "旧版暂停时钟升级的覆盖范围改变")
        check((before.count + after.count, before.sessions + after.sessions) == (559, 63),
              "旧版提醒升级的覆盖范围改变")
        return before.count + after.count + extra, before.sessions + after.sessions + sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--v78-station", type=Path, required=True, help="本项目 v0.1.78 体验包的 station.exe")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="offline-private-notice-upgrade-") as tmp:
        root = Path(tmp).resolve()
        station = root / "station.exe"
        build(station)
        count, sessions = exercise(station, root, args.v78_station)
    print("七组旧版暂停记录通过直接重开、完整还原、通信区和整机迁移，原有待发提示均只确认一次。")
    print("两组旧版暂停时钟保留已记录的结果，新扫描从第一次观察开始。")
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
