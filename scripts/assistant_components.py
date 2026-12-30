"""Verify component changes, ordinary directory migration and one private ZIP receipt."""

import base64
import hashlib
import io
import json
import os
from pathlib import Path
import sys
import tempfile
import zipfile

sys.dont_write_bytecode = True
from assistant_mode import COMM, FILES, HOME, pack
from assistant_multi_get import OTHER, denied, idle
from bootstrap import check, reply_notice
from bridge_files import tree
from chunks import PEER
from demo import build
from host_files import HISTORY, INDEX, STATE, Lab, NORMAL, message
from results import delivery
from turns import transfer


WORK = "ws01"
OFF = "etc/workspace-mgr/wxbridge/ws02/off"
XFER = dict(enabled=True, keyed=True)


def admin(step, *args):
    result = step("admin", admin=dict(argv=list(args)))
    check(result["ok"], result)
    return result["data"]


def reject(step, *args):
    result = step("admin", admin=dict(argv=list(args)))
    check(not result["ok"] and result["code"] == 3 and "data" not in result, result)


def switch(step, workspace, component, on):
    reply = admin(step, "set-component", workspace, component, "on" if on else "off")
    check(reply == dict(id=workspace, component=component, on=on, applied=True), reply)


def controls(step, *, files, bridge, desktop, rdp):
    work = admin(step, "status", WORK)
    comm = admin(step, "status", COMM)
    check(work["state"] == comm["state"] == "running" and work["components"]["files"] is files,
          "开关改动了工作区状态或文件通道设置")
    components, active = comm["components"], comm["lifecycle"]
    check(components["desktop"] is desktop and components["rdp"] is rdp
          and components["wxbridge"] is bridge and active["desktop"] is desktop, components)
    check(all(active[k] is (rdp and desktop) for k in ("rdp", "rdpPort", "rdpForward"))
          and active["browser"] is (active["browserDeployed"] and rdp and desktop), active)
    check(comm["target"] == WORK and comm["link"] == dict(enabled=True, paired=True)
          and comm["xfer"] == XFER, "原工作区配属或文件授权丢失")
    status = step("status")
    check(status["comm"] == COMM and status["work"] == WORK and status["linked"] and status["files"] is files,
          status)
    return status


def unavailable(step, mid, name):
    out = message(step, mid, PEER, "drop", text="/取 " + name)
    check(out["reason"] == "unavailable" and "attachment" not in out and "receipt" not in out, out)


def suspend(step):
    key, name, text = pack(step)
    offer = step("dispatch-peek", "outbox")
    check(offer["request"] == key and offer["to"] == PEER and offer["downloaded"]
          and offer["file"]["status"] == "offered" and offer["file"]["name"] == name
          and offer["file"]["reason"] == "confirmation" and "attachment" not in offer
          and text in offer["parts"][0] and offer["parts"][1].endswith("/取 " + name), offer)
    reject(step, "set-component", WORK, "wxbridge", "on")
    switch(step, COMM, "rdp", False)
    controls(step, files=True, bridge=True, desktop=True, rdp=False)
    check(step("dispatch-peek", "outbox") == offer, "关闭远程入口改变了待确认的答复")
    switch(step, WORK, "files", False)
    reject(step, "filelink", "add", COMM)
    step("ack", "error", id=offer["id"])
    step("dispatch-peek", "error")
    unavailable(step, "files-off", name)
    help_reply = message(step, "still-chatting", PEER, "reply", text="/帮助")
    check(help_reply["command"] == "help" and help_reply["to"] == PEER, help_reply)
    switch(step, COMM, "wxbridge", False)
    controls(step, files=False, bridge=False, desktop=True, rdp=False)
    tick = step("bridge-tick", tick={})
    check(tick["result"] == "off" and tick["exit_code"] == 3 and not tick["items"], tick)
    switch(step, COMM, "desktop", False)
    reject(step, "set-component", COMM, "rdp", "on")
    return offer, help_reply["text"]


def migrate(lab, store, root, offer, help_text, receipt=None):
    # The first transfer carries an unclaimed offer, the second only its receipt.
    tag = "receipt" if receipt else "offer"
    folder, target = root / (tag + "-directory"), root / (tag + "-store")
    before = tree(store)
    count = transfer(lab, "host-export", store, folder)
    files = tree(folder)
    check(tree(store) == before and count == len(files), "导出改变了原会话或遗漏文件")
    index = json.loads(files[INDEX])
    check(HISTORY not in files and not index.get("with_history") and not index.get("replay_only"),
          "普通主机目录不应携带完整事件历史")
    zones = json.loads(files[STATE])["workspaces"]
    settings = zones[COMM]["components"]
    check(zones[COMM]["xfer"] == XFER and zones[COMM]["target"] == WORK
          and not zones[WORK]["components"]["files"] and not settings["desktop"], "暂停期间的权限或开关不符")
    check(settings["rdp"] is bool(receipt) and settings["wxbridge"] is bool(receipt)
          and (OFF not in files if receipt else files.get(OFF) == b""), "桌面开关误改了远程入口或微信桥标记")
    index = json.loads(files["study/bridges/ws02.json"])
    queue = json.loads(files[HOME + "sendq.json"])
    name = offer["file"]["name"]
    outputs = [key for key in files if "/data/transfer/out/" in key]
    payload = None
    if receipt:
        claim, = index["claims"]
        check(not outputs and not queue and not index.get("outputs") and not index.get("stages")
              and claim["name"] == name and claim["peer"] == PEER and claim["id"] == receipt,
              "已领取成果被重复导出，或回执身份不符")
    else:
        *queue, help_item = queue
        check(help_item == dict(id=help_item["id"], text=help_text, to=PEER)
              and list(index["replies"]) == [help_item["id"]], "帮助文字未跟在文件提示后")
        check([r["kind"] for r in queue] == ["answer", "output"] and [r["text"] for r in queue] == offer["parts"]
              and all(r["to"] == PEER and "path" not in r for r in queue), "待发提示的顺序或联系人改变")
        meta, = index["outputs"]
        key = "home/ws01/data/transfer/out/" + name
        check(outputs == [key] and meta["once"] and meta["state"] == "offered" and meta["name"] == name
              and meta["owners"] == [PEER] and not index.get("claims"), "成果丢失或归属改变")
        payload = files[key]
        check(hashlib.sha256(payload).hexdigest() == meta["sha256"] and len(payload) == offer["file"]["size"],
              "成果摘要或长度不符")
    check(transfer(lab, "host-import", folder, target) == count and tree(folder) == files, "导入改变了源目录")
    return target, payload


def take(step, offer, archive, help_text):
    name = offer["file"]["name"]
    status = controls(step, files=False, bridge=False, desktop=False, rdp=False)
    check(status["notices"] == 3 and not status["pending"], status)
    step("dispatch-peek", "error")
    switch(step, COMM, "desktop", True)
    switch(step, WORK, "files", True)
    controls(step, files=True, bridge=False, desktop=True, rdp=False)
    step("dispatch-peek", "error")
    unavailable(step, "bridge-off", name)
    switch(step, COMM, "wxbridge", True)
    controls(step, files=True, bridge=True, desktop=True, rdp=False)
    check(step("bridge-tick", tick={})["state"] == "running", "未恢复微信桥")
    for kind, text in zip(("answer", "output"), offer["parts"], strict=True):
        row = step("dispatch-peek", "notice")
        check(row["kind"] == kind and row["to"] == PEER and row["parts"] == [text]
              and "attachment" not in row, row)
        step("ack", id=row["id"])
        step("ack", "error", id=row["id"])
    reply_notice(step, PEER, help_text, wrong=OTHER)
    idle(step)
    denied(step, "other", OTHER, name)
    got = message(step, "get", PEER, "reply", text="/取 " + name)
    check(got["to"] == PEER and got["file"]["status"] == "queued" and got["attachment"]["name"] == name
          and base64.b64decode(got["attachment"]["data"], validate=True) == archive, "实际领取的 ZIP 不符")
    with zipfile.ZipFile(io.BytesIO(archive)) as package:
        check(sorted(package.namelist()) == sorted(FILES) and all(package.read(k) == v for k, v in FILES.items()),
              "压缩包内容与原私聊附件不符")
    denied(step, "again", PEER, name)
    rid = got["receipt"]
    switch(step, COMM, "rdp", True)
    switch(step, COMM, "desktop", False)
    controls(step, files=True, bridge=True, desktop=False, rdp=True)
    unavailable(step, "desktop-off", name)
    delivery(step, rid, PEER, "error")
    switch(step, WORK, "files", False)
    return rid


def confirm(step, rid):
    controls(step, files=False, bridge=True, desktop=False, rdp=True)
    delivery(step, rid, PEER, "error")
    switch(step, COMM, "desktop", True)
    controls(step, files=False, bridge=True, desktop=True, rdp=True)
    delivery(step, rid, PEER, "error")
    switch(step, WORK, "files", True)
    controls(step, files=True, bridge=True, desktop=True, rdp=True)
    wrong = delivery(step, rid, OTHER, "unconfirmed")
    check(wrong["state"]["reason"] == "wrong-chat", wrong)
    check(delivery(step, rid, PEER, "ack")["id"] == rid, "原私聊确认失败")
    delivery(step, rid, PEER, "error")


def exercise(binary, work):
    with tempfile.TemporaryDirectory(prefix="components-", dir=work) as tmp:
        root = Path(tmp)
        store = root / "initial"
        lab = Lab(binary, root)
        with lab.session(NORMAL, store) as step:
            offer, help_text = suspend(step)
        name = offer["file"]["name"]
        with lab.session(NORMAL, store) as step:
            status = controls(step, files=False, bridge=False, desktop=False, rdp=False)
            check(status["pending"] == 1, status)
            step("dispatch-peek", "error")
            step("ack", "error", id=offer["id"])
            unavailable(step, "restart", name)
        print("1. 二号站打包后依次关闭远程桌面入口、文件通道、微信桥和桌面。冷启动保留原答复，未授权时不能领取。")
        middle, archive = migrate(lab, store, root, offer, help_text)
        with lab.session(NORMAL, middle) as step:
            rid = take(step, offer, archive, help_text)
        print("2. 第一次迁移后开回桌面、文件通道和微信桥。远程桌面入口保持关闭，原私聊正常领取并逐文件核对 ZIP。")
        final, _ = migrate(lab, middle, root, offer, help_text, rid)
        with lab.session(NORMAL, final) as step:
            confirm(step, rid)
        with lab.session(NORMAL, final) as step:
            idle(step)
            delivery(step, rid, PEER, "error")
            denied(step, "repeat", PEER, name)
            history = message(step, "journal", PEER, "reply", text="/文件")["text"]
            reply_notice(step, PEER, history)
            check(history.count("已发出") == 1 and name in history, history)
        print("3. 第二次迁移仅保留待确认回执。开回组件后由原私聊确认一次，重启未重复打包或交付。")
    return lab.count, lab.sessions


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-components-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
