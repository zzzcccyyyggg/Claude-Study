"""Revoke and restore an offline file link while a private request is pending."""

import base64
import io
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_components import admin
from assistant_folder import SECOND
from assistant_messages import text_turn
from assistant_multi_get import OTHER, denied
from assistant_pc import answer, pc, submit_message
from assistant_tables import setup
from bootstrap import check
from chunks import PEER, station, upload
from demo import build
from host_files import message
from native_targets import FILES
from reattach import supervised
from results import delivery


def link(step, command, *, error="", changed=False, **observation):
    request = dict(argv=["filelink", command, "ws02"], payload=dict(observe=True, **observation))
    result = step("admin", admin=request)
    if error:
        check(not result["ok"] and result["code"] == 6 and result["step"] == "文件互传通道"
              and result["message"] == error and "data" not in result and not result.get("reassert")
              and bool(result.get("changed")) == changed, result)
    else:
        check(result["ok"] and bool(result.get("reassert")) == (command in ("add", "remove")), result)
        data = result["data"]
        check(data["id"] == "ws02" and data["target"] == "ws01" and data["keyed"] == (command == "key"), data)
        if command == "add":
            check(data["enabled"] and data["rules"] == 3, data)
    return result


def state(step, enabled, keyed):
    comm = admin(step, "status", "ws02")
    check(comm["id"] == "ws02" and comm["target"] == "ws01" and comm["link"]["paired"]
          and comm["xfer"] == dict(enabled=enabled, keyed=keyed), comm)
    route = step("status")
    check(route["comm"] == "ws02" and route["work"] == "ws01" and route["linked"]
          and route["files"] is keyed and route["pending"] == 1, route)


def registration(step, present):
    files = admin(step, "files-info", "ws01")["files"]
    comments = [entry["comment"] for entry in files["keys"]]
    check(files["ok"] and comments == (["xfer-ws02"] if present else []), "工作区文件登记不符")


def blocked(step, key, command, enabled):
    state(step, enabled, False)
    pc(step, key, command)
    check(not step("runtime-status")["stations"], "文件授权不足时仍启动了算力站")


def revoke(step):
    setup(step)
    key, paths = submit_message(step, "codex", FILES, "把这两份附件打包")
    command = [*SECOND, "run", "ZIP打包", *paths]
    state(step, True, True)
    removed = link(step, "remove", fault="cleanup", changed=True, error="规则已经撤掉，但目标上的钥匙没有删干净")
    check(removed["reconciled"] == [dict(ok=True, table=True, wanted=3, added=0, removed=3)], removed)
    registration(step, True)
    blocked(step, key, command, False)
    refused = upload(step, b"not accepted\n", key="after-remove", action="drop")
    check(refused["reason"] == "file-link" and "inbound" not in refused, refused)
    body = "请核对文字通道"
    task = message(step, "text", PEER, "forward", text="@claude " + body)
    text_turn(step, task, body)
    check(task["id"] != key["id"] and "files" not in step("runtime-status"),
          "文字请求替换了原回合或暴露了已撤权的文件状态")
    return key, command


def retry(step, key, command):
    blocked(step, key, command, False)
    registration(step, True)
    failed = link(step, "add", rules=dict(missingTable=True), error="规则没有加上")
    # The existing three conversation rules survive rollback of the file rules.
    check(failed["reconciled"] == [dict(ok=False, table=False, wanted=n, added=0, removed=0)
                                    for n in (6, 3)], failed)
    blocked(step, key, command, False)
    opened = link(step, "add")
    check(opened["reconciled"] == [dict(ok=True, table=True, wanted=6, added=3, removed=0)], opened)
    blocked(step, key, command, True)
    # The rejected replacement cleared the old registration, without granting access.
    link(step, "key", fault="rejected", changed=True, error="交给通讯区的钥匙或目标不对")
    registration(step, False)
    blocked(step, key, command, True)


def resume(step, key, command):
    blocked(step, key, command, True)
    registration(step, False)
    report = step("admin", admin=dict(argv=["fw-compat"], payload=dict(linkInventory={})))
    check(report["ok"] and report["data"]["orcalink"] ==
          dict(ok=True, table=True, wanted=6, added=6, removed=0), report)
    blocked(step, key, command, True)
    link(step, "key")
    registration(step, True)
    state(step, True, True)
    files = step("runtime-status")["files"]
    check(files["in"] == len(FILES) and files["bytes"] == sum(map(len, FILES.values()))
          and not files["results"], "原附件有缺失或撤权期间出现额外入件")
    item, = step("assistant-status", mode="collect")["items"]
    check(all(item[k] == v for k, v in key.items()) and item["can_compute"]
          and item["next"] == "wait" and not item["has_result"], item)
    job = pc(step, key, command, "completed")
    trace = job["requests"]
    check(job["slot"] == 2 and job["task"] == "ZIP打包" and job["exit_code"] == 0
          and trace[:3] == ["put", "put", "run"] and trace[-1] == "get"
          and set(trace[3:-1]) <= {"wait"} and step.runs == 1, job)
    return key, job, command


def collect(step, request):
    offer = answer(step, request)
    name = f"packed-{request[1]['job']}.zip"
    check(offer["file"]["status"] == "offered" and offer["file"]["name"] == name
          and "/取 " + name in offer["parts"][-1], offer)
    denied(step, "other", OTHER, name)
    claim = message(step, "claim", PEER, "reply", text="/取 " + name)
    check(claim["to"] == PEER and claim["attachment"]["name"] == name, "领取人或文件名不符")
    raw = base64.b64decode(claim["attachment"]["data"], validate=True)
    with zipfile.ZipFile(io.BytesIO(raw)) as archive:
        check(len(raw) == offer["file"]["size"] and archive.namelist() == list(FILES)
              and all(archive.read(k) == v for k, v in FILES.items()), "ZIP 与原私聊附件不符")
    delivery(step, claim["receipt"], OTHER, "unconfirmed")
    delivery(step, claim["receipt"], PEER, "ack")
    denied(step, "duplicate", PEER, name)
    step("dispatch-peek", "error")
    live, route = step("runtime-status"), step("status")
    check(not live["stations"] and not live["assistant"]["stats"]["submissions"]
          and route["files"] and not route["pending"] and not route["notices"], "留下了未交付或重复任务")


def exercise(binary, root):
    with tempfile.TemporaryDirectory(prefix="filelink-", dir=root) as tmp:
        folder = Path(tmp)
        store = folder / "state"
        with station(binary, folder, store) as step:
            pending = revoke(step)
            count = step.count
        print("1. 撤销文件权限后即使清理失败，新附件和原文件任务都被拒绝，另一助手仍可回答文字。")
        with station(binary, folder, store) as step:
            retry(step, *pending)
            count += step.count
        print("2. 冷启动后权限仍关闭。开通时缺少规则会回滚，重新开通后首次配对失败仍不能传文件。")
        with supervised(binary, folder, store) as step:
            result = resume(step, *pending)
            count += step.count
        with station(binary, folder, store) as step:
            collect(step, result)
            count += step.count
        print("3. 补齐规则并重新配对后，二号站仅打包一次。原私聊领回 ZIP，错领、代确认和重复领取均被拒绝。")
    return count, 4


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-filelink-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
