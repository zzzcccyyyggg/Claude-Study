"""Compare the original pc vm command with the Go CLI using recorded request bodies.

The original code has no OS socket, process launcher or real filesystem.
The Go test adapter only exchanges JSON with an in-memory station.
"""
from __future__ import annotations

import argparse
from collections import Counter
import json
from pathlib import Path
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import pc_source_compare as pc


def cases():
    def ok(**body):
        return dict(t="reply", body=body)

    def error(code, msg):
        return dict(t="error", body=dict(code=code, msg=msg))

    def status(**overrides):
        body = dict(online=True, effective=["native"], vm_files_supported=True,
                    vm_desktop_open_supported=True, vm_state="running")
        return ok(**dict(body, **overrides))

    def case(group, args, *replies):
        return dict(kind="scenario", vm=True, group=group, args=["vm", *args], replies=list(replies))

    lost = dict(t="disconnect")
    rate = error("busy", "每秒请求过多，请稍后再试")
    denied = error("denied", "该站未同意\u202e")
    put = ["放", "素材/一.txt", "work/"]
    get = ["取", "work/一.txt"]
    page = ["打开", "http://localhost:8080/文档"]
    receipt = ok(path="成果/一.txt", bytes=3)
    for args in ([], ["stop", "now"], ["放"], ["放", "素材/图.png"], ["取"], ["取", "a", "b"],
                 ["放", "--no", "素材/file", "f"], ["放", "其它/a", "work/"], ["放", "素材", "a"],
                 ["放", "成果/cOm3.dat", "a"], ["放", "项目/空.", "a"], ["放", "素材/../f", "a"],
                 ["放", "素材/a", ".pc/sync/盖掉之前/a"], ["取", ".pc/secret"], ["取", "/etc/file"],
                 ["取", "./file"], ["取", "file/"], ["取", "a//b"], ["取", "x"*256], ["取", "-x"],
                 ["取", "a\x00b"], ["取", "/home/dev/"], ["取", "汉"*86]):
        yield case("arguments", args)

    for key in ("素材", "项目", "成果", "工具箱"):
        yield case("put", ["放", key + "/文件", "工作/"], status(), ok(path="/home/dev/工作/文件", bytes=123))
    for dest in ("a", "/home/dev/a", "x"*255, "汉"*85):
        path = dest if dest.startswith("/") else "/home/dev/" + dest
        yield case("put", ["放", "素材/f.bin", dest], status(), ok(path=path, bytes=0))
    yield case("put", [*put, "--yes"], status(), ok(path="/home/dev/work/一.txt", bytes=8 << 30))
    yield case("put", ["放", "--", "素材/a", "-x"], status(), ok(path="/home/dev/-x", bytes=1024))
    yield case("put", put, status(), ok(path="/home/dev/wrong.txt", bytes=3))

    for args in (get, ["取", "/home/dev/work/一.txt"], ["取", "--", "-a"], ["取", "-"],
                 ["取", ".pc/sync/盖掉之前/a"]):
        yield case("get", args, status(), receipt)
    yield case("get", get, status(), ok(path="成果/安全.bin", bytes=1025, renamed=True))
    yield case("get", get, status(), ok(path="成果/空", bytes=0))
    yield case("get", get, status(), ok(path="成果/边界", bytes=100000000))
    yield case("get", ["取", "--yes", "work/一.txt"], status(), ok(path="成果/八", bytes=8 << 30))
    for bad in (dict(path="成果/x"), dict(bytes=1), dict(bytes=None, path="成果/x"),
                dict(bytes="3", path="成果/x"), dict(bytes=False, path="成果/x"),
                dict(bytes=-1, path="成果/x"), dict(bytes=100000001, path="成果/x"),
                dict(bytes=1, path="素材/错"), dict(bytes=1, path="成果/子/错"),
                dict(bytes=1, path="成果/NUL")):
        yield case("receipt", get, status(), ok(**bad))
    yield case("receipt", ["取", "--yes", "a"], status(), ok(path="成果/x", bytes=(8 << 30)+1))

    for overrides in (dict(online=False), dict(paused=True), dict(effective=[]),
                      dict(effective=[], server=["native"]),
                      dict(effective=[], server=["native"], set=["native"]),
                      dict(vm_files_supported=False), dict(vm_state="stopping"), dict(vm_state="error")):
        yield case("admission", get, status(**overrides))
    for state in ("off", "starting", "configuring"):
        yield case("admission", get, status(vm_state=state), ok(), receipt)
    yield case("admission", put, status(vm_state="off"), denied)
    yield case("admission", get, status(vm_state="off"), rate, ok(), receipt)
    yield case("admission", get, status(), rate, receipt)
    yield case("admission", get, status(), error("busy", "正忙"))
    yield case("admission", get, status(), denied)
    yield case("admission", get, status(), lost)
    yield case("admission", put, lost)
    yield case("stop", ["stop"], ok())
    yield case("stop", ["stop"], denied)
    yield case("stop", ["stop"], lost)

    for url in ("http://127.0.0.1", "https://localhost:65535/abc?x=1#t",
                "http://[::1]:81/#页", "http://localhost?x=1", "http://localhost:1"):
        yield case("open", ["打开", url], status(), ok())
    for url in ("http://localhost:0", "http://localhost:080", "http://localhost:65536", "https://example.invalid",
                "file:///tmp/a", "http://localhost\\x", "http://localhost/\n", "http://localhost/汉 字",
                "http://127.0.0.2", "http://127.0.0.1/" + "x"*4096):
        yield case("open", ["打开", url])
    yield case("open", ["打开"])
    yield case("open", page, status(vm_desktop_open_supported=False))
    yield case("open", page, status(vm_state="off"))
    yield case("open", page, status(), denied)
    yield case("open", page, status(), lost)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go")
    parser.add_argument("--qemu", action="store_true")
    parser.add_argument("--runtime")
    args = parser.parse_args()
    if args.runtime and not args.qemu:
        parser.error("--runtime requires --qemu")
    samples = list(cases())
    reference = pc.source_functions(vm=True)
    expected = [pc.reference(reference, case) for case in samples]
    actual = pc.go_results(samples, args.go)
    if len(expected) != len(actual):
        raise ValueError(("fixture count", len(expected), len(actual)))
    errors = [(index, samples[index]["group"], want, got)
              for index, (want, got) in enumerate(zip(expected, actual)) if want != got]
    if errors:
        for row in errors[:6]:
            print(json.dumps(row, ensure_ascii=False)[:800])
        raise SystemExit(f"{len(errors)}/{len(samples)} VM comparisons failed")
    print(json.dumps(dict(total=len(actual), groups=Counter(x["group"] for x in samples),
                          differences=0), sort_keys=True), flush=True)
    if args.qemu:
        pc.verify_guest(samples, actual, args)


if __name__ == "__main__":
    main()
