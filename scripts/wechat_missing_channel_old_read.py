"""只读核对旧版能否打开新版生成的首次配属私聊提示记录。"""

import argparse
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check
from bridge_files import tree
from demo import build
from host_files import EMPTY, Lab, message
from upgrade_v71 import history
from upgrade_v75 import V75
from upgrade_v76 import V76
from wechat_missing_channel import ANSWER, PEER, contacts, fresh, hint, route, text_only


V79 = "3a720ffdb00e0d724def063bcc7acae6c4d9023eb7b82e8a21f3a79a6fa0749a"
REJECT = "恢复记录无效或与当前版本不一致"
CASES = ("普通正文", "先关闭再答复", "提示待确认", "提示已确认", "提示已撤销")
MARKED = frozenset(CASES[2:])


def verified_reader(root, version, source, expected):
    # Only the exact archived station binary may be used, always from a
    # fresh copy. An old installation and its data are never opened in place.
    data = source.read_bytes()
    check(hashlib.sha256(data).hexdigest() == expected, f"需要已核验的 v0.1.{version} 离线 station.exe")
    copy = root / f"station-v{version}.exe"
    with copy.open("xb") as out:
        out.write(data)
    check(hashlib.sha256(copy.read_bytes()).hexdigest() == expected, "临时旧程序副本摘要不符")
    return copy


def records(store, case):
    rows = history(store / "session.json")
    check(rows and all(row["Revision"] == 44 for row in rows), "会话没有使用受测事件版本")
    flagged = [row for row in rows if "MissingChannel" in row]
    check(len(flagged) == int(case in MARKED) and
          all(row["MissingChannel"] is True and row["Request"]["op"] == "act" for row in flagged),
          "补充提示标记与实际答复不符")
    return rows


def make_cases(lab, root):
    # Generate all records with the current writer. Keep the same answer
    # when testing an explicitly closed channel and a never-enabled one.
    stores = {case: root / case for case in CASES}
    pending_body = ""
    for case in CASES[:3]:
        with lab.session(EMPTY, stores[case]) as step:
            fresh(step)
            contacts(step, "主控")
            if case == "先关闭再答复":
                step("file-unlink")
            task = message(step, "one", PEER, "forward", text="@codex 请整理资料")
            answer = "整理完成。" if case == "普通正文" else ANSWER
            step("act", "completed", id=task["id"], answer=answer)
            body = step("dispatch-peek", "outbox")
            text_only(body)
            check(body["to"] == PEER and body["request"] == task["id"]
                  and body["parts"] == ["[codex] " + answer], "正文、请求或收件人改变")
            step("ack", id=body["id"])
            if case == "提示待确认":
                pending_body = body["id"]
            route(step, int(case == "提示待确认"))
        records(stores[case], case)
    pending = stores["提示待确认"]
    prefix = records(pending, "提示待确认")
    for case in CASES[3:]:
        shutil.copytree(pending, stores[case])
        with lab.session(EMPTY, stores[case]) as step:
            if case == "提示已确认":
                notice = hint(step, PEER, pending_body)
                step("ack", id=notice["id"])
            else:
                step("file-unlink")
            route(step, 0)
            step("dispatch-peek", "error")
        check(records(stores[case], case)[:len(prefix)] == prefix, "确认或撤销改写了待确认记录")
    return stores, notice


def old_status(lab, old, version, store, case):
    # A pending dispatch-peek is durable. Send only the read-only status
    # query, even on versions expected to support this record.
    original = tree(store)
    result = subprocess.run([old, EMPTY, store], input=b'{"op":"status"}\n', cwd=lab.cwd,
                            env=lab.env, capture_output=True, timeout=30)
    check(tree(store) == original, "旧程序开关会话改变了记录")
    if version == 75 and case in MARKED:
        check(result.returncode == 1 and not result.stdout and result.stderr.decode("utf-8").splitlines() == [REJECT],
              f"v0.1.{version} 对{case}的结果不是预期的版本拒绝")
        return False
    check(result.returncode == 0 and not result.stderr and len(result.stdout.splitlines()) == 1,
          f"v0.1.{version} 不能正常打开{case}")
    status = json.loads(result.stdout)
    check(status["action"] == "status" and status["comm"] == "ws02" and status["work"] == "ws01"
          and status["linked"] and not status["files"] and not status["pending"]
          and status["notices"] == int(case == "提示待确认"), "旧程序恢复了错误的配属或队列")
    return True


def current_readback(lab, store, case, notice):
    prefix = records(store, case)
    pending = case == "提示待确认"
    with lab.session(EMPTY, store) as step:
        route(step, int(pending))
        if pending:
            check(step("dispatch-peek", "notice") == notice, "新版回读时正文、归属或确认编号改变")
            step("ack", id=notice["id"])
        step("ack", "error", id=notice["id"])
        step("dispatch-peek", "error")
    with lab.session(EMPTY, store) as step:
        route(step, 0)
        step("dispatch-peek", "error")
    after = records(store, case)
    check(after[:len(prefix)] == prefix and [row["Request"]["op"] for row in after[len(prefix):]]
          == (["dispatch-peek", "ack"] if pending else []), "回读时改写旧事件或重复排队")


def exercise(binary, work, v75_station, v76_station, v79_station):
    if os.name != "nt":
        raise RuntimeError("旧版对照仅适用已验证的 Windows x64 体验包")
    with tempfile.TemporaryDirectory(prefix="missing-channel-read-", dir=work) as raw:
        root = Path(raw).resolve()
        readers = [(v, verified_reader(root, v, path, checksum)) for v, path, checksum in (
            (75, v75_station, V75), (76, v76_station, V76), (79, v79_station, V79))]
        current = Lab(binary, root)
        stores, notice = make_cases(current, root)
        attempts = successes = 0
        for version, old in readers:
            results = []
            for case, original in stores.items():
                saved = tree(original)
                single_use = root / f"v{version}-{case}"
                shutil.copytree(original, single_use)
                check(tree(single_use) == saved, "测试副本与来源记录不一致")
                accepted = old_status(current, old, version, single_use, case)
                attempts += 1
                successes += int(accepted)
                current_readback(current, single_use, case, notice)
                check(tree(original) == saved, "测试改变了原始合成记录")
                results.append(case + ("可读" if accepted else "拒绝"))
            print(f"v0.1.{version}　" + "，".join(results))
        print(f"共 {attempts} 次旧版只读尝试，含 {attempts - successes} 次预期版本拒绝。新版均可回读，再次重开无重复提示。")
        # A rejected open does not process its status request. Do not
        # include those three probes in successful session/command counts.
        return current.count + successes, current.sessions + successes


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    parser = argparse.ArgumentParser(description=__doc__)
    for number in (75, 76, 79):
        parser.add_argument(f"--v{number}-station", type=Path, required=True,
                            help=f"本项目 v0.1.{number} Windows x64 体验包内的 station.exe")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="offline-channel-old-read-") as folder:
        root = Path(folder).resolve()
        binary = root / "station.exe"
        build(binary)
        count, sessions = exercise(binary, root, args.v75_station, args.v76_station, args.v79_station)
    print(f"已完成 {count} 次交互、{sessions} 个成功打开的会话。")
