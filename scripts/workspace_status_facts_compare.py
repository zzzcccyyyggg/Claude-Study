"""Compare workspace status identity.facts with the isolated archive functions."""

import argparse
import json
import os
from pathlib import Path
import re
import sys
from types import SimpleNamespace

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from workspace_compute_status_compare import check, selected
from workspace_file_unit_compare import build_and_compare
from workspace_record_status_compare import SCOPE, STATE, query, records, reference as record_reference, write

HOST = "proc/sys/kernel/hostname"
KERNEL = "proc/sys/kernel/osrelease"
OS = "etc/os-release"
ZONE = "etc/timezone"
CPU = "proc/cpuinfo"
MEM = "proc/meminfo"
NAMES = {HOST, KERNEL, OS, ZONE, CPU, MEM}
LIMIT = 1 << 20


def reference():
    # Never invoke identity.status, machine-ID readers, the real runner or
    # cpu_count. The archived facts function sees six in-memory names only.
    cfg = selected("config.py", "OS_RELEASE")
    facts = selected("identity.py", "_clean_line _os_name _cpu_model _mem_total_mb facts",
                     config=cfg, ord=ord, re=SimpleNamespace(match=re.match)).facts

    def project(samples, cores):
        calls = []

        def read(path):
            check(path.startswith("/") and path[1:] in NAMES, "unexpected sample path")
            calls.append(path[1:])
            raw = samples.get(path[1:])
            return None if raw is None else raw[:LIMIT].decode("utf-8", errors="replace")

        # cores is explicitly supplied by each synthetic case. The original
        # obtains an OS count. No real processor inventory is inspected.
        view = facts(SimpleNamespace(files=SimpleNamespace(read_text=read, cpu_count=lambda: cores)))
        check(sorted(calls) == sorted(NAMES), "sample set changed")
        return {"facts": view}

    return project


def compare(binary):
    project, record = reference(), record_reference()
    paired, compatibility, protected = [], [], []

    def run(case, samples, *, cores=0, ws_id="ws01", state=None, shared=None, indexed=False):
        root = binary.parent / case
        rows = records()
        if ws_id == "ws03":
            rows[ws_id] = dict(rows["ws01"], user="lab_extra", port=6770)
        if state:
            rows[ws_id]["state"] = state
            if state == "failed":
                rows[ws_id]["failedStep"] = "环境安装"
        write(root, STATE, dict(version=1, workspaces=rows))
        if indexed:
            write(root, "study/host.json", b"index sentinel")
            write(root, "study/session.bin", b"history sentinel")
        for name, body in samples.items():
            write(root, name, body)
        visible = {k: v for k, v in samples.items() if k in NAMES}
        if shared:
            alias = binary.parent / (case + "-alias")
            os.link(root / shared, alias)
            visible.pop(shared)
            protected.append(case)
        elif visible:
            paired.append(case)
        else:
            compatibility.append(case)
        expected = record(ws_id, rows[ws_id], {})
        if visible:
            expected["identity"] = project(visible, cores)
        query(binary, root, ws_id, expected)
        if shared:
            check(alias.read_bytes() == samples[shared], "hard link changed")
        return expected.get("identity", {}).get("facts")

    run("no_samples", {})
    run("old_index", {}, indexed=True)
    run("unrelated", {"etc/machine-id": b"a" * 32, "etc/hostname": b"ignored", "etc/localtime": b"ignored"})
    empty = run("empty", {ZONE: b""})
    check(len(empty) == 7 and all(v is None for v in empty.values()), "empty vs absent")
    common = {
        HOST: b"  demo-node  \r\nignored\n", KERNEL: b"test-kernel\rignored\n",
        OS: 'ID=sample\nPRETTY_NAME="  合成系统  "\nPRETTY_NAME=ignored\n'.encode(),
        CPU: b"processor : 0\nmodel name : Sample: A\nprocessor : 3\nmodel name : ignored\n",
        MEM: b"MemTotal:\t8388609 kB\nMemAvailable: 3145728 kB\n", ZONE: b"Etc/GMT+1\n",
    }
    live = run("working", common, cores=2)
    check(live["hostCpus"] == 2 and live["hostMemoryMB"] == 8192 and live["os"] == "合成系统",
          "host and workspace values must be independent")
    for case, ws, state in (("communication", "ws02", "running"), ("stopped", "ws01", "stopped"),
                            ("failed", "ws02", "failed"), ("destroyed", "ws03", "destroyed")):
        check(run(case, common, cores=2, ws_id=ws, state=state) == live, case)
    run("indexed", common, cores=2, indexed=True)
    run("resize_samples", {CPU: b"".join(f"processor : {n}\n".encode() for n in range(4)),
                           MEM: b"MemTotal: 8388608 kB\n"}, cores=4, state="stopped")
    run("missing_cpu", {MEM: b"MemTotal: 0 kB\n"})
    run("malformed_first", {
        HOST: b"\r\nignored", KERNEL: b"line\tbreak", ZONE: b"invalid\x7f",
        OS: b' PRETTY_NAME=ignored\nPRETTY_NAME=""\nPRETTY_NAME=ignored\n',
        CPU: b"model name\nmodel name : ignored\nprocessor : 0\nprocessor : 0\n",
        MEM: b"MemTotal:1024 kB\nMemTotal: 2048 kb\nMemTotal: 1024 kB \nMemTotal: 1234567890123 kB\n",
    })
    run("unicode", {
        HOST: ("\x1f" + "测" * 120 + "\u2028ignored").encode(), KERNEL: ("核" * 121).encode(),
        OS: "PRETTY_NAME='single quotes remain'\x85ignored".encode(), ZONE: "\u2003UTC\u2003\n".encode(),
        MEM: "MemTotal: 42 MB\rMemTotal:\u2003１２３４ kB\nMemTotal: 10240 kB\n".encode(),
        CPU: b"model name: kept\nprocessor:-1\n",
    })
    run("decode_replace", {KERNEL: b"v-\xff\xff", HOST: b"head-\xe2\x82", OS: b"PRETTY_NAME=bad\x00",
                           CPU: b"processor: 1\nmodel name: malformed-\xff\n"})
    run("last_valid_digit", {MEM: b"MemTotal: 999999999999 kB"})
    prefix = b"processor : 4\nmodel name: prefix\n".ljust(LIMIT)
    run("complete_limit", {CPU: prefix}, cores=1)
    run("truncated", {
        CPU: prefix + b"\nprocessor : 6\n", MEM: b" " * LIMIT + b"\nMemTotal: 1024 kB\n",
        OS: b"\nPRETTY_NAME=test-\xe2\x82".rjust(LIMIT) + b"\xac\n",
    })
    # Local protection is stricter than the original unguarded reader.
    run("only_shared", {HOST: b"unavailable"}, shared=HOST)
    run("partial_shared", common, cores=2, shared=MEM)
    return dict(scope=SCOPE, queries=len(paired) + len(compatibility) + len(protected),
                paired=paired, compatibility=compatibility, protected=protected,
                hostCpus="synthetic-processor-rows", read_only=True)


def exercise():
    return build_and_compare(compare, "workspace-facts-")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise()
    print(json.dumps(result) if args.json else
          f"工作区主机信息对照通过。原文样本 {len(result['paired'])} 组，"
          f"旧输出 {len(result['compatibility'])} 组，硬链接保护 {len(result['protected'])} 组，"
          f"共 {result['queries']} 次只读查询。")
