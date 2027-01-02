"""Compare offline host-status communication package metadata with archived readers."""

import argparse
import hashlib
import json
from pathlib import Path
import re
import subprocess
import sys
from types import SimpleNamespace

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from workspace_compute_status_compare import MANIFEST, ROOT, check, selected, snapshot
from workspace_file_unit_compare import build_and_compare
from workspace_host_status_compare import reference as host_reference
from workspace_record_status_compare import STATE, write


class CtlError(Exception):
    def __init__(self, code, step, message):
        super().__init__(message)
        self.message = message


def reference():
    # The archive digest is checked by selected(). No imports, runner,
    # network, download, installer, account lookup or command execution.
    cfg = selected("config.py", "LIB_DIR COMM_SPEC_FILE COMM_CACHE_DIR WXBRIDGE_DIR")
    errors = selected("errors.py", "PRECONDITION STEP_FAILED")
    source = selected("commpkgs.py", "STEP _NAME_RE _SHA_RE _VER_RE _bad_spec _item spec _items _path status",
                      config=cfg, CtlError=CtlError, errors=errors, json=SimpleNamespace(loads=json.loads),
                      re=SimpleNamespace(compile=re.compile, ASCII=re.ASCII))

    def original(raw, present, bridge):
        def text(path):
            check(path == cfg.COMM_SPEC_FILE, "unexpected manifest path")
            return raw.decode("utf-8")

        def regular(path):
            check(path.startswith(cfg.COMM_CACHE_DIR + "/"), "unexpected cache directory")
            key = path[len(cfg.COMM_CACHE_DIR) + 1:]
            check(key and "/" not in key, "invalid manifest basename")
            return key in present

        def executable(path):
            check(path == cfg.WXBRIDGE_DIR + "/wxbridge", "unexpected bridge path")
            return bridge

        files = SimpleNamespace(read_text=text, is_regular_file=regular, is_executable_file=executable)
        return source.status(SimpleNamespace(files=files))

    return cfg, original


def compare(binary):
    cfg, original = reference()
    manifest = cfg.COMM_SPEC_FILE.lstrip("/")
    cache = cfg.COMM_CACHE_DIR.lstrip("/") + "/"
    bridge = cfg.WXBRIDGE_DIR.lstrip("/") + "/wxbridge"
    base = host_reference()({}, b"", 0, b"", None)
    cases, matched, problems, missing = [], 0, 0, 0

    def fixture(name):
        root = binary.parent / name
        write(root, STATE, dict(version=1, workspaces={}))
        return root

    def query(root, raw=None, present=(), *, executable=None, unknown=False):
        nonlocal matched, problems, missing
        expected = base.copy()
        if raw is not None:
            write(root, manifest, raw)
            for key in present:
                # These synthetic bytes deliberately do not match the spec.
                # The original read-only status checks file metadata only.
                write(root, cache + key, b"local sample")
            if executable is not None:
                write(root, bridge, b"observation only")
                if sys.platform == "linux":
                    (root / bridge).chmod(0o700 if executable else 0o600)
            if not unknown:
                value = original(raw, present, bool(executable))
                if executable is not None and sys.platform != "linux":
                    del value["bridgeInstalled"]
                    if not value["missing"]:
                        value["ready"] = None
                else:
                    matched += 1
                problems += int("problem" in value)
                missing += len(value["missing"])
                expected["commPackages"] = value
        before = snapshot(root)
        result = subprocess.run([binary, "--offline-root", root, "--", "host-status"], cwd=binary.parent,
                                stdin=subprocess.DEVNULL, capture_output=True, timeout=15)
        check(result.returncode == 0 and not result.stderr and len(result.stdout.splitlines()) == 1,
              (root.name, result.returncode, result.stdout[:120]))
        check(snapshot(root) == before, (root.name, "read-only query changed the copy"))
        actual = json.loads(result.stdout)
        check(json.dumps(actual, sort_keys=True) == json.dumps(dict(ok=True, data=expected), sort_keys=True),
              (root.name, actual, expected))
        cases.append(root.name)

    def item(name):
        return dict(file=name, url="https://example.invalid/" + name, sha256="a"*64)

    def spec(*wheels, version="1.2.3", app="demo.deb"):
        return json.dumps(dict(wechat=dict(item(app), version=version), wheels=[item(k) for k in wheels])).encode()

    names = ("demo.deb", "a.whl", "b.whl")
    valid = spec(*names[1:])
    old = fixture("legacy")
    write(old, "etc/workspace-mgr/comm-packages.json", valid)
    write(old, "usr/local/bin/wxbridge", b"another layout")
    query(old)
    for i, raw in enumerate((b"", b"{}", b"{", spec(), spec("a.whl", "a.whl"), spec("a.whl", version="bad"),
                             spec("a.whl", app="demo.whl"), spec("../a.whl"), spec("a.whl", app="/tmp/demo.deb"),
                             valid.replace(b"https://", b"http://"), valid.replace(b"a"*64, b"A"*64))):
        query(fixture(f"invalid-{i}"), raw)
    for mask in range(8):
        query(fixture(f"presence-{mask:03b}"), valid, [name for i, name in enumerate(names) if mask & (1<<i)])
    query(fixture("case"), spec("a.whl", "A.whl"), names)
    query(fixture("unrelated"), valid, ["demo.deb.part", "A.whl", "b.whl.sha256"])
    folder = fixture("directory")
    (folder / cache / "a.whl").mkdir(parents=True)
    query(folder, valid, ["b.whl", "demo.deb"])
    for enabled in (False, True):
        query(fixture(f"bridge-{enabled}"), valid, names, executable=enabled)
        query(fixture(f"partial-{enabled}"), valid, names[:2], executable=enabled)
    query(fixture("too-large"), valid + b" "*(1<<20), names, unknown=True)
    # Check the archived manifest verbatim. All cache entries are disposable
    # placeholders. No URL or package payload is used to carry out a query.
    path = ROOT / "recovered/original-deployment" / manifest
    check(not path.is_symlink() and path.resolve().is_relative_to(ROOT / "recovered"), "unexpected source")
    raw = path.read_bytes()
    digest = hashlib.sha256(raw).hexdigest()
    check(f"| `{path.relative_to(ROOT).as_posix()}` | {len(raw)} | `{digest}` |" in MANIFEST,
          "unexpected archived manifest bytes")
    actual = original(raw, set(), False)
    packages = actual["missing"]
    check(len(packages) == 10 and actual["wechatVersion"] == "4.1.13.26"
          and all(Path(name).name == name and ":" not in name and chr(92) not in name for name in packages),
          "unexpected original package list")
    query(fixture("archive-none"), raw)
    query(fixture("archive-wheels-only"), raw, packages[1:])
    query(fixture("archive-one-missing"), raw, packages[:5] + packages[6:])
    query(fixture("archive-no-bridge"), raw, packages)
    check(len(cases) == 32 and problems == 11 and missing == 31, (cases, problems, missing))
    return dict(queries=len(cases), original=matched, problems=problems, missing=missing,
                archived_version=actual["wechatVersion"], archived_files=len(packages), manifest_sha256=digest,
                offline_checks=len(cases)-matched, read_only=True, cases=cases)


def exercise():
    return build_and_compare(compare, "comm-packages-")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise()
    print(json.dumps(result) if args.json else
          f"通信软件清单检查通过。查询 {result['queries']} 次，原文对照 {result['original']} 次，副本未改写。")
