"""Check offline file-unit samples against archived metadata and selectors."""

import argparse
import ast
from collections import Counter
import hashlib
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
from workspace_compute_status_compare import MANIFEST, ROOT, SOURCE, check, selected, snapshot
from workspace_files_list_compare import reference as files_reference
from workspace_record_status_compare import SCOPE, STAMP, STATE, query, records, reference as record_reference, write


UNITS = "etc/systemd/system"


def archived_function(filename, function, owner=None):
    path = SOURCE / filename
    raw = path.read_bytes()
    digest = hashlib.sha256(raw).hexdigest()
    name = path.relative_to(ROOT).as_posix()
    check(not path.is_symlink() and f"| `{name}` | {len(raw)} | `{digest}` |" in MANIFEST, name)
    parent = ast.parse(raw, filename=name)
    if owner:
        parent, = (n for n in parent.body if isinstance(n, ast.ClassDef) and n.name == owner)
    fn, = (n for n in parent.body if isinstance(n, ast.FunctionDef) and n.name == function)
    return fn


def return_expr(filename, function, owner=None):
    fn = archived_function(filename, function, owner)
    result, = (s.value for s in fn.body if isinstance(s, ast.Return))
    return result


def literal_field(node, key):
    check(isinstance(node, ast.Dict), key)
    field, = (v for k, v in zip(node.keys, node.values) if ast.literal_eval(k) == key)
    return field


def require_expression(value, expected):
    check(ast.dump(value) == ast.dump(ast.parse(expected, mode="eval").body), expected)


def expression(value, expected):
    # Compile only an exact, reviewed return expression. Reject changes
    # including added calls. Neither original module nor function is run.
    require_expression(value, expected)
    return compile(ast.Expression(value), "<archived file unit selector>", "eval")


def sample_context():
    ordinary = expression(return_expr("runner.py", "is_regular_file", "Files"),
                          "os.path.isfile(path) and not os.path.islink(path)")

    def context(name, sample):
        # Pure memory predicates. The archived expression has no access to
        # the real os module, file contents, live service state or users.
        def is_regular(path):
            check(path == "/" + UNITS + "/" + name, "status unit filename")
            entry = sample.get(Path(path[1:]))
            fs = SimpleNamespace(isfile=lambda _: entry is not None and entry[1] is not None,
                                 islink=lambda _: False)
            return eval(ordinary, {"__builtins__": {}, "os": SimpleNamespace(path=fs), "path": path})

        return SimpleNamespace(files=SimpleNamespace(is_regular_file=is_regular))
    return context


def reference():
    cfg = selected("config.py", "SYSTEMD_DIR")
    check(cfg.SYSTEMD_DIR == "/" + UNITS, "unexpected sample layout")
    unit = literal_field(return_expr("files.py", "status"), "unit")
    present = expression(literal_field(unit, "present"),
                         'bool(ctx.files.is_regular_file(config.SYSTEMD_DIR + "/" + info["filesUnit"]))')
    context = sample_context()

    def project(name, sample):
        ctx = context(name, sample)
        return eval(present, {"__builtins__": {"bool": bool}, "info": {"filesUnit": name},
                              "config": cfg, "ctx": ctx})
    return project


def core_reference():
    cfg = selected("config.py", "IDS USER_NAME_RE USER_LIKE_ID_RE RESERVED_USERS "
                   "ETC_DIR SYSTEMD_DIR RDP_PORT_BASE NOVNC_PORT_BASE RDP_DIR_NAME RDP_DIR "
                   "FILES_USER_SUFFIX FILES_HOME_DIR SSH_DIR EGRESS_USER_SUFFIX EGRESS_DIR MIHOMO_USER_SUFFIX "
                   "MIHOMO_PORT_BASE IDENTITY_DIR", tuple=tuple, range=range, frozenset=frozenset, re=re)
    state = selected("state.py", "derive derive_for valid_user", config=cfg)
    check(cfg.SYSTEMD_DIR == "/" + UNITS, "unexpected sample layout")
    # Keep only the iteration order, name and is_regular_file selector.
    # Never run lifecycle.status, its live unit query or any other statement.
    fn = archived_function("lifecycle.py", "status")
    loop, = (s for s in fn.body if isinstance(s, ast.For))
    call, = (s.value for s in loop.body if isinstance(s, ast.Expr) and isinstance(s.value, ast.Call))
    check(isinstance(loop.target, ast.Name) and loop.target.id == "name" and len(call.args) == 1
          and not call.keywords, "unexpected lifecycle unit selector")
    require_expression(loop.iter, 'info["units"]')
    require_expression(call.func, "units.append")
    require_expression(literal_field(call.args[0], "name"), "name")
    result, = (s.value for s in fn.body if isinstance(s, ast.Return))
    require_expression(literal_field(result, "units"), "units")
    assign, = (s for s in loop.body if isinstance(s, ast.Assign) and len(s.targets) == 1
               and isinstance(s.targets[0], ast.Name) and s.targets[0].id == "path")
    path = expression(assign.value, 'config.SYSTEMD_DIR + "/" + name')
    present = expression(literal_field(call.args[0], "present"), "bool(ctx.files.is_regular_file(path))")
    context = sample_context()

    def project(ws_id, rows, sample):
        result = []
        ctx = SimpleNamespace(store=rows)
        for name in state.derive_for(ctx, ws_id)["units"]:
            filename = eval(path, {"__builtins__": {}, "name": name, "config": cfg})
            exists = eval(present, {"__builtins__": {"bool": bool}, "path": filename, "ctx": context(name, sample)})
            result.append(dict(name=name, present=exists))
        return result
    return project


def desktop_reference():
    cfg = selected("config.py", "IDS USER_NAME_RE USER_LIKE_ID_RE RESERVED_USERS RDP_PORT_BASE NOVNC_PORT_BASE "
                   "ETC_DIR RDP_DIR_NAME RDP_DIR FILES_USER_SUFFIX FILES_HOME_DIR SSH_DIR EGRESS_USER_SUFFIX "
                   "EGRESS_DIR MIHOMO_USER_SUFFIX MIHOMO_PORT_BASE IDENTITY_DIR SYSTEMD_DIR RDP_NS_PORT",
                   tuple=tuple, range=range, frozenset=frozenset, re=re)
    state = selected("state.py", "valid_user derive _components COMPONENTS _COMPONENTS_BEFORE_WXBRIDGE", config=cfg)
    # No runner, filesystem or socket API is available to the extracted code.
    # Both live observations return empty values and have no part in the comparison.
    lifecycle = selected("lifecycle.py", "_has_desktop component_on _is_simple_running _desktop_status _novnc_status",
                         config=cfg, systemctl_show=lambda runner, name: {}, _listen_strings=lambda *a, **kw: [])
    check(cfg.SYSTEMD_DIR == "/" + UNITS, "unexpected unit directory")

    context = sample_context()

    def project(ws_id, row, sample):
        info = state.derive(ws_id, row.get("user"))
        visits = []

        def regular(path):
            visits.append(path)
            return context(path.rsplit("/", 1)[1], sample).files.is_regular_file(path)

        ctx = SimpleNamespace(files=SimpleNamespace(is_regular_file=regular), runner=None)
        rec = dict(row, components=state._components(row))
        result = lifecycle._desktop_status(ctx, rec, info)
        keys = ("desktopUnit", "xrdpUnit", "rdpUnit", "novncUnit")
        wanted = [cfg.SYSTEMD_DIR + "/" + info[k] for k in keys] if result["installed"] else []
        check(visits == wanted, (ws_id, "unexpected unit selectors"))
        return dict(installed=result["installed"], on=result["on"], rdpOn=result["rdpOn"],
                    units=[dict(name=u["name"], present=u["present"]) for u in result["units"]],
                    novnc=dict(deployed=result["novnc"]["deployed"]))

    return project


def compare(binary):
    root = binary.parent / "copy"
    files, record, present = files_reference(), record_reference(), reference()
    core, desktop = core_reference(), desktop_reference()
    rows = records()
    rows["ws01"]["components"]["files"] = False
    rows["ws01"].update(id="ws08", units={"files": "ws02-files.service"})
    for i, state in [(3, "allocating"), (4, "provisioning"), (5, "destroyed"), (6, "destroying"),
                     (7, "failed"), (8, "stopped")]:
        rows[f"ws0{i}"] = dict(port=6767 + i, state=state, createdAt=STAMP, updatedAt=STAMP)
    rows["ws07"]["failedStep"] = "环境安装"
    write(root, STATE, dict(version=1, workspaces=rows))
    count = Counter()
    cases = []

    def run(case, status_ids, unavailable=()):
        before = snapshot(root)
        expected = files(rows)
        by_id = {item["id"]: item["files"] for item in expected["workspaces"]}
        check(list(by_id) == ["ws01", "ws02", "ws03", "ws04", "ws07", "ws08"], "retired records")
        for ws_id, channel in by_id.items():
            if Path(UNITS) in before and ws_id not in unavailable:
                unit = channel["unit"]
                unit["present"] = present(unit["name"], before)
                count["present" if unit["present"] else "absent"] += 1
            else:
                count["unavailable"] += 1
        args = [binary, "--offline-root", root, "--", "files-list"]
        p = subprocess.run(args, cwd=binary.parent, stdin=subprocess.DEVNULL, capture_output=True, timeout=15)
        check(p.returncode == 0 and not p.stderr and len(p.stdout.splitlines()) == 1, (case, p.returncode))
        check(json.dumps(json.loads(p.stdout), sort_keys=True) == json.dumps(dict(ok=True, data=expected), sort_keys=True),
              (case, "unexpected list"))
        check(snapshot(root) == before, (case, "list wrote to copy"))
        count["lists"] += 1
        for ws_id in status_ids:
            view = record(ws_id, rows[ws_id], {})
            if Path(UNITS) in before:
                view["units"] = core(ws_id, rows, before)
                view["desktop"] = desktop(ws_id, rows[ws_id], before)
                check([u["present"] for u in view["units"]] ==
                      [False, ws_id == "ws02" and case != "empty_sample", False], "unexpected core fixture")
            meta = by_id[ws_id]
            if "present" in meta["unit"]:
                view["files"] = {k: meta[k] for k in ("unit", "port", "syncDir")}
                count["status_with_sample"] += 1
            query(binary, root, ws_id, view)
            count["statuses"] += 1
        cases.append(case)

    run("no_sample", ["ws01", "ws02"])
    (root / UNITS).mkdir(parents=True)
    run("empty_sample", ["ws01", "ws02"])
    write(root, UNITS + "/ws01-files.service", b"\xff\x00inert")
    write(root, UNITS + "/ws02.service", b"unrelated")
    write(root, UNITS + "/ws05-files.service", b"retired")
    write(root, UNITS + "/ws06-files.service", b"retiring")
    (root / UNITS / "ws07-files.service").mkdir()
    write(root, UNITS + "/ws08-files.service", b"")
    run("mixed", ["ws01", "ws02", "ws03", "ws04", "ws07", "ws08"])
    # Withdrawal affects the communication record, never its target unit.
    rows["ws02"]["xfer"] = dict(enabled=False, keyed=False)
    rows["ws02"]["contact"] = "合成替补"
    write(root, STATE, dict(version=1, workspaces=rows))
    run("withdrawn", ["ws01", "ws02"])
    alias = root / "alias"
    os.link(root / UNITS / "ws01-files.service", alias)
    run("shared_file", ["ws01", "ws08"], unavailable={"ws01"})
    alias.unlink()
    write(root, "study/host.json", b"index sentinel")
    write(root, "study/session.bin", b"history sentinel")
    run("restored_and_indexed", ["ws01", "ws02", "ws08"])
    return dict(scope=SCOPE, queries=count["lists"] + count["statuses"], **count, cases=cases, read_only=True)


def build_and_compare(compare_fn, prefix):
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix=prefix) as tmp:
        binary = Path(tmp).resolve() / ("workspace-ctl.exe" if os.name == "nt" else "workspace-ctl")
        subprocess.run(["go", "build", "-o", binary, "./cmd/workspace-ctl"], cwd=ROOT, env=env,
                       stdin=subprocess.DEVNULL, check=True)
        return compare_fn(binary)


def exercise():
    return build_and_compare(compare, "file-unit-")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise()
    print(json.dumps(result) if args.json else
          f"文件通道单元对照通过。清单 {result['lists']} 次，单区状态 {result['statuses']} 次，查询均未改写副本。")
