"""Check offline file-unit samples against archived metadata and selectors."""

import argparse
import ast
from collections import Counter
import hashlib
import json
import os
from pathlib import Path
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


def return_expr(filename, function, owner=None):
    path = SOURCE / filename
    raw = path.read_bytes()
    digest = hashlib.sha256(raw).hexdigest()
    name = path.relative_to(ROOT).as_posix()
    check(not path.is_symlink() and f"| `{name}` | {len(raw)} | `{digest}` |" in MANIFEST, name)
    parent = ast.parse(raw, filename=name)
    if owner:
        parent, = (n for n in parent.body if isinstance(n, ast.ClassDef) and n.name == owner)
    fn, = (n for n in parent.body if isinstance(n, ast.FunctionDef) and n.name == function)
    result, = (s.value for s in fn.body if isinstance(s, ast.Return))
    return result


def literal_field(node, key):
    check(isinstance(node, ast.Dict), key)
    field, = (v for k, v in zip(node.keys, node.values) if ast.literal_eval(k) == key)
    return field


def expression(value, expected):
    # Compile only an exact, reviewed return expression. Reject changes
    # including added calls. Neither original module nor function is run.
    check(ast.dump(value) == ast.dump(ast.parse(expected, mode="eval").body), expected)
    return compile(ast.Expression(value), "<archived file unit selector>", "eval")


def reference():
    cfg = selected("config.py", "SYSTEMD_DIR")
    check(cfg.SYSTEMD_DIR == "/" + UNITS, "unexpected sample layout")
    unit = literal_field(return_expr("files.py", "status"), "unit")
    present = expression(literal_field(unit, "present"),
                         'bool(ctx.files.is_regular_file(config.SYSTEMD_DIR + "/" + info["filesUnit"]))')
    ordinary = expression(return_expr("runner.py", "is_regular_file", "Files"),
                          "os.path.isfile(path) and not os.path.islink(path)")

    def project(name, sample):
        # Pure memory predicates. The archived expression has no access to
        # the real os module, file contents, live service state or users.
        def is_regular(path):
            check(path == "/" + UNITS + "/" + name, "status unit filename")
            entry = sample.get(Path(path[1:]))
            fs = SimpleNamespace(isfile=lambda _: entry is not None and entry[1] is not None,
                                 islink=lambda _: False)
            return eval(ordinary, {"__builtins__": {}, "os": SimpleNamespace(path=fs), "path": path})

        ctx = SimpleNamespace(files=SimpleNamespace(is_regular_file=is_regular))
        return eval(present, {"__builtins__": {"bool": bool}, "info": {"filesUnit": name},
                              "config": cfg, "ctx": ctx})
    return project


def compare(binary):
    root = binary.parent / "copy"
    files, record, present = files_reference(), record_reference(), reference()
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


def exercise():
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="file-unit-") as tmp:
        binary = Path(tmp).resolve() / ("workspace-ctl.exe" if os.name == "nt" else "workspace-ctl")
        subprocess.run(["go", "build", "-o", binary, "./cmd/workspace-ctl"], cwd=ROOT, env=env,
                       stdin=subprocess.DEVNULL, check=True)
        return compare(binary)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise()
    print(json.dumps(result) if args.json else
          f"文件通道单元对照通过。清单 {result['lists']} 次，单区状态 {result['statuses']} 次，查询均未改写副本。")
