"""Hold one private ZIP across slot replacement requests and two workspace restarts."""

from datetime import datetime, timedelta
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_components import admin
from assistant_filelink import collect
from assistant_folder import SECOND
from assistant_pc import pc, submit_message
from assistant_policy import compute
from assistant_tables import setup
from bootstrap import check
from chunks import station
from demo import build
from native_targets import FILES
from reattach import supervised


def request(step, slot, days, valid, label):
    pair = compute(step, "pair-file", host="station.example", slot=slot, days=days, stationDays=valid, label=label)
    check(pair["offline"] and "pairFile" not in pair and pair["slot"] == slot and pair["pairId"]
          and pair["stationDays"] == valid and pair["expires"].endswith("Z"), pair)
    return {k: pair[k] for k in ("pairId", "expires", "stationDays")}


def status(step, second, third):
    rows = admin(step, "compute", "status", "ws01")["stations"]
    one, two, three = rows
    check([r["slot"] for r in rows] == [1, 2, 3] and one["online"] and not one["waiting"]
          and two["paired"] and two["online"] and not two["expired"], rows)
    for r, expected in ((two, second), (three, third)):
        check(r.get("pending") == expected and
              r["waiting"] == (expected is not None and not expected.get("expired")), r)
    return two, three


def prepare(step):
    setup(step)
    denied = step("admin", admin=dict(argv=["compute", "pair-file", "ws02"],
                                      payload=dict(host="station.example", slot=2)))
    check(not denied["ok"] and denied["code"] == 3 and "data" not in denied, denied)
    first = request(step, 2, 7, 15, "备选电脑")
    other = request(step, 3, 1, 30, "临时机")
    _, three = status(step, first, other)
    check(not three["paired"] and not three["online"], three)
    replacement = request(step, 2, 0, 60, "设计机")
    two, _ = status(step, replacement, other)
    check(two["label"] == "设计机" and replacement["expires"] == "9999-12-31T23:59:59Z"
          and len({first["pairId"], replacement["pairId"], other["pairId"]}) == 3, two)
    for _ in range(23):
        check(not step("advance", "flushed", seconds=3600)["items"], "等待期间产生了额外回复")
    status(step, replacement, other)
    step("advance", "flushed", seconds=3600)
    stale = dict(other, expired=True)
    status(step, replacement, stale)
    return replacement, stale


def restart(step):
    row = step("restart-workspace", "restarted")
    check(row["jobs"] == row["stations"] == step.runs == 1 and not row["uploads"], row)


def handover(step, second, stale):
    status(step, second, stale)
    third = request(step, 3, 1, 30, "三号")
    check(third["pairId"] != stale["pairId"], "第三个槽位重发时仍用了旧编号")
    status(step, second, third)
    rows = [dict(slot=i, label=name, online=i != 3) for i, name in enumerate(("一号", "设计机", "三号"), 1)]
    step("stations", id="ws01", mode="multi", stations=rows)
    _, three = status(step, second, None)
    expiry = datetime.strptime(third["expires"], "%Y-%m-%dT%H:%M:%SZ") + timedelta(days=29)
    check(three["paired"] and not three["online"] and three["expires"] == expiry.strftime("%Y-%m-%dT%H:%M:%SZ"), three)
    key, paths = submit_message(step, "codex", FILES, "请用二号站打包这两份附件")
    argv = [*SECOND, "run", "ZIP打包", *paths, "--bg"]
    launch = pc(step, key, argv, "submitted")
    job = launch["job"]
    check(launch["slot"] == 2 and launch["requests"] == ["put", "put", "run"], launch)
    restart(step)
    status(step, second, None)
    for expected in (True, False):
        revoked = compute(step, "revoke-pair", slot=2)
        check(revoked["slot"] == 2 and revoked["revoked"] is expected and revoked["paired"], revoked)
    status(step, None, None)
    command = ["pc", "cancel", job]
    step("file-unlink")
    pc(step, key, command)
    step("file-link")
    done, = pc(step, key, [*SECOND, "jobs"], "jobs")["jobs"]
    check(done["id"] == job and done["state"] == "done", done)
    result = pc(step, key, command, "cancel")
    check(result["state"] == "done" and result["requests"] == ["cancel"] and result["exit_code"] == 0
          and result["slot"] == 2 and result["path"] == f"成果/packed-{job}.zip"
          and result["size"] > 0 and f'ZIP：{result["path"]}\n大小：' in result["stdout"]
          and "result" not in result and "attachment" not in result, result)
    waiting, = step("assistant-status", mode="collect")["items"]
    check(waiting["job"] == job and waiting["id"] == key["id"] and waiting["next"] == "wait-station"
          and not waiting["has_result"] and not waiting["can_compute"], waiting)
    restart(step)
    status(step, None, None)
    waited = pc(step, key, ["pc", "wait", job], "completed")
    check(waited["requests"] == ["wait", "get"] and waited["slot"] == 2 and waited["job"] == job
          and all(waited[k] == result[k] for k in ("path", "size", "stdout")), waited)
    pc(step, key, command)
    pc(step, key, ["pc", "wait", job])
    check(step.runs == 1, "重复打包")
    return key, waited, argv


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="pair-cancel-", dir=root) as tmp:
        folder = Path(tmp)
        store = folder / "state"
        with station(binary, folder, store) as step:
            second, third = prepare(step)
            count = step.count
        print("1. 二号站重发待配对记录。三号站的记录在到期前仍可用，到期后保留为已过期。")
        with supervised(binary, folder, store) as step:
            result = handover(step, second, third)
            count += step.count
        print("2. 登记三号站。二号站的旧电脑完成打包，撤销换机申请后仍在线。取消回执仅显示摘要，重启后等待命令取回一次。")
        with station(binary, folder, store) as step:
            _, last = status(step, None, None)
            check(last["paired"] and last["expires"], last)
            collect(step, result)
            count += step.count
        print("3. 冷启动后原私聊核对 ZIP 并确认。错领、代确认和重复领取均被拒绝。")
    return count, 3


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-pair-cancel-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
