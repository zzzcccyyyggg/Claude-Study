"""Compare a copied workspace files-list with the archived selectors and static file metadata."""

import argparse
import ast
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile
from types import SimpleNamespace

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from workspace_compute_status_compare import LIMITS, ROOT, SOURCE, check, selected, snapshot
from workspace_record_status_compare import SCOPE, STAMP, STATE, records, write


def metadata_fields():
    # files.status imports a live observer. Never compile that function. Read
    # only the literal info[...] and config.<constant> selectors in its return.
    tree = ast.parse((SOURCE / "files.py").read_bytes())
    status, = (fn for fn in tree.body if isinstance(fn, ast.FunctionDef) and fn.name == "status")
    result, = (stmt.value for stmt in status.body if isinstance(stmt, ast.Return))

    def fields(node):
        check(isinstance(node, ast.Dict), "expected status dictionary")
        return {ast.literal_eval(key): value for key, value in zip(node.keys, node.values)}

    values = fields(result)
    keep = {name: values[name] for name in ("address", "port", "user", "workspaceUser", "syncDir")}
    keep["unit"] = fields(values["unit"])["name"]
    return keep


def reference():
    cfg = selected("config.py", "IDS USER_NAME_RE USER_LIKE_ID_RE RESERVED_USERS RDP_PORT_BASE NOVNC_PORT_BASE "
                   "ETC_DIR RDP_DIR_NAME RDP_DIR FILES_USER_SUFFIX FILES_HOME_DIR FILES_NS_PORT FILES_DEFAULT_DIR "
                   "SSH_DIR EGRESS_USER_SUFFIX EGRESS_DIR MIHOMO_USER_SUFFIX MIHOMO_PORT_BASE IDENTITY_DIR",
                   tuple=tuple, range=range, frozenset=frozenset, re=re)
    state = selected("state.py", "valid_user derive derive_for", config=cfg)

    def static_snapshot(ctx, ws_id, rec):
        info = state.derive_for(ctx, ws_id)
        check(info["user"] == rec["user"], "inconsistent synthetic store")

        def read(expr):
            if isinstance(expr, ast.Subscript) and isinstance(expr.value, ast.Name) and expr.value.id == "info":
                return info[ast.literal_eval(expr.slice)]
            if isinstance(expr, ast.Attribute) and isinstance(expr.value, ast.Name) and expr.value.id == "config":
                return vars(cfg)[expr.attr]
            raise RuntimeError("non-static selector in files.status")

        out = {key: read(expr) for key, expr in selectors.items()}
        out["unit"] = dict(name=out["unit"])
        return out

    # selected verifies the retained file against the archive manifest before
    # the second AST pass. No original snapshot, key reader or service is run.
    files = selected("files.py", "files_list", snapshot=static_snapshot, sorted=sorted)
    selectors = metadata_fields()

    def expected(rows):
        normalized = {ws_id: dict(row, user=row.get("user", ws_id)) for ws_id, row in rows.items()}
        store = SimpleNamespace(records=lambda: normalized, get=normalized.get)
        return dict(scope=SCOPE, **files.files_list(None, SimpleNamespace(store=store)))

    return expected


def compare(binary, station=None):
    work = binary.parent
    expected = reference()
    report = dict(scope=SCOPE, queries=0, rejected=0, read_only=True)

    def query(root, rows, code=0, args=("files-list",)):
        before = snapshot(root)
        proc = subprocess.run([binary, "--offline-root", root, "--", *args], cwd=work, stdin=subprocess.DEVNULL,
                              capture_output=True, timeout=15)
        check(snapshot(root) == before, (args, "changed input"))
        check(proc.returncode == code and not proc.stderr and len(proc.stdout.splitlines()) == 1,
              (args, code, proc.returncode, proc.stdout[:128]))
        result = json.loads(proc.stdout)
        report["queries"] += 1
        if code:
            check(result["ok"] is False and result["code"] == code
                  and set(result) == {"ok", "code", "step", "message"}, (args, result))
            report["rejected"] += 1
            return
        target = dict(ok=True, data=expected(rows))
        check(json.dumps(result, sort_keys=True) == json.dumps(target, sort_keys=True), (result, target))
        return result["data"]["workspaces"]

    root = work / "samples"
    write(root, STATE, dict(version=1, workspaces={}))
    query(root, {})
    rows = records()
    rows["ws01"].update(id="ws08", nsIp="ignored", home="ignored", cidr="ignored")
    rows["ws01"]["components"]["files"] = False
    for n, state in [(8, "stopped"), (7, "failed"), (6, "destroying"), (5, "destroyed"),
                     (4, "provisioning"), (3, "allocating")]:
        rows[f"ws0{n}"] = dict(port=6767+n, state=state, createdAt=STAMP, updatedAt=STAMP)
    rows["ws07"]["failedStep"] = "环境安装"
    inventory = dict(version=1, workspaces=rows)
    write(root, STATE, inventory)
    write(root, LIMITS, b"\xff")
    listed = query(root, rows)
    report["listed"] = [row["id"] for row in listed]
    check(report["listed"] == ["ws01", "ws02", "ws03", "ws04", "ws07", "ws08"], report)
    write(root, "study/host.json", b"index")
    write(root, "study/session.bin", b"history")
    query(root, rows)
    query(root, None, 2, ("files-list", "ws01"))
    query(root, None, 2, ("files-info", "ws01"))
    write(root, STATE, b'{"version":1,"workspaces":')
    query(root, None, 6)
    write(root, STATE, inventory)
    query(root, rows)
    if not station:
        return report

    def run(args, body=b""):
        proc = subprocess.run([station, *args], cwd=work, input=body, capture_output=True, timeout=30)
        check(proc.returncode == 0 and not proc.stderr and len(proc.stdout.splitlines()) == 1,
              (args[0], proc.returncode, proc.stderr[:128]))
        return json.loads(proc.stdout)

    def transfer(action, src, dst):
        info = run(["-offline-host-" + action, src, dst])
        check(info["work"] == "ws01" and info["comm"] == "ws02" and info["routes"] == 1
              and not info["history"] and info["files"] > 0, info)
        return info["files"]

    def verify_simulation(store, listed):
        # A station simulation still has its own observations. Compare only
        # the common metadata, and ensure the richer original route survives.
        out = run(["-offline-zones-store", store], b'{"op":"admin","admin":{"argv":["files-list"]}}\n')
        check(out["ok"] and out["action"] == "admin", "station files-list")
        full = out["data"]["workspaces"]
        check(len(full) == len(listed), "station membership differs")
        for row, item in zip(full, listed):
            channel = row["files"]
            check(set(channel) == set(item["files"]) | {"ok", "keys", "hostKey"}
                  and set(channel["unit"]) == {"name", "active", "sub", "present"}, "simulation lost observations")
            common = {k: channel[k] for k in item["files"]}
            common["unit"] = dict(name=channel["unit"]["name"])
            check(dict(row, files=common) == item, "station metadata differs")

    source, store, exported, again = (work / name for name in ("source", "store", "exported", "again"))
    rows = records()
    write(source, STATE, dict(version=1, workspaces=rows))
    write(source, LIMITS, b"COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=3\n")
    control = "etc/workspace-mgr/wxbridge/ws02/"
    write(source, control + "contacts.json", dict(contacts=[dict(name=rows["ws02"]["contact"], agent="claude")]))
    write(source, control + "target-home", b"/home/lab_work\n")
    plain = snapshot(source)
    listed = query(source, rows)
    imported = transfer("import", source, store)
    check(snapshot(source) == plain, "import modified the original tree")
    count = transfer("export", store, exported)
    index = snapshot(exported)
    check(Path("study/host.json") in index and sum(raw is not None for _, raw in index.values()) == count,
          "missing indexed export")
    check(query(exported, rows) == listed, "metadata changed in export")
    reopened = transfer("import", exported, again)
    check(snapshot(exported) == index and count == reopened, "indexed export changed")
    verify_simulation(store, listed)
    verify_simulation(again, listed)
    report["roundtrip"] = dict(imported=imported, exported=count, reimported=reopened, index_unchanged=True,
                               station_lists=2)
    return report


def exercise(roundtrip=False):
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="workspace-files-list-") as tmp:
        def build(name):
            binary = Path(tmp).resolve() / (name + (".exe" if os.name == "nt" else ""))
            subprocess.run(["go", "build", "-o", binary, "./cmd/" + name], cwd=ROOT, env=env, check=True)
            return binary

        return compare(build("workspace-ctl"), build("station") if roundtrip else None)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    parser.add_argument("--roundtrip", action="store_true", help="compare an imported and reopened two-zone copy")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise(args.roundtrip)
    print(json.dumps(result) if args.json else
          f"文件通道目录对照通过，共 {result['queries']} 次调用，含 {result['rejected']} 次拒绝，副本无改写。")
