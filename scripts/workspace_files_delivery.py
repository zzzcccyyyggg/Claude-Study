"""Package one route's copied file-channel directory and verify its private ZIP receipt."""

import base64
import csv
import hashlib
import io
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
if __name__ == "__main__":
    sys.path.insert(0, str(Path(__file__).resolve().parent))
from assistant_multi_get import denied
from assistant_replies import evidence
from bootstrap import check
from bridge_files import tree
from demo import ROOT, build
from host_files import (A, B, EMPTY, HISTORY, INDEX, NORMAL, STATE, USERS, Lab, inventory,
                        message, panel, start_pair, status)
from reattach import supervised
from results import delivery, present


NAME = "乙区通道.csv"
HEADER = ["workspace", "workspace_user", "channel_user", "sync_dir"]
EXPECTED = [HEADER, ["ws03", "workbeta", "ws03f", "data"], ["ws04", "chatbeta", "ws04f", "data"]]


def build_ctl(folder):
    ctl = folder / ("workspace-ctl.exe" if os.name == "nt" else "workspace-ctl")
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off", GOENV="off",
               GOWORK="off", GOTELEMETRY="off", CGO_ENABLED="0", GOTOOLCHAIN="local",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    subprocess.run(["go", "build", "-o", ctl, "./cmd/workspace-ctl"], cwd=ROOT, env=env, check=True)
    return ctl


def directory(lab, ctl, folder):
    lab.count += 1
    proc = subprocess.run([ctl, "--offline-root", folder, "--", "files-list"], cwd=lab.cwd, env=lab.env,
                          stdin=subprocess.DEVNULL, capture_output=True, timeout=20)
    check(not proc.returncode and not proc.stderr and len(proc.stdout.splitlines()) == 1, "文件通道查询失败")
    result = json.loads(proc.stdout)
    check(result["ok"] and result["data"]["scope"] == "offline-record-only", result)
    rows = result["data"]["workspaces"]
    check([r["id"] for r in rows] == list(USERS), "文件通道缺失或排序错误")
    for row in rows:
        ws = row["id"]
        meta = dict(address=f"10.200.{int(ws[2:]) - 1}.2", port=2222, unit=dict(name=ws + "-files.service"),
                    user=ws + "f", workspaceUser=USERS[ws], syncDir="data")
        check(row == dict(id=ws, state="stopped" if ws == "ws02" else "running", user=USERS[ws], files=meta),
              "静态通道不符或混入现场数据")
    return proc.stdout, {r["id"]: r["files"] for r in rows}


def route_csv(channels, active, saved):
    # Pairing comes from the synthetic inventory, never from files-list.
    target = saved[active]["target"]
    check((active, target) == ("ws04", "ws03") and saved[active]["contact"] == B
          and saved[active]["link"]["paired"] and saved[active]["xfer"]["keyed"]
          and not saved["ws02"]["xfer"]["keyed"], "文件授权与活动配属不符")
    output = io.StringIO(newline="")
    writer = csv.writer(output, lineterminator="\n")
    writer.writerow(HEADER)
    for ws in (target, active):
        files = channels[ws]
        writer.writerow([ws, files["workspaceUser"], files["user"], files["syncDir"]])
    check(list(csv.reader(io.StringIO(output.getvalue()))) == EXPECTED, "乙区附件包含错误通道")
    return output.getvalue().encode("utf-8")


def migrate(lab, ctl, store, folder, fresh, *, pending=False):
    before = tree(store)
    exported = lab.transfer("host-export", store, folder, False)
    files = tree(folder)
    index = json.loads(files[INDEX])
    hashes = {name: hashlib.sha256(data).hexdigest() for name, data in files.items() if name != INDEX}
    check(tree(store) == before and len(files) == exported["files"] and HISTORY not in files
          and index["sha256"] == hashes, "普通导出或索引不完整")

    def times():
        return {p: p.stat().st_mtime_ns for p in (folder, *folder.rglob("*"))}

    stamps = times()
    raw, channels = directory(lab, ctl, folder)
    saved = json.loads(files[STATE])["workspaces"]
    data = route_csv(channels, index["active"], saved)
    if pending:
        channel = channels[saved[index["active"]]["target"]]
        path = f'home/{channel["workspaceUser"]}/{channel["syncDir"]}/transfer/in/{NAME}'
        check({k: v for k, v in files.items() if "/transfer/in/" in k} == {path: data},
              "乙区入件没有落在清单指定的工作区")
    restored = lab.transfer("host-import", folder, fresh, False)
    check(restored["files"] == len(files) and tree(folder) == files and times() == stamps,
          "查询或恢复改写了索引副本")
    return raw, data


def submit(step, data):
    inventory(step)
    live = step("runtime-status")
    check(live["work"] == "ws03" and live["comm"] == "ws04" and not live["stations"],
          "导入后配属有误或误启动了算力站")
    message(step, "cross", A, "drop", text="不属于当前通信区")
    packet = dict(name=NAME, data=base64.b64encode(data).decode("ascii"))
    posted = message(step, "directory", B, "buffer", attachment=packet)
    check(posted["inbound"]["name"] == NAME, posted)
    message(step, "caption", B, "buffer", text="@codex 请把乙区通道清单打包")
    task, = step("advance", "flushed", seconds=4)["items"]
    check(task["peer"] == B and task["work"] == "ws03" and task["comm"] == "ws04" and task["agent"] == "codex"
          and task["uploaded"] == task["attachments"] == 1 and task["body"].endswith("data/transfer/in/" + NAME), task)
    sent = step("assistant", id=task["id"], assistant={})
    check(sent["next"] == "wait" and sent["can_compute"] and sent["steps"].count("send") == 1, sent)
    return sent


def pack(step, sent):
    status(step, B, 1)
    restart = step("restart-workspace", "restarted")
    check(not any(restart[k] for k in ("stations", "jobs", "uploads")), restart)
    pending, = step("assistant-status", mode="collect")["items"]
    check(all(pending[k] == sent[k] for k in ("id", "handle", "thread"))
          and pending["can_compute"] and not pending["has_result"], "原请求没有恢复")
    notice = step("dispatch-peek", "notice")
    check(notice["to"] == B and notice["request"] == sent["id"] and notice["kind"] == "ack", notice)
    step("ack", id=notice["id"])
    command = dict(handle=sent["handle"], thread=sent["thread"], argv=["pc", "run", "ZIP打包", "data/transfer/in/" + NAME])
    # A restored request must carry the new import's origin as well as the
    # existing assistant handle. The copied channel directory grants no access.
    refused = step("assistant-pc", "error", id=sent["id"], pc=command)
    check(pending.get("origin") and not {"job", "result", "requests"}.intersection(refused)
          and not step("runtime-status")["stations"], "缺少导入来源却启动了算力站")
    job = step("assistant-pc", "completed", id=sent["id"], pc=dict(command, origin=pending["origin"]))
    trace = job["requests"]
    check(job["id"] == sent["id"] and job["work"] == "ws03" and job["slot"] == 1 and job["exit_code"] == 0
          and job["task"] == "ZIP打包" and trace[:2] == ["put", "run"] and set(trace[2:-1]) <= {"wait"}
          and trace[-1] == "get" and job["path"] == f"成果/packed-{job['job']}.zip", job)
    active, = step("runtime-status")["stations"]
    check(active["process"] and active["connected"] and active["slot"] == 1, "非预期的任务执行站")
    return job["path"].split("/")[-1], job["size"]


def claim(step, sent, name, size, data):
    item = present(step, sent)
    check(item["file"]["name"] == name and item["file"]["size"] == size and "/取 " + name in item["parts"][-1], item)
    proof = [evidence(B, part)[0] for part in item["parts"]]
    wrong = step("verify-delivery", "unconfirmed", id=item["id"], delivery=[*proof[:-1], dict(proof[-1], title=A)])
    check(wrong["index"] == len(proof) - 1 and wrong["state"]["reason"] == "wrong-chat"
          and step("dispatch-peek", "outbox") == item, "领取提示被错误会话确认")
    step("verify-delivery", "ack", id=item["id"], delivery=proof)
    panel(step, "/ws04/stop", {})
    panel(step, "/ws02/start", {})
    status(step, A, 0)
    panel(step, "/ws02/filelink", dict(on=True))
    check(step("status")["files"], "甲区没有开通自己的文件通道")
    denied(step, "other-route", A, name)
    panel(step, "/ws02/filelink", dict(on=False))
    panel(step, "/ws02/stop", {})
    panel(step, "/ws04/start", {})
    status(step, B, 0)
    reply = message(step, "claim", B, "reply", text="/取 " + name)
    check(reply["to"] == B and reply["attachment"]["name"] == name and reply["file"]["status"] == "queued",
          "成果与原收件人不符")
    raw = base64.b64decode(reply["attachment"]["data"], validate=True)
    check(len(raw) == size, "ZIP 大小发生变化")
    with zipfile.ZipFile(io.BytesIO(raw)) as archive:
        check(archive.namelist() == [NAME] and archive.getinfo(NAME).file_size == len(data), "ZIP 成员不符")
        received = archive.read(NAME)
        check(received == data and list(csv.reader(io.StringIO(received.decode()))) == EXPECTED,
              "ZIP 中的通道清单与原始两行记录不一致")
    receipt = reply["receipt"]
    check(delivery(step, receipt, A, "unconfirmed")["state"]["reason"] == "wrong-chat", "误认其他私聊的送达证明")
    check(delivery(step, receipt, B, "ack")["id"] == receipt, "乙区回执未确认")
    delivery(step, receipt, B, "error")
    check(not step("runtime-status")["stations"], "领取时再次启动了算力站")


def verify_reopen(step, raw):
    # The station adds simulated observations. Compare only the saved fields.
    original = json.loads(raw)["data"]["workspaces"]
    report = step("admin", admin=dict(argv=["files-list"]))
    rows = report["data"]["workspaces"]
    check(report["ok"] and len(rows) == len(original), "重开后工作区数量发生变化")
    for row, saved in zip(rows, original):
        fields = {key: row["files"][key] for key in saved["files"]}
        fields["unit"] = dict(name=fields["unit"]["name"])
        check(dict(row, files=fields) == saved, "重开后工作区的静态通道配置发生变化")


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="file-directory-", dir=root) as tmp:
        base = Path(tmp)
        lab, ctl = Lab(binary, base), build_ctl(base)
        old, live, running, final = (base / n for n in ("old", "live", "running", "final"))
        with lab.session(EMPTY, old) as step:
            start_pair(step, "ws01", "ws02", A)
            refused = message(step, "closed", A, "drop", attachment=dict(name="probe.csv", data="YSxiCg=="))
            check(refused["reason"] == "file-link", "文件通道未授权时接收了附件")
            panel(step, "/ws02/stop", {})
            start_pair(step, "ws03", "ws04", B)
        initial = migrate(lab, ctl, old, base / "initial", live)
        raw, data = initial
        print("1. 四套自定义用户均可查询。甲区没有文件授权，按乙区配属从索引副本生成两行 CSV。")
        with lab.session(NORMAL, live) as step:
            sent = submit(step, data)
        check(migrate(lab, ctl, live, base / "pending", running, pending=True) == initial, "待办迁移改变静态目录")
        with supervised(binary, base, running) as step:
            name, size = pack(step, sent)
            check(step.runs == 1, "重启工作区后打包次数错误")
            supervised_count = step.count
        print(f"2. 乙区私聊送入 {len(data)} 字节 CSV，迁移并重启工作区后，一号站返回 {size} 字节 ZIP。")
        with lab.session(NORMAL, running) as step:
            claim(step, sent, name, size, data)
        check(migrate(lab, ctl, running, base / "delivered", final) == initial, "交付后静态通道发生变化")
        with lab.session(NORMAL, final) as step:
            inventory(step)
            status(step, B, 0)
            verify_reopen(step, raw)
            denied(step, "repeat", B, name)
            step("dispatch-peek", "error")
            check(not step("runtime-status")["stations"], "重开后重新启动了算力站")
        print("3. 甲区开通文件通道后仍不能领取乙区成果。仅原私聊确认，重开后目录一致且不能重复领取。")
        return lab.count + supervised_count, lab.sessions + 1


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="workspace-files-delivery-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
