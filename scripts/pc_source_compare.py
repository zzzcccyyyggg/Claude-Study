"""Check the reconstructed pc client against selected archived Python functions.

No archived module is imported. Query replies are synthetic, the Go transport
is net.Pipe, and fixed jobs stop at argument parsing on both sides.
"""

from __future__ import annotations

import ast
import builtins
import datetime
import hashlib
import io
import json
import os
from pathlib import Path
import posixpath
import re
import subprocess
import tempfile
from types import SimpleNamespace
import unicodedata


ROOT = Path(__file__).resolve().parents[1]
SOURCE = ROOT / "recovered/original-deployment/usr/local/bin/pc"
DIGEST = "3d293c4f3c3117c23e1e98bfb4618f84d483e108ade7a7440a3ebc1c14099e65"
FUNCTIONS = """
safe safe_json fail_usage main select_station current_slot paired_slots sock_name slot_socket
station_name cmd_status describe tier_line quality_lines _count _seconds_since parse_time
human_size span ago cmd_jobs job_line run_file cmd_run parse windows_file_ok rel_ok name_ok
image_params_ok seconds_millis frame_time_ok clip_length_ok query_sql_ok pdf_image_pages_ok
split_points_ok
"""
CONSTANTS = """
_UNSAFE _BAD_NAME _TIME TIER_NAMES XFER_KIND JOB_STATES NO_COMPUTE NOT_ONLINE
IMAGE_PARAMS IMAGE_SUFFIXES IMAGE_USAGE
"""
BUILTINS = """
abs all any bool dict divmod float int isinstance len list map max min next ord range set str type
OverflowError ValueError UnicodeEncodeError
"""


class Failed(Exception):
    pass


def source_functions():
    raw = SOURCE.read_bytes()
    if SOURCE.is_symlink() or hashlib.sha256(raw).hexdigest() != DIGEST:
        raise ValueError("Unexpected pc source, refusing to compile it")
    functions, constants = set(FUNCTIONS.split()), set(CONSTANTS.split())
    nodes = []
    for node in ast.parse(raw, filename=str(SOURCE)).body:
        if isinstance(node, ast.FunctionDef) and node.name in functions:
            if node.decorator_list:
                raise ValueError(node.name)
            functions.remove(node.name)
        elif (isinstance(node, ast.Assign) and len(node.targets) == 1
              and isinstance(node.targets[0], ast.Name) and node.targets[0].id in constants):
            constants.remove(node.targets[0].id)
        else:
            continue
        if any(isinstance(x, (ast.Import, ast.ImportFrom)) for x in ast.walk(node)):
            raise ValueError("Unexpected import in pc fragment")
        nodes.append(node)
    if functions or constants:
        raise ValueError((functions, constants))
    return compile(ast.Module(body=nodes, type_ignores=[]), str(SOURCE), "exec")


def reference(code, case):
    out, err = io.StringIO(), io.StringIO()
    result = {"path": ""}
    path = SimpleNamespace(join=posixpath.join, dirname=posixpath.dirname, isdir=lambda _: True)
    env = dict(
        __builtins__={n: getattr(builtins, n) for n in BUILTINS.split()},
        re=re, json=json, datetime=datetime, unicodedata=unicodedata,
        Failed=Failed, Offline=ConnectionError, ProtoError=ValueError, OSError=OSError, sys=SimpleNamespace(stderr=err),
        os=SimpleNamespace(path=path, environ={"PC_STATION": case.get("station", "")}),
        print=lambda *args, file=out: print(*args, file=file),
        BASE_SOCKET="/run/compute/gate.sock", HELP="<HELP>",
        read_stations=lambda: None, read_choice=lambda: None,
    )
    exec(code, env)

    if case["kind"] == "fixed":
        # The only path out of cmd_run is replaced by a pure receipt of
        # exactly the arguments it would have submitted. No tools are loaded.
        env["submit_fixed_task"] = lambda task, args, sent: {"task": task, "args": args}
        env["follow_job"] = lambda capture, wait, **kw: dict(capture, background=not wait)
        capture = env["cmd_run"](case["args"])
        if capture == 2:
            return None
        if not isinstance(capture, dict):
            raise ValueError(("unexpected task parser result", capture))
        return capture

    def request(name, msg):
        if case.get("unavailable"):
            result.update(path=name)
            raise OSError("synthetic offline gate")
        result.update(path=name, request=msg)
        return case["reply"]

    def ask(kind, body):
        return request(env["SOCKET"], {"t": kind, "id": 1, "body": body})["body"]

    env.update(request=request, ask=ask, COMMANDS={"status": env["cmd_status"], "jobs": env["cmd_jobs"]})
    result["exit"] = env["main"](["pc", *case["args"]])
    result.update(out=out.getvalue(), err=err.getvalue())
    if case.get("extension"):
        # Existing local callers depend on global --json. Verify the original
        # rejects this form, then independently check the retained Go contract.
        if result["exit"] != 2 or result["path"] or result["out"]:
            raise ValueError(("unexpected archived JSON flag behavior", result))
        operation, slot = case["extension"]
        payload = case["reply"]["body"]
        msg = {"t": operation, "id": 1}
        if operation == "jobs":
            msg["body"] = {}
            payload = [{k: j[k] for k in ("id", "task", "state")} for j in payload["jobs"]]
        return {"exit": 0, "path": env["slot_socket"](slot), "request": msg,
                "out": env["safe_json"](payload) + "\n", "err": ""}
    return result


def cases():
    live = {"online": True, "version": "测试版"}
    jobs = [{"id": "job-1", "task": "自检", "state": "running", "step": "处理中"}]

    def entry(*args, station="", body=live, kind="reply"):
        return dict(kind="entry", args=list(args), station=station, reply={"t": kind, "body": body})

    yield entry()
    for word in ("-h", "--help", "help", "未知命令", "未知\x1b\u202e" + "字" * 50):
        yield entry(word)
    for slot in ("1", "2", "3", "0", "4", "02", "+2", " 2", "２"):
        yield entry("--站", slot, "status", "--json")
        yield entry("status", "--json", station=slot)
    yield entry("--站", "1")
    yield entry("--站", "2", "status", "--json", station="bad")
    yield entry("status", "--json", "--json")
    yield entry("status", "extra")
    yield entry("jobs", "extra", body={"jobs": jobs})
    yield entry("status", "--json", body={"online": False, "reason": "离线"})
    yield dict(entry("status", "--json"), unavailable=True)
    yield dict(entry("status"), unavailable=True)
    yield entry("status", "--json", body={"online": True, "reason": "\x1b[2J\x7f\x85\u202e\u2068数据"})
    yield entry("status", "--json", kind="error", body={"code": "busy", "msg": "忙\n稍后"})
    yield entry("status", kind="error", body={"code": "busy"})
    yield entry("status", kind="error", body={"code": "busy", "msg": "用法" + "字" * 200})
    yield entry("status", body=live)
    yield entry("status", body={
        "online": True, "paused": True, "version": "版本\x1b\u2066", "reason": "暂停\n中",
        "effective": ["task"], "server": ["task", "script", "native"], "set": ["task", "native"],
        "station": ["task", "native"], "queue": 2, "limit_mb": 512, "used_mb": 30,
        "vm_state": "running", "vm_desktop_connected": False, "vm_web_sharing": True,
        "workload": {"max_jobs": 3, "cpu_percent": 90, "memory_mb": 1024}, "rtt_ms": 50,
        "last_xfer": {"kind": "get", "bytes": 4096, "ms": 500, "at": "invalid"},
    })
    yield entry("status", body={"online": True, "server": ["task"], "set": ["task"],
                                "vm_state": "error", "workload": {"max_jobs": 17}})
    yield entry("jobs", body={"jobs": []})
    yield entry("--站", "3", "jobs", station="2", body={"jobs": jobs})
    states = ["queued", "running", "cancelling", "done", "failed", "cancelled"]
    yield entry("jobs", body={"jobs": [{"id": "job_%d" % i, "task": "固定任务", "state": state}
                                      for i, state in enumerate(states)]})
    yield entry("jobs", body={"jobs": [{"id": "a" * 64, "state": "failed", "task": "\t" + "字" * 81,
                                        "step": "\u200f" + "甲" * 121, "message": "\x85" + "乙" * 301}]})
    for update in ({"state": "unknown"}, {"id": "x" * 65}, {"id": "invalid id"}, {"id": "id\n"}):
        yield entry("jobs", body={"jobs": [dict(jobs[0], **update)]})
    yield entry("jobs", body={"jobs": None})
    yield dict(entry("--json", "status"), extension=("status", 1))
    yield dict(entry("--json", "--站", "2", "status"), extension=("status", 2))
    yield dict(entry("--json", "jobs", body={"jobs": jobs}), extension=("jobs", 1))
    yield dict(entry("jobs", "--json", body={"jobs": []}, station="3"), extension=("jobs", 3))

    # Each item is an argv vector. No shell tokenization or command execution.
    for args in (
        [], ["--unknown", "自检"], ["自检"], ["工具自检", "--bg"], ["--bg", "--", "自检"],
        ["文件校验", "素材/数据.txt", "a" * 64], ["文件校验", "素材/数据.txt", "a" * 63],
        ["ZIP打包", "素材/a.txt", "--", "素材/b.txt"], ["ZIP打包", "素材/a.txt", "素材/A.txt"],
        ["ZIP解包", "素材/a.zip"], ["ZIP解包", "素材/a.jpg"],
        ["图片改尺寸", "素材/a.jpg", "16"], ["图片改尺寸", "素材/a.jpg", "8193"],
        ["图片转格式", "素材/a.png", "JPEG"], ["图片裁剪", "素材/a.png", "0", "0", "20", "21"],
        ["图片裁剪", "素材/a.png", "0", "0", "20", "0"], ["图片放大", "素材/a.png"],
        ["OCR文字识别", "素材/a.jpg"], ["表格概览", "素材/a.csv"], ["表格统计", "素材/a.CSV"],
        ["表格转Excel", "素材/a.csv"], ["表格查询", "素材/a.csv", "SELECT 1"],
        ["文档转Word", "素材/a.md"], ["文档转PDF", "素材/a.md"],
        ["PDF转图片", "素材/a.pdf", "3,1-2"], ["PDF转图片", "素材/a.pdf", "1-21"],
        ["PDF合并", "素材/a.pdf", "素材/b.pdf"], ["PDF拆分", "素材/a.pdf", "1-3,5"],
        ["视频信息", "素材/a.mov"], ["视频抽帧", "素材/a.mp4", "86399.999"],
        ["视频抽帧", "素材/a.mp4", "86400"], ["视频截取", "素材/a.mp4", "1", "600"],
        ["视频截取", "素材/a.mp4", "1", "600.001"], ["视频转码", "素材/a.mp4"],
        ["视频预览", "素材/a.mp4"], ["视频缩略图", "素材/a.mp4"], ["提取音频", "素材/a.mp4"],
        ["视频拼接", "素材/a.mp4", "素材/b.webm"], ["按剪辑单渲染", "项目/剪辑单.csv"],
        ["加字幕", "素材/a.mp4", "素材/b.srt", "zho"], ["字幕直显", "素材/a.mp4", "素材/b.srt"],
        ["响度统一", "素材/a.wav"], ["语音转文字", "素材/a.wav", "auto"],
        ["音频切分", "素材/a.wav", "0.001", "2.25"], ["音频切分", "素材/a.wav", "2", "1"],
    ):
        yield dict(kind="fixed", args=args)


def go_results(samples):
    env = dict(os.environ, CGO_ENABLED="0", GOENV="off", GOWORK="off", GOTOOLCHAIN="local",
               GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off", GOTELEMETRY="off",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="pc-source-compare-") as name:
        work = Path(name)
        fixture = work / "cases.json"
        fixture.write_text(json.dumps(samples, ensure_ascii=False), encoding="utf-8")
        env["PC_COMPARE_CASES"] = str(fixture)
        package = ROOT / "cmd/pc"
        overlay = work / "overlay.json"
        overlay.write_text(json.dumps({"Replace": {
            str(package / "source_compare_test.go"): str(package / "testdata/source_compare_test.go"),
        }}), encoding="utf-8")
        run = subprocess.run(
            ["go", "test", "-overlay", str(overlay), "-count=1", "-v", "-run", "^TestPCSourceCompare$", "./cmd/pc"],
            cwd=ROOT, env=env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
            encoding="utf-8", timeout=120,
        )
        if run.returncode:
            raise RuntimeError(run.stdout)
    return [json.loads(line.partition("PC_COMPARE ")[2]) for line in run.stdout.split("\n") if "PC_COMPARE " in line]


def normalize(case, result):
    if case["kind"] == "entry":
        if not case["args"] or case["args"][0] in ("-h", "--help", "help"):
            if result["out"].startswith("用法："):
                result["out"] = "<HELP>\n"
        elif "--json" in case["args"] and result["out"]:
            if re.search("[\x7f-\x9f\u200e\u200f\u202a-\u202e\u2066-\u2069]", result["out"]):
                return dict(result, unsafe_json=True)
            result["out"] = json.loads(result["out"])
    return result


def main():
    code = source_functions()
    samples = list(cases())
    expected = [reference(code, case) for case in samples]
    actual = go_results(samples)
    if len(expected) != len(actual):
        raise ValueError(("fixture count", len(expected), len(actual)))
    failures = 0
    for i, (case, want, got) in enumerate(zip(samples, expected, actual)):
        if json.dumps(normalize(case, want), sort_keys=True) != json.dumps(normalize(case, got), sort_keys=True):
            failures += 1
            if failures <= 12:
                print(f"case {i} {case['args']!r}: source={want!r} rebuilt={got!r}")
    if failures:
        raise SystemExit(f"{failures}/{len(samples)} pc comparisons failed")
    entry = sum(c["kind"] == "entry" for c in samples)
    extensions = sum("extension" in c for c in samples)
    print(f"pc source comparison passed: {entry-extensions} command cases, "
          f"{len(samples)-entry} fixed-task cases, {extensions} retained JSON extensions")


if __name__ == "__main__":
    main()
