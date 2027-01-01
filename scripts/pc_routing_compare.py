"""Replay archived station selection, readiness and port receipts without a real agent.

Both programs use synthetic local status messages, a fake monotonic clock
and a process model. The fixture never starts pc-agent or binds a port.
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
    def reply(**body):
        return dict(t="reply", body=body)

    def fail(code, msg):
        return dict(t="error", body=dict(code=code, msg=msg))

    def status(**overrides):
        base = dict(online=True, effective=["native"], vm_port_supported=True,
                    stream_supported=True, stream_connected=True, vm_state="running")
        return reply(**dict(base, **overrides))

    def case(group, args, *replies, **kw):
        return dict(kind="scenario", route=True, group=group, args=args, replies=list(replies), **kw)

    down, paused = status(online=False), status(paused=True)
    pending, ready = status(stream_connected=False), status()
    early = status(vm_state="off")
    unsupported = status(stream_supported=False)
    busy = fail("busy", "每秒请求过多，请稍后再试")
    refused = fail("denied", "不允许")
    single = dict(mode="single", max=3, stations=[dict(slot=1), dict(slot=2, label="乙"), dict(slot=3)])
    multi = dict(single, mode="multi")
    connect = ["vm", "connect"]
    for state in ("running", "starting", "configuring", "off", "error", "stopping", "unknown"):
        yield case("connect", connect, status(vm_state=state))
    for st in (down, paused, unsupported, status(effective=[]), refused):
        yield case("connect", connect, st)
    yield case("connect", connect, pending, launchError=True)
    for code in (0, 1, 2, 127):
        yield case("connect", connect, pending, pending, agentExit=code)
    yield case("connect", connect, pending, ready, agentExit=1)
    yield case("connect", connect, pending, pending, early, agentExit=4)
    yield case("connect", connect, pending, pending, pending, ready)
    yield case("connect", connect, pending, down)
    yield case("connect", connect, pending, refused)
    yield case("connect", connect, *([pending]*141), agentExit=4)
    yield case("connect", connect, *([pending]*140), ready)
    for mode in (single, multi):
        for replies in ((ready, ready, ready, early, ready), (ready, unsupported, down, early),
                        (ready, unsupported, down, paused),
                        (down, unsupported, ready), (ready, ready, ready, paused, pending, ready)):
            yield case("multi", connect, *replies, catalog=mode, choice=2)
        # The archived code changes SOCKET but keeps the initial NOT_ONLINE
        # label. Verify both complete stderr strings, never ignore the field.
        yield case("multi", connect, ready, unsupported, paused, down,
                   catalog=mode, choice=2, staleLabel=True)
        yield case("multi", connect, ready, ready, pending, pending, ready, pending, ready,
                   pending, pending, ready, catalog=mode, choice=2, agentExit=4)
        yield case("multi", connect, ready, ready, pending, ready, pending,
                   catalog=mode, choice=2, launchError=True)
        yield case("multi", connect, ready, ready, pending, refused, pending, refused, pending, refused,
                   catalog=mode, choice=2)
        yield case("multi", connect, down, down, pending, ready, catalog=mode, choice=2)
    yield case("multi", ["--站", "2", *connect], ready, catalog=multi)
    yield case("multi", connect, ready, catalog=multi, station="3")
    yield case("multi", ["--站", "2", *connect], catalog=single)
    yield case("multi", connect, early, catalog=single, station="1")

    listing, opened, closed = ["port"], ["port", "8080"], ["port", "8080", "--关"]
    ports, empty = reply(ports=[80, 8080]), reply(ports=[])
    for args in (["0"], ["-1"], ["0001"], ["+1"], ["65536"], ["123456"], ["１"], ["8080", "--关", "x"],
                 ["8080", "--列出"], ["--关"], ["--列出", "8080"], ["--"], ["--列出", "--关"]):
        yield case("port-args", ["port", *args])
    for args in (listing, ["port", "--列出"]):
        yield case("port-list", args, early, empty)
        yield case("port-list", args, ready, ports)
        yield case("port-list", args, status(vm_state="error"), reply(ports=list(range(1, 9))))
    for value in (None, [True], ["1234"], [0], [1, 1], [3, 2], [65536], list(range(1, 10))):
        yield case("port-list", listing, ready, reply(ports=value))
    for value in (1, 8080, 65535):
        yield case("port-change", ["port", str(value)], ready, reply(ports=[value]))
        yield case("port-change", ["port", str(value), "--关"], early, empty)
    yield case("port-change", closed, ready, ports)
    yield case("port-change", opened, ready, empty)
    yield case("port-change", opened, pending, ready, ports)
    yield case("port-change", opened, ready, busy)
    yield case("port-change", closed, ready, refused)
    yield case("port-change", opened, ready, dict(t="disconnect"))
    for st in (down, paused, status(vm_web_sharing=False), status(vm_port_supported=False),
               status(vm_web_sharing=False, vm_port_supported=False), status(effective=[])):
        yield case("port-state", listing, st)
    for extra in (dict(vm_web_sharing=None), dict(vm_web_sharing=True)):
        yield case("port-state", listing, status(**extra), empty)
    for st in (status(vm_state="error"), status(vm_state="stopping")):
        yield case("port-state", opened, st)
    for stage in ("off", "configuring", "starting"):
        yield case("port-boot", opened, status(vm_state=stage), reply(), ready, ports)
    yield case("port-boot", opened, early, busy, busy, reply(), pending, ready, ports)
    yield case("port-boot", opened, early, busy, busy, busy)
    yield case("port-boot", opened, early, refused)
    yield case("port-boot", opened, early, reply(), *([early]*25))
    yield case("port-boot", opened, early, reply(), *([early]*24), ready, ports)
    for mode in (single, multi):
        yield case("port-owner", opened, ports, catalog=mode, choice=2)
        yield case("port-owner", opened, empty, ports, catalog=mode, choice=2)
        yield case("port-owner", opened, refused, empty, ready, ports, catalog=mode, choice=2)
        yield case("port-owner", closed, ready, empty, catalog=mode, choice=2)
    yield case("port-owner", ["--站", "2", *opened], ports, catalog=multi)
    yield case("port-owner", opened, empty, ports, catalog=multi, station="2")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go")
    parser.add_argument("--qemu", action="store_true")
    parser.add_argument("--runtime")
    args = parser.parse_args()
    if args.runtime and not args.qemu:
        parser.error("--runtime requires --qemu")
    samples = list(cases())
    code = pc.source_functions(routing=True)
    expected = [pc.reference(code, case) for case in samples]
    actual = pc.go_results(samples, args.go)
    if len(actual) != len(samples):
        raise SystemExit("missing fixture results")
    failures = corrected = 0
    for idx, (want, got) in enumerate(zip(expected, actual)):
        if samples[idx].get("staleLabel"):
            prefix = "2 号算力站（乙）：本地算力站已暂停\n1 号算力站："
            suffix = "不在线（电脑没开机、没联网，或主人断开了；pc 站 看别的台）\n"
            if want["err"] != prefix + "2 号算力站（乙）" + suffix:
                raise SystemExit("archived label mismatch")
            want = dict(want, err=prefix + "1 号算力站" + suffix)
            corrected += 1
        if json.dumps(want, sort_keys=True) != json.dumps(got, sort_keys=True):
            failures += 1
            for key in sorted(want.keys() | got.keys()):
                if want.get(key) != got.get(key) and failures <= 8:
                    print(idx, samples[idx]["group"], key, repr(want.get(key))[:280], repr(got.get(key))[:280])
    if failures:
        raise SystemExit(f"{failures} routing comparisons failed")
    if corrected != 2:
        raise SystemExit("expected both single and multi label regressions")
    print(json.dumps(dict(total=len(actual), exact=len(actual)-corrected, corrected_labels=corrected, groups=Counter(x["group"] for x in samples),
                          unexpected_differences=0), sort_keys=True), flush=True)
    if args.qemu:
        pc.verify_guest(samples, actual, args)


if __name__ == "__main__":
    main()
