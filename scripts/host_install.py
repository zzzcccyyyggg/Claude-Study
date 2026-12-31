"""Check four installation plans. Use an isolated Linux guest for optional filesystem tests."""

import argparse
import base64
import hashlib
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_host_refresh import FULL, refresh
from bootstrap import check
from bridge_files import tree
from demo import build
from host_files import A, B, EMPTY, INDEX, STATE, Lab, message, panel, start_pair


def seed(lab, store):
    with lab.session(EMPTY, store) as step:
        start_pair(step, "ws01", "ws02", A)
        panel(step, "/ws02/stop", {})
        start_pair(step, "ws03", "ws04", B)
        packet = dict(name="example.txt", data=base64.b64encode(b"sample-ws03").decode())
        message(step, "upload", B, "buffer", attachment=packet)
        message(step, "caption", B, "buffer", text="@codex 核验")
        sent, = step("advance", "flushed", seconds=4)["items"]
        check(sent["work"] == "ws03" and sent["uploaded"] == 1, sent)
        check(step("assistant", id=sent["id"], assistant={})["next"] == "wait", sent)


def update(step, phase):
    if phase == 1:
        refresh(step, "COMM=off\nCOMPUTE=off\nCOMPUTE_STATIONS=1\n", comm=2, compute_limits=2)
    elif phase == 2:
        refresh(step, FULL, comm=2, compute_limits=2)
    else:
        for work in ("ws01", "ws03"):
            result = panel(step, f"/{work}/compute/tiers", dict(tiers=["task"]))
            check(result["effective"] == ["task"], result)


def preview(lab, folder, phase, install):
    def run(*args, reject=False):
        result = subprocess.run([lab.binary, *args], cwd=lab.cwd, env=lab.env, capture_output=True,
                                stdin=subprocess.DEVNULL, timeout=45)
        if reject:
            check(result.returncode and not result.stdout, "未拒绝无效安装请求")
            return
        check(result.returncode == 0, result.stderr.decode("utf-8", "replace"))
        return result.stdout

    before = tree(folder)
    data = run("-offline-host-plan", folder)
    check(data == run("-offline-host-plan", folder) and tree(folder) == before, "预览结果不稳定")
    report = json.loads(data)
    check(report["action"] == "host-plan" and report["source_sha256"] ==
          hashlib.sha256(before[INDEX]).hexdigest(), "来源不一致")
    users = {u["name"]: u for u in report["identities"]}
    check(report["zones"] == 4 and len(users) == 10, "分区身份不匹配")
    entries = {e["path"]: e for e in report["entries"]}
    check(len(entries) == report["files"] + report["directories"] == len(report["entries"]),
          "清单路径冲突")
    check("study" not in entries and b"sample-ws03" not in data, "预览包含迁移数据")
    check(entries["etc/workspace-mgr/wxbridge"]["mode"] == "0700", "控制目录开放")
    for slot in (1, 3):
        owner = 1100 + slot
        work = f"ws{slot:02}"
        gate = users[work + "c"]
        check(gate["groups"] == [owner] and gate["uid"] == 4100 + slot, work)
        runtime = entries[f"run/workspace-compute/{work}"]
        check((runtime["uid"], runtime["gid"], runtime["mode"]) == (gate["uid"], owner, "0750"), work)
        policy = json.loads(before[f"var/lib/workspace-compute/{work}/policy.json"])
        check(policy == dict(server=[] if phase == 1 else ["task"], set=["task"] if phase in (0, 3) else []),
              policy)
    check(report["shared"] == (7 if not phase else 4), "意外的共享范围")
    if install:
        dest = folder.parent / f"image-{phase}"
        for action in ("host-install", "host-verify"):
            result = json.loads(run("-offline-" + action, folder, dest))
            check(result == dict(report, action=action), "实装与预览结果不一致")
        run("-offline-host-install", folder, dest, reject=True)
        check(tree(folder) == before, "来源被改动")
        path = dest / "home/workbeta/data"
        check((path.stat().st_uid, path.stat().st_gid) == (1103, 1103), "属主错误")
        check(b"ws03c" in (dest / "etc/group").read_bytes(), "缺少网关附加组")
        check(not (dest / "study").exists(), "迁移元数据进入了文件系统")
        state = dest / STATE
        check(state.read_bytes() == before[STATE], "分区清单被改动")
        state.write_bytes(before[STATE] + b" ")
        run("-offline-host-verify", folder, dest, reject=True)
        check(state.read_bytes() == before[STATE] + b" ", "核验修改了镜像")
        clean_dest = folder.parent / f"remove-image-{phase}"
        json.loads(run("-offline-host-install", folder, clean_dest))
        removed = json.loads(run("-offline-host-remove", folder, clean_dest))
        check(removed["action"] == "host-remove" and not clean_dest.exists(), "卸载未清理干净")
    if not phase:
        item = entries["home/workbeta/data/transfer/in/example.txt"]
        check((item["uid"], item["file_uid"], item["mode"]) == (1103, 2103, "0660"), item)
        if sys.platform != "linux":
            dest = folder.parent / "image"
            run("-offline-host-install", folder, dest, reject=True)
            check(not dest.exists(), "非 Linux 平台创建了镜像")
        # Only modify the synthetic export. A valid JSON document with a
        # changed digest must still fail before the installer emits a plan.
        (folder / STATE).write_bytes(before[STATE] + b" ")
        run("-offline-host-plan", folder, reject=True)
    return report["source_sha256"]


def exercise(binary, root, install=False):
    with tempfile.TemporaryDirectory(prefix="host-install-", dir=root) as tmp:
        local = Path(tmp)
        lab = Lab(binary, local)
        store = local / "store"
        seed(lab, store)
        digests = set()
        for phase in range(4):
            if phase:
                with lab.session(EMPTY, store) as step:
                    update(step, phase)
            folder = local / str(phase)
            lab.transfer("host-export", store, folder, False)
            digests.add(preview(lab, folder, phase, install))
        check(len(digests) == 4, "未区分四次导出")
    return dict(plans=4, zones=4, identities=10, shared=7)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--station", type=Path, help="Use an existing station executable")
    parser.add_argument("--install-in-guest", action="store_true",
                        help="Also install into disposable temporary directories in a Linux guest")
    args = parser.parse_args()
    if args.install_in_guest and (sys.platform != "linux" or os.geteuid() != 0):
        parser.error("--install-in-guest requires root in an isolated Linux guest")
    with tempfile.TemporaryDirectory(prefix="plans-") as tmp:
        root = Path(tmp).resolve()
        if args.station:
            binary = args.station.resolve(strict=True)
        else:
            binary = root / ("station.exe" if os.name == "nt" else "station")
            build(binary)
        result = exercise(binary, root, args.install_in_guest)
        if args.install_in_guest:
            result["installed"] = 4
    print(json.dumps(result))
