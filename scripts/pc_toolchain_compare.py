"""Compare native toolchain receipts to the archived client using only memory fixtures.

The archived command uses only an in-memory cache. Go uses the same replies
over net.Pipe and a disposable cursor directory for restart cases. Neither
can launch an agent, reach a network, or install a tool.
"""
from __future__ import annotations

import argparse
import base64
from collections import Counter
import json
from pathlib import Path
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
import pc_source_compare as pc


PINS = ("java@17", "java@21", "node@20", "node@22", "node@24", "python@3.10",
        "python@3.11", "python@3.12", "python@3.13", "go@1.26", "go@1.27", "maven@3.9", "gradle@8")
JOB = "vm-" + "a"*26
TASK = "虚拟机工具链"


def reply(**body):
    return dict(t="reply", body=body)


def failure(code, message):
    return dict(t="error", body=dict(code=code, msg=message))


def status(**extra):
    fields = dict(online=True, effective=["native"], vm_toolchain_supported=True, vm_state="running",
                  stream_supported=True, stream_connected=True)
    return reply(**dict(fields, **extra))


def job(**extra):
    return reply(**dict(dict(id=JOB, task=TASK, state="running"), **extra))


def chunk(offset, data=b"", *, final=False, **updates):
    record = dict(offset=offset, next=offset+len(data))
    if data:
        record["data"] = base64.b64encode(data).decode()
    if final:
        record.update(done=True, exit=dict(id=JOB, code=0, durationMs=1234))
    return reply(**dict(record, **updates))


def cases():
    listing, add, remove, apt = ["list"], ["add", PINS[0]], ["rm", "java@9.1"], ["apt", "jq"]
    ready, early, pending = status(), status(vm_state="off"), status(stream_connected=False)
    busy = failure("busy", "每秒请求过多，请稍后再试")
    denied = failure("denied", "不允许")
    closed = dict(t="disconnect")
    started = job()
    end = chunk(0, "查询完成\n".encode(), final=True)

    def case(group, params, *responses, prefix=(), **kw):
        return dict(kind="scenario", route=True, tool=True, group=group,
                    args=[*prefix, "toolchain", *params], replies=list(responses), **kw)

    invalid = [
        [], ["--help"], ["LIST"], ["list", "more"], ["xx"], ["add"], ["add", "go@9"],
        ["add", "go@1.26", "jdk"], ["add", "java@17.0"], ["add", "Java@17"],
        ["rm"], ["rm", "jdk@17"], ["rm", "go@1.2.3.4"], ["rm", "go@11111"],
        ["rm", "node@.1"], ["rm", "gradle@8."], ["rm", "go@９"], ["rm", "java@9", "x"],
        ["apt"], ["apt", "a"], ["apt", "Apt"], ["apt", "a"*129], ["apt", "包名"],
        ["apt", "a/b"], ["apt", "jq", "jq"], ["apt", "x=y"], ["apt", "--组"],
        ["apt", "--组", "无"], ["apt", "--组", "浏览器", "jq"], ["apt", "-jq"],
        ["apt", *[f"pkg{i}" for i in range(33)]],
    ]
    for args in invalid:
        yield case("arguments", args)
    for item in PINS:
        yield case("pins", ["add", item], ready, started, end)
    for op in (listing, remove, ["rm", "node@18.0.0"], ["rm", "gradle@1234.1234.1234"], ["rm", "python@2.7"],
               ["rm", "maven@1"], ["rm", "go@1.20.7"], apt, ["apt", "--组", "基础"], ["apt", "--组", "浏览器"],
               ["apt", "c++", "a2", "a-b", "d.e"], ["apt", "x"*128], ["apt", *[f"pkg{i}" for i in range(32)]]):
        yield case("requests", op, ready, started, end)
    for st in (status(online=False), status(paused=True), status(effective=[]), status(vm_toolchain_supported=False),
               status(vm_state="error"), status(vm_state="stopping"), status(vm_state="unknown"), denied, busy):
        yield case("admission", listing, st)
    for st in (status(stream_supported=False), pending):
        for op in (listing, remove):
            yield case("admission", op, st, started, end)
    for op in (add, apt):
        yield case("admission", op, pending, ready, started, end)
    for op in (listing, add, remove, apt):
        needs_stream = op in (add, apt)
        suffix = [ready, started, end] if needs_stream else [started, end]
        for phase in ("off", "configuring", "starting"):
            yield case("boot", op, status(vm_state=phase), reply(), *suffix)
        yield case("boot", op, early, busy, busy, reply(), *suffix)
        yield case("boot", op, early, busy, busy, busy)
        yield case("boot", op, early, denied)
    yield case("boot", add, early, reply(), *([early]*25))
    yield case("boot", apt, early, reply(), *([early]*24), ready, started, end)
    yield case("boot", add, early, reply(), early, pending, ready, started, end)
    yield case("boot", apt, early, reply(), status(paused=True))
    inventory = dict(mode="multi", max=3, stations=[dict(slot=1), dict(slot=2, label="甲"), dict(slot=3)])
    yield case("station", listing, ready, started, end, prefix=["--站", "3"], catalog=inventory, choice=2)
    yield case("station", apt, ready, started, end, prefix=["--站", "2"], catalog=inventory, station="3")
    yield case("station", add, ready, started, end, catalog=inventory, station="2")
    yield case("station", remove, ready, started, end, catalog=inventory, choice=3)
    yield case("station", listing, status(online=False), catalog=inventory, choice=2)
    yield case("station", add, prefix=["--站", "3"], catalog=dict(inventory, mode="single"))
    for bad in (busy, closed, denied, reply(), job(id="not-vm"), job(id="bad/id"),
                job(task="自检"), job(state="unknown"), job(id=""), job(id=1), job(state=1)):
        yield case("submission", listing, ready, bad)
    for st in ("queued", "running", "cancelling", "done", "failed", "cancelled"):
        yield case("submission", listing, ready, job(state=st, step="清单", message="检查中"), end)
    for extra in ({}, dict(code=1), dict(code=-1), dict(code=255), dict(timedOut=True),
                  dict(cancelled=True), dict(code=2, cancelled=True, timedOut=True),
                  dict(durationMs=0), dict(durationMs=1235), dict(durationMs=81500)):
        body = dict(dict(id=JOB, code=0, durationMs=42), **extra)
        yield case("exit", listing, ready, started, chunk(0, b"ok\n", final=True, exit=body))
    for extra in (dict(id="vm-other"), dict(code=-2), dict(code=256), dict(code=True), dict(code=None),
                  dict(code=0.5), dict(durationMs=-1), dict(durationMs=False), dict(durationMs="0"),
                  dict(timedOut=0), dict(cancelled="false")):
        body = dict(dict(id=JOB, code=0, durationMs=1), **extra)
        yield case("invalid-exit", listing, ready, started, chunk(0, final=True, exit=body))
    for receipt in (None, [], {}, dict(code=0, durationMs=1), dict(id=JOB, code=0), dict(id=JOB, durationMs=1)):
        yield case("invalid-exit", listing, ready, started, chunk(0, final=True, exit=receipt))
    yield case("invalid-exit", listing, ready, started, reply(offset=0, next=0, done=True))
    raw = "中文、🙂\n".encode()
    for split in range(1, len(raw)):
        yield case("output", listing, ready, started, chunk(0, raw[:split]), chunk(split, raw[split:], final=True))
    for data in (b"", b"\xff\x00\n\tok", b"\xf0\x9f", b"\x80\x80x", "好\u202eB\r\n".encode()):
        yield case("output", listing, ready, started, chunk(0, data, final=True))
    yield case("output", listing, ready, started, chunk(0, raw[:2]), chunk(8, b"X", final=True))
    yield case("output", listing, ready, started, chunk(0, b"X", next=5), chunk(5, b"Y", final=True))
    yield case("output", listing, ready, started, chunk(0), chunk(0), end)
    for bad in (reply(), reply(next=1), reply(offset=0), chunk(-1), chunk(2, next=1),
                chunk(0, next=262145), chunk(0, done=1), chunk(0, next=-1),
                reply(offset=0, next=0, data=1), reply(offset=0, next=0, data="!"),
                reply(offset=0, next=1, data="YWI=")):
        yield case("invalid-output", listing, ready, started, bad)
    yield case("invalid-output", listing, ready, started, chunk(0, b"X"), chunk(0))
    for changes in (None, {}, dict(paths=[]), dict(paths=[], incomplete=True),
                    dict(paths=["a/hello.txt", "b/文档.md"], incomplete=True),
                    dict(paths=["a/<html>&", "b/a\\b", "z/操作.txt"]),
                    dict(paths=["a/"+chr(0x202e)+"x", "quote/quoted \"value\""]),
                    dict(paths=["../x"]), dict(paths=["a//b"]), dict(paths=[".codex/session"]),
                    dict(paths=["aa", "aa"]), dict(paths=["b", "a"]), dict(paths=[2]), dict(paths="abc"),
                    dict(paths=["p"*256]), dict(incomplete=1), dict(paths=[f"x{i:03}" for i in range(129)])):
        receipt = dict(id=JOB, code=0, durationMs=28, trackedChanges=changes)
        yield case("changes", listing, ready, started, chunk(0, final=True, exit=receipt))
    for data in (b"\xe2\x80X", b"\xe2\x82\x0a", b"\xed\xa0\x80", b"\xf0\x9f\x8dX",
                 b"\xf4\x90\x80\x80", b"\xe0\x80\x80", b"\xf0\x80\x80\x80", b"A\x00\x1b\r\n\t"):
        yield case("output", listing, ready, started, chunk(0, data[:1]), chunk(1, data[1:], final=True))
    yield case("output", listing, ready, started, chunk(0, b"start", next=6),
               chunk(10, raw[:2]), chunk(12, raw[2:], final=True))
    yield case("output", listing, ready, started, chunk(0, b"\xe4"), chunk(2, b"\xb8\xad", final=True))
    for rows in ((busy, busy, end), (busy, busy, busy), (denied,), (closed,),
                 (failure("busy", "其他繁忙"),), (chunk(0, b"foo"), busy, chunk(3, b"bar", final=True))):
        yield case("read", listing, ready, started, *rows)


    # Exercise the exact native_wait code. The reference holds the cursor in
    # memory and the Go fixture passes it between commands as a private file.
    def again(initial, *responses):
        return dict(kind="scenario", route=True, tool=True, group="resume", resume=JOB,
                    initialOffset=initial, args=["wait", JOB], replies=list(responses))

    for data in (b"", b"A\xe4\xb8", b"\xf0\x9f\x92", b"A\n\xe6", b"A\x1b\r", "前缀".encode()):
        yield case("interrupt", listing, ready, started, chunk(0, data), closed, resume=JOB)
    yield case("interrupt", listing, ready, started, denied, resume=JOB)
    yield case("interrupt", listing, ready, started, chunk(0, b"A\xe4", final=True, exit={}), resume=JOB)
    yield case("interrupt", listing, ready, started, chunk(0, b"A\xe4"), chunk(2), closed, resume=JOB)
    yield again(0, chunk(0, b"x", final=True))
    yield again(1, chunk(1, "中".encode(), final=True))
    yield again(1, chunk(1, b"\xe4\xb8"), chunk(8, b"B\xe6"), closed)
    yield again(1, chunk(1, b"C\xe6", next=8), denied)
    yield again(2, chunk(2, b"Z\xe4", final=True, exit={}))
    yield again(2, chunk(2, b"\xf0\x9f\x92"), chunk(5), closed)
    yield again(4, chunk(4, final=True))
    yield again(4, chunk(3, b"X", final=True))
    yield again(4, reply(offset=4, next=5, data="!", done=True))
    yield again(4, chunk(4, b"X", final=True, next=7))
    yield again(4, busy, chunk(4, b"ok", final=True))
    yield again(4, busy, busy, busy)
    yield again(2**63-1, chunk(2**63-1, final=True))
    for flags in (dict(cancelled=True), dict(timedOut=True), dict(code=7), dict(code=-1)):
        terminal = dict(id=JOB, code=0, durationMs=987)
        terminal.update(flags)
        yield again(7, chunk(7, b"done", final=True, exit=terminal))


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go")
    parser.add_argument("--qemu", action="store_true")
    parser.add_argument("--runtime")
    args = parser.parse_args()
    if args.runtime and not args.qemu:
        parser.error("--runtime requires --qemu")
    samples = list(cases())
    code = pc.source_functions(toolchain=True)
    expected = [pc.reference(code, case) for case in samples]
    actual = pc.go_results(samples, args.go)
    if len(actual) != len(samples):
        raise SystemExit("missing toolchain fixture results")
    failed = 0
    for i, (want, got) in enumerate(zip(expected, actual)):
        if json.dumps(want, sort_keys=True) == json.dumps(got, sort_keys=True):
            continue
        failed += 1
        for key in sorted(want.keys() | got.keys()):
            if want.get(key) != got.get(key) and failed <= 10:
                print(i, samples[i]["group"], key, repr(want.get(key))[:330], repr(got.get(key))[:330])
    if failed:
        raise SystemExit(f"{failed} toolchain comparisons failed")
    print(json.dumps(dict(total=len(actual), groups=Counter(x["group"] for x in samples),
                          differences=0), sort_keys=True), flush=True)
    if args.qemu:
        pc.verify_guest(samples, actual, args)


if __name__ == "__main__":
    main()
