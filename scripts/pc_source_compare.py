"""Check the reconstructed pc client against selected archived Python functions.

No archived module is imported. Python uses a closed set of memory fixtures
and Go uses net.Pipe. No actual task, tool, station or socket is accessed.
"""

from __future__ import annotations

import argparse
import ast
import base64
import builtins
import codecs
import datetime
import hashlib
import io
import json
import os
from pathlib import Path
import posixpath
import re
import subprocess
import sys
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
split_points_ok cmd_stations cmd_use unfinished_jobs read_stations quick_status
on_slot across_stations other_online_slots job_action ask submit_fixed_task
run_image_batch follow_job script_failed output_summary show script_summary program_output
archive_summary csv_summary stats_summary query_summary printable video_summary frame_summary loudness_summary
norm local_time cmd_ls cmd_du cmd_mv cmd_rm
"""
CONSTANTS = """
_UNSAFE _BAD_NAME _TIME TIER_NAMES XFER_KIND JOB_STATES NO_COMPUTE NOT_ONLINE
IMAGE_PARAMS IMAGE_SUFFIXES IMAGE_USAGE IMAGE_BATCH_USAGE OUTPUT_TASKS MAX_SLOTS FILE_TIMEOUT
"""
BUILTINS = """
abs all any bool dict divmod float int isinstance len list map max min next ord range set str type
OverflowError ValueError UnicodeEncodeError RecursionError enumerate tuple sorted
"""


class Failed(Exception):
    def __init__(self, message, code=""):
        super().__init__(message)
        self.code = code


def source_functions(*, vm=False, routing=False, toolchain=False):
    raw = SOURCE.read_bytes()
    if SOURCE.is_symlink() or hashlib.sha256(raw).hexdigest() != DIGEST:
        raise ValueError("Unexpected pc source, refusing to compile it")
    functions, constants = set(FUNCTIONS.split()), set(CONSTANTS.split())
    if routing or toolchain:
        functions.update(("cmd_vm", "cmd_port", "native_check", "native_status", "native_request",
                          "vm_stream_status", "ensure_vm_stream", "other_native_slots", "connect_all"))
        constants.update(("PC_AGENT", "PORT_USAGE"))
    if toolchain:
        functions.update(("cmd_toolchain", "native_job", "native_wait", "print_tracked_changes",
                          "sync_path_ok", "valid_sync_text"))
        constants.update(("TOOLCHAIN_USAGE", "TOOLCHAIN_PINS", "APT_GROUPS", "PRIVATE_NAMES"))
    if vm:
        functions.update(("cmd_vm", "cmd_vm_file", "vm_guest_path", "native_check", "native_status",
                          "native_request", "valid_sync_text"))
        constants.add("GET_MAX")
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
    path = SimpleNamespace(join=posixpath.join, dirname=posixpath.dirname, isdir=lambda _: not case.get("missingDir", False))
    env = dict(
        __builtins__={n: getattr(builtins, n) for n in BUILTINS.split()},
        re=re, json=json, datetime=datetime, unicodedata=unicodedata,
        Failed=Failed, Offline=ConnectionError, ProtoError=ValueError, OSError=OSError, sys=SimpleNamespace(stderr=err),
        os=SimpleNamespace(path=path, environ={"PC_STATION": case.get("station", "")}),
        print=lambda *args, file=out, **kw: print(*args, file=file, **kw),
        BASE_SOCKET="/run/compute/gate.sock", SOCKET="/run/compute/gate.sock", HELP="<HELP>",
        read_stations=lambda: None, read_choice=lambda: None,
    )
    exec(code, env)

    if case["kind"] == "scenario":
        return scenario_reference(env, case, out, err)
    env["read_stations"] = lambda: None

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


def scenario_reference(env, case, out, err):
    calls = []
    choice = case.get("choice", 1)

    def save_choice(n):
        nonlocal choice
        choice = n

    def read_inventory(path, *, encoding):
        if path != "/run/compute/stations.json" or encoding != "utf-8":
            raise ValueError("unexpected fixture path")
        if "catalog" not in case:
            raise FileNotFoundError("missing synthetic catalog")
        return io.StringIO(json.dumps(case["catalog"], ensure_ascii=False))

    def request(path, msg, timeout=None):
        allowed = (("status", "vm.ensure", "vm.stop", "vm.files.get", "vm.files.put", "vm.desktop.open")
                   if case.get("vm") else ("status", "jobs", "run", "wait", "cancel", "ls", "du", "mv", "rm"))
        if case.get("route"):
            allowed = ("status", "vm.ensure", "port")
        if case.get("tool"):
            allowed = ("status", "vm.ensure", "toolchain", "exec.read")
        if msg["t"] not in allowed or msg["id"] != 1:
            raise ValueError("unexpected request")
        if path not in [env["slot_socket"](n) for n in (1, 2, 3)]:
            raise ValueError("unexpected socket")
        index = len(calls)
        calls.append(dict(path=path, **{k: v for k, v in msg.items() if k != "id"}))
        reply = case["replies"][index]
        if reply["t"] == "disconnect":
            raise ConnectionError("synthetic connection closed")
        if isinstance(reply.get("body"), dict) and "needtool" in reply["body"]:
            raise ValueError("tools are outside this fixture")
        return reply

    # The original ask() code runs against an in-memory request recorder.
    # The selected functions have neither real socket nor filesystem access.
    class Recorder:
        def __init__(self, family, kind):
            self.path = self.msg = None

        def settimeout(self, timeout):
            pass

        def connect(self, path):
            self.path = path

        def sendall(self, msg):
            self.msg = msg

        def close(self):
            pass

    env.update(
        open=read_inventory, read_choice=lambda: choice, save_choice=save_choice,
        socket=SimpleNamespace(AF_UNIX=1, SOCK_STREAM=1, socket=Recorder, timeout=TimeoutError),
        request=request, encode=lambda msg: msg, read_msg=lambda s: request(s.path, s.msg),
        time=SimpleNamespace(sleep=lambda _: None),
        COMMANDS={"status": env["cmd_status"], "jobs": env["cmd_jobs"], "run": env["cmd_run"],
                  "wait": lambda a: env["job_action"]("wait", a),
                  "cancel": lambda a: env["job_action"]("cancel", a)},
    )
    if case.get("route"):
        route = install_route_fixture(env, case)
    if case.get("tool"):
        if not case.get("route") or "cmd_toolchain" not in env:
            raise ValueError("requires the synthetic toolchain recorder")
        cursors = install_toolchain_fixture(env, out, case)
    if case.get("vm"):
        if case["args"][:2] == ["vm", "connect"]:
            raise ValueError("no agent launch in this fixture")
        env["COMMANDS"] = {"vm": env["cmd_vm"]}
        env["KeyboardInterrupt"] = KeyboardInterrupt
        env["secrets"] = SimpleNamespace(token_hex=lambda n: "0" * (2 * n))
    if case.get("folder"):
        # Both fixture programs see the same local UTC+8 clock. Real file
        # operations remain impossible. All four commands use Recorder.
        class LocalFixture(datetime.datetime):
            def astimezone(self, tz=None):
                return super().astimezone(tz or datetime.timezone(datetime.timedelta(hours=8)))

            def strftime(self, fmt):
                # datetime may import its locale helper. Keep that call
                # outside the restricted globals of the archived fragment.
                return super().strftime(fmt)

        env["datetime"] = SimpleNamespace(datetime=LocalFixture, timezone=datetime.timezone,
                                          timedelta=datetime.timedelta)
        env["COMMANDS"] = {op: env["cmd_" + op] for op in ("ls", "du", "mv", "rm")}
    status = env["main"](["pc", *case["args"]])
    if len(calls) != len(case["replies"]):
        raise ValueError(("unused synthetic replies", case["args"], calls))
    outcome = dict(exit=status, out=out.getvalue(), err=err.getvalue(), calls=calls, choice=choice)
    if case.get("route"):
        outcome.update(launches=route.launches, elapsed_ms=route.elapsed_ms)
    if case.get("resume"):
        outcome["cursor"] = cursors.get(case["resume"], {}).get("offset")
    return outcome


def install_route_fixture(env, case):
    """Inject a simulated clock and process object. No process may be started."""
    state = SimpleNamespace(elapsed_ms=0, launches=[])
    devnull = object()

    def delay(seconds):
        if seconds not in (0.5, 1):
            raise ValueError("unexpected delay")
        state.elapsed_ms += int(seconds * 1000)
        if state.elapsed_ms > 211000:
            raise RuntimeError("polling exceeded three station deadlines")

    def model_process(argv, **kwargs):
        expected = ["/usr/local/bin/pc-agent", "--socket", env["SOCKET"]]
        settings = dict(stdin=devnull, stdout=devnull, stderr=devnull, cwd="/",
                        start_new_session=True, close_fds=True, env=dict(HOME="/lab/user", PATH="/usr/bin:/bin"))
        if argv != expected or kwargs != settings:
            raise ValueError("unexpected model process request")
        state.launches.append(env["SOCKET"])
        if case.get("launchError"):
            raise OSError("synthetic launch failure")
        return SimpleNamespace(poll=lambda: case.get("agentExit"))

    def only_connect(args):
        if args != ["connect"]:
            raise ValueError("only the VM status exercise is permitted")
        return env["cmd_vm"](args)

    env["os"].path.expanduser = lambda _: "/lab/user"
    env["os"].path.isabs = posixpath.isabs
    env.update(COMMANDS={"vm": only_connect, "port": env["cmd_port"]},
               subprocess=SimpleNamespace(Popen=model_process, DEVNULL=devnull),
               time=SimpleNamespace(monotonic=lambda: state.elapsed_ms / 1000, sleep=delay))
    return state


def install_toolchain_fixture(env, out, case):
    # native_wait can consult a read cursor, save it on failure or forget
    # it when complete. Model these in memory; never touch the user's cache.
    cursors = {}

    def cache(kind, number):
        if kind != "exec" or not re.fullmatch("vm-[A-Za-z0-9_-]{1,61}", number):
            raise ValueError("unexpected receipt")
        return number

    def save(slot, value):
        if set(value) != {"offset"} or type(value["offset"]) is not int or value["offset"] < 0:
            raise ValueError("invalid output cursor")
        cursors[slot] = value

    def no_process(*args, **kwargs):
        raise ValueError("toolchain comparison cannot start an agent")

    def wait(args):
        if args != [case.get("resume")] or not re.fullmatch("vm-[a-z2-7]{26}", args[0]):
            raise ValueError("invalid replay job")
        return env["job_action"]("wait", args)

    if case.get("resume") and "initialOffset" in case:
        save(cache("exec", case["resume"]), {"offset": case["initialOffset"]})
    env["os"].unlink = lambda slot: cursors.pop(slot, None)
    env["sys"].stdout = out
    env["sys"].stdin = SimpleNamespace(isatty=lambda: False)
    env["subprocess"].Popen = no_process
    env.update(sum=sum, COMMANDS={"toolchain": env["cmd_toolchain"], "wait": wait}, KeyboardInterrupt=KeyboardInterrupt,
               native_cache=cache, read_cache=lambda slot: cursors.get(slot, {}), save_cache=save,
               base64=SimpleNamespace(b64decode=base64.b64decode),
               codecs=SimpleNamespace(getincrementaldecoder=codecs.getincrementaldecoder))
    return cursors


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
    for args in (("status",), ("status", "--json"), ("--站", "2", "status"), ("status", "extra")):
        yield dict(entry(*args), missingDir=True, unavailable=True)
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
    yield from scenarios()


def scenarios():
    def reply(**body):
        return dict(t="reply", body=body)

    def refused(code, msg="测试拒绝"):
        return dict(t="error", body=dict(code=code, msg=msg))

    def case(args, *replies, **state):
        return dict(kind="scenario", args=args, replies=list(replies), **state)

    for args, replies in folder_scenarios(reply, refused):
        yield case(args, *replies, folder=True)

    def job(n, state="queued", task="图片转格式", **extra):
        if state == "done" and task.startswith("图片") and "output" not in extra:
            extra["output"] = dict(path=f"成果/image-j{n}.jpg", bytes=n * 512)
        return reply(id=f"j{n}", task=task, state=state, **extra)

    prefix = ["run", "图片批量"]
    convert = ["转格式", "JPG"]
    paths = ["素材/a.png", "素材/b.jpg", "素材/c.webp"]
    two = [*prefix, *convert, *paths[:2]]
    three = [*two, paths[2]]
    busy = refused("busy", "队列满")
    disconnect = dict(t="disconnect")
    yield case(three, job(1), job(2), job(3), *(job(n, "done") for n in (1, 2, 3)))
    yield case([*three, "--bg"], job(1), job(2), job(3))
    yield case([*prefix, "改尺寸", "8192", paths[0], paths[0], "--bg"],
               job(1, task="图片改尺寸"), job(2, task="图片改尺寸"))
    yield case([*prefix, "裁剪", "0", "2", "16", "20", *paths[:2]],
               job(1, "running", "图片裁剪"), job(2, "done", "图片裁剪"), job(1, "done", "图片裁剪"))
    yield case(["run", "--bg", "图片批量", "转格式", "JPEG", "--", *[f"素材/{n}.bmp" for n in range(20)]],
               *(job(n) for n in range(1, 21)))
    yield case(two, job(1), busy, job(1, "done"), job(2), job(2, "done"))
    yield case(three, job(1), job(2), busy, job(1, "failed"), busy, job(2, "done"), job(3, "done"))
    yield case(two, busy)
    yield case([*two, "--bg"], job(1), busy)
    yield case(two, job(1, "failed"), job(2, "cancelled"))
    yield case(two, job(1, "done", output={"path": "成果/image-j1.png", "bytes": 4095}), job(2, "done"))
    yield case(two, job(1, "done", output={"path": "成果/wrong.jpg", "bytes": 10}), job(2, "done"))
    yield case(two, job(1), job(2), job(1, "done", output={"path": "成果/image-j1.jpg", "bytes": 0}),
               job(2, "done"))
    for code in ("notfound", "badpath", "badimage"):
        yield case(three, job(1), refused(code), job(2), job(1, "done"), job(2, "failed"))
    for code in ("disabled", "paused", "timeout"):
        yield case(three, job(1), refused(code))
        yield case(two, job(1), job(2), refused(code))
    yield case(two, job(1), refused("offline", "断线"))
    yield case(two, job(1), disconnect)
    yield case(two, job(1), job(2), refused("offline", "断线"))
    yield case(two, job(1, task="自检"), job(2, "done"))
    yield case(two, job(1), job(2), job(3, "done"), job(2, "done"))
    yield case(two, job(1, "done", output={"path": "成果/image-j1.jpg", "bytes": 4 << 30}), job(2, "done"))
    yield case(two, job(1), job(2), job(1, "done", "自检"), job(2, "done"))
    for invalid in ([], ["放大", *paths], [*convert, paths[0]], [*convert, *paths * 7],
                    ["改尺寸", "15", *paths], ["改尺寸", "8193", *paths], ["转格式", "gif", *paths],
                    ["裁剪", "0", "1", "2", "0", *paths], [*convert, *paths, "素材/CON.jpg"],
                    [*convert, *paths, "素材/../图片.png"], [*convert, *paths, "素材/file.txt"]):
        yield case([*prefix, *invalid])

    live, off = reply(online=True), reply(online=False)
    paired = [{"slot": 3, "label": "第三台"}, {"slot": 1, "label": "第一台"}]
    multi = dict(mode="multi", max=3, stations=paired)
    single = dict(mode="single", max=3, stations=paired)
    full = dict(mode="multi", max=3, stations=[*paired, {"slot": 2}])
    dated = dict(mode="multi", max=3, stations=[
        dict(paired[0], label="\u202e" + "测" * 20, expires="2099-01-02T00:00:00Z"),
        dict(paired[1], expires="2000-09-09T12:00:00Z", expired=True)])
    yield case(["站"], live)
    yield case(["站", "--json"], off)
    yield case(["站", "--json"], off, reply(online=True, paused=True), catalog=dated, choice=3)
    yield case(["站"], off, reply(online=True, paused=True), catalog=dated)
    yield case(["站"], live, disconnect, catalog=single)
    yield case(["站", "--json"], live, catalog=dict(mode="multi", max=12, stations=[{"slot": 2}, {"slot": 9}]))
    yield case(["站", "--json"], catalog=dict(mode="single", max=2, stations=[]))
    yield case(["用", "2"])
    yield case(["用", "3"], catalog=multi, choice=3)
    yield case(["用", "3"], live, catalog=multi)
    yield case(["用", "1"], off, catalog=multi, choice=3)
    yield case(["用", "3"], reply(jobs=[]), live, catalog=single)
    ongoing = [dict(state=s, id=f"job-{n}") for n, s in enumerate(
        ("running", "done", "queued", "cancelling", "failed", "running", "queued", "running"))]
    yield case(["用", "3"], reply(jobs=ongoing), catalog=single)
    yield case(["--站", "3", "jobs"], catalog=single)
    yield case(["status"], catalog=multi, station="2")
    yield case(["status"], live, catalog=multi, choice=2)
    yield case(["status", "--json"], live, catalog=multi, choice=3)
    yield case(["--站", "1", "status"], live, catalog=multi, choice=3)
    yield case(["status"], disconnect, catalog=dated)
    yield case(["status", "--json"], disconnect, catalog=multi, choice=3)
    yield case(["status", "--json"], refused("disabled"), catalog=multi)
    yield case(["jobs"], reply(jobs=[]), catalog=multi, choice=3)

    missing = refused("notfound", "当前站没有这个任务")
    for action, final in (("wait", "done"), ("cancel", "cancelled")):
        args = [action, "j1"]
        done = job(1, final, "自检")
        yield case(args, done, catalog=multi)
        yield case(args, missing, done, catalog=multi, choice=3)
        yield case(args, missing, refused("notfound", "另一台也没有"), done, catalog=full)
        yield case(args, missing, refused("notfound", "另一台也没有"), catalog=multi)
        yield case(args, missing, refused("disabled"), catalog=full)
        yield case(args, disconnect, catalog=multi)
        yield case(args, refused("unauthorized", "\x1b[2J拒绝\u2066"), catalog=multi)
        for code in ("disabled", "unauthorized", "offline", "busy"):
            yield case(args, refused(code), catalog=multi)
        yield case([action, "invalid id"], catalog=multi)
    for state in ("done", "failed", "cancelled"):
        yield case(["run", "自检"], job(1, state, "自检"))
        yield case(["wait", "j1"], job(1, "running", "自检"), job(1, state, "自检"))
    yield case(["run", "自检", "--bg"], job(1, "failed", "自检"))
    for status, message in ((0, ""), (9, ""), (0, "处理失败\n")):
        summary = dict(exit=status, error=message, stdout="第一行\n第二行\t文本\x1b\n", stderr="提示",
                       truncated=True, written=4096, seconds=1.75)
        yield case(["wait", "j1"], job(1, "done", "受控程序", script=summary))
    yield case(["wait", "j1"], job(1, "done", "受控程序"))
    for task, data in output_cases():
        yield case(["wait", "j1"], job(1, "done", task, **data))
    for value in ([], None, dict(id=1, task="自检", state="done"), dict(id="j1", task=False, state="done")):
        yield case(["wait", "j1"], dict(t="reply", body=value))
    for value in ([], {}):
        yield case(["wait", "j1"], job(1, "done", "图片转格式", output=value))


def output_cases():
    # Only protocol receipts. There is no media, spreadsheet or task executor.
    # Use every alternate extension in the exact archived OUTPUT_TASKS table.
    source = SOURCE.read_bytes()
    if SOURCE.is_symlink() or hashlib.sha256(source).hexdigest() != DIGEST:
        raise ValueError("changed task catalog")
    specs, = [ast.literal_eval(n.value) for n in ast.parse(source).body
              if isinstance(n, ast.Assign) and any(isinstance(t, ast.Name) and t.id == "OUTPUT_TASKS" for t in n.targets)]
    if len(specs) != 25:
        raise ValueError("incomplete output task list")
    levels = dict(input_lufs=-14.125, output_lufs=-16.0, input_dbtp=-0.5, output_dbtp=0.0)
    query = dict(rows=2, columns=["编号", "注释"], preview=[["1", "甲,乙"], [None, ""]])
    for task, (_, prefix, ext) in specs.items():
        for suffix in ((ext,) if isinstance(ext, str) else ext):
            data = dict(output=dict(path=f"成果/{prefix}-j1.{suffix}", bytes=1536))
            if task == "表格查询":
                data["query"] = query
            if task == "响度统一":
                data["loudness"] = levels
            yield task, data
    yield "表格概览", dict(csv=dict(rows=0, columns=["列,一", "列\t二", "合成\u202e"]))
    yield "表格统计", dict(stats=dict(rows=2, columns=[dict(name="列", type="DECIMAL(10, 2)",
                          distinct=2, nulls="0", min="1", max="2", avg="1.5")]))
    yield "表格查询", dict(output=dict(path="成果/query-j1.csv", bytes=1023),
                      query=dict(rows=21, columns=["编号"], preview=[[str(i)] for i in range(20)]))
    yield "文件校验", dict(checksum=dict(sha256="a"*64, bytes=4 << 30))
    yield "ZIP解包", dict(unpacked=dict(path="成果/unpacked-j1", files=0, bytes=0))
    yield "视频信息", dict(video=dict(duration_ms=3723004, width=320, height=240, codec="H.264 (test)/8+"))
    yield "视频信息", dict(video=dict(duration_ms=(1 << 63) - 1, width=1, height=65535, codec="V"))
    yield "视频抽帧", dict(frame=dict(path="成果/frame-j1.png", width=8192, height=2048))
    for output in (None, dict(path="成果/merged-j1.pdf", bytes=0), dict(path="成果/merged-x.pdf", bytes=1),
                   dict(path="成果/merged-j1.pdf", bytes=4 << 30), dict(path="成果/merged-j1.pdf", bytes=True)):
        yield "PDF合并", dict(output=output)
    for video in (None, dict(duration_ms=-1, width=1, height=1, codec="x"),
                  dict(duration_ms=30, width=1, height=1, codec="x\n")):
        yield "视频信息", dict(video=video)
    yield "视频抽帧", dict(frame=dict(path="成果/frame-j1.png", width=8192, height=2049))
    yield "视频抽帧", dict(frame=dict(path="成果/frame-j10.png", width=1, height=2))
    for loud in (None, {}, dict(levels, input_lufs=-201), dict(levels, output_dbtp=True)):
        yield "响度统一", dict(output=dict(path="成果/loudness-j1.mp4", bytes=1), loudness=loud)
    # Only read the constant as JSON. The recorded texts and error strings
    # are not used as expected values here: the archived client computes them.
    tests = ROOT / "cmd/pc/fixed_table_receipt_test.go"
    raw = tests.read_text(encoding="utf-8").split("const tableSourceCases = `", 1)[1].split("`", 1)[0]
    fixtures = json.loads(raw)
    if len(fixtures) != 32 or len({(row["key"], row["name"]) for row in fixtures}) != len(fixtures):
        raise ValueError("wrong table receipt fixture set")
    for item in fixtures:
        key = item["key"]
        task = {"csv": "表格概览", "stats": "表格统计", "query": "表格查询"}[key]
        data = {key: item["value"]}
        if key == "query":
            data["output"] = dict(path="成果/query-j1.csv", bytes=514)
        yield task, data
    yield "表格概览", dict(csv=dict(rows=-1, columns=["列"]))
    yield "表格统计", dict(stats=dict(rows=2, columns=[dict(name="列", type="VARCHAR", distinct=False)]))
    yield "表格查询", dict(output=dict(path="成果/query-j1.csv", bytes=1024),
                      query=dict(rows=2, columns=["列"], preview=[["1"]]))


def folder_scenarios(reply, refused):
    empty = reply(path="", dir=True, entries=[])
    missing = refused("notfound", "没有这个文件")
    unavailable = refused("offline", "不在线")
    dropped = dict(t="disconnect")
    listing = reply(path="素材", dir=True, truncated=True, entries=[
        dict(name="零字节", size=0, mtime="2026-01-02T20:10:14.451Z"),
        dict(name="小文件", size=1536, mtime="2026-01-02T09:00:23-06:00"),
        dict(name="目录", dir=True, mtime="2026-11-12T02:03:04+08:00"),
        dict(name="特殊\u202e", other=True, mtime="2026-11-14T03:04:05Z"),
    ])
    for op in ("ls", "du"):
        yield [op, "a", "b"], []
        yield [op, "-r"], []
        yield [op, "x"], [missing]
        yield [op, "x"], [dropped]
        yield [op, "x"], [unavailable]
    yield ["ls"], [empty]
    yield ["ls", "."], [empty]
    yield ["ls", "--", "-a"], [reply(path="-a", dir=False, entries=[dict(name="-a", size=3)])]
    yield ["ls", "素材"], [listing]
    yield ["ls", "././素材", "--json"], [listing]
    yield ["ls", "/素材"], [listing]
    yield ["ls", "异常"], [reply(path="异常", entries=[dict(name="a\nb", mtime="bad")])]
    yield ["ls", "大"], [reply(path="大", dir=False, entries=[
        dict(name="a", size=1 << 20), dict(name="b", size=1 << 30), dict(name="c", size=1 << 40)])]
    yield ["du"], [reply(path="", files=0, dirs=0, bytes=0)]
    yield ["du", "--", "-1"], [reply(path="-1", files=1, dirs=0, bytes=1024)]
    yield ["du", "./成果"], [reply(path="成果", files=12, dirs=2, bytes=1200000, truncated=True)]
    yield ["du", "--json", "/成果"], [reply(path="成果", files=2, dirs=0, bytes=1234, note="a\u007fb")]
    ok = reply(moved=True)
    for args in (["mv", "a"], ["mv", "-f", "a", "b"], ["mv", "a", "b", "c"]):
        yield args, []
    for src, dst in (("a", "b"), ("素材/报告", "成果/"), ("./成果/目录", "."), ("./a", "/")):
        yield ["mv", src, dst], [ok]
    yield ["mv", "--", "-a", "-b"], [ok]
    yield ["mv", "甲", "乙"], [refused("exists", "目标已存在")]
    yield ["mv", "甲", "乙"], [refused("denied", "未授权\u202e")]
    yield ["mv", "甲", "乙"], [dropped]
    for args in (["rm"], ["rm", "-rf"], ["rm", "-y", "a"], ["rm", "-x", "a"]):
        yield args, []
    single, tree = reply(removed=1), reply(removed=7)
    yield ["rm", "a"], [single]
    yield ["rm", "a", "-r", "b"], [single, tree]
    yield ["rm", "-Rf", "a", "b", "c"], [missing, tree, single]
    yield ["rm", "--recursive", "--force", "a"], [tree]
    yield ["rm", "--", "-r", "-f"], [single, single]
    yield ["rm", "-f", "a"], [missing]
    yield ["rm", "a", "b", "c"], [missing, single, refused("busy")]
    yield ["rm", "-fr", "a", "b"], [refused("denied"), tree]
    yield ["rm", "a", "b", "c"], [single, unavailable]
    yield ["rm", "a", "b"], [dropped]


def write_overlay(work):
    package = ROOT / "cmd/pc"
    overlay = work / "overlay.json"
    overlay.write_text(json.dumps({"Replace": {
        str(package / "source_compare_test.go"): str(package / "testdata/source_compare_test.go"),
    }}), encoding="utf-8")
    return overlay


def go_results(samples, go="go"):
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
        overlay = write_overlay(work)
        run = subprocess.run(
            [go, "test", "-overlay", str(overlay), "-count=1", "-v", "-run", "^TestPCSourceCompare$", "./cmd/pc"],
            cwd=ROOT, env=env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE, stderr=subprocess.STDOUT,
            encoding="utf-8", timeout=120,
        )
        if run.returncode:
            raise RuntimeError(run.stdout)
    return [json.loads(line.partition("PC_COMPARE ")[2]) for line in run.stdout.split("\n") if "PC_COMPARE " in line]


GUEST = rb'''import hashlib, json, os, subprocess
os.umask(0o077)
os.setgroups([])
os.setgid(1000)
os.setuid(1000)
interfaces = os.listdir("/sys/class/net")
if os.geteuid() != 1000 or interfaces != ["lo"]:
    raise RuntimeError("expected a non-root, no-NIC guest")
env = dict(os.environ, PC_COMPARE_CASES="/lab/cases.json", HOME="/tmp", TMPDIR="/tmp")
tests = ["SourceCompare", "StationCatalog", "StationChoiceReplacesPrivateFile",
         "ActionSearchStaysWithinPairedScope", "WaitDoesNotMoveAfterAcknowledgement",
         "ImageBatchValidatesEntireListBeforeDial", "ImageBatchFIFOAndJSON",
         "ImageBatchDoesNotRetryAmbiguousSubmission", "ImageBatchRejectsDuplicateAndUnsafeReceipts"]
pattern = "^TestPC(" + "|".join(tests) + ")$"
run = subprocess.run(["/lab/pc.test", "-test.v", "-test.count=1", "-test.run=" + pattern, "-test.timeout=90s"],
                     env=env, stdin=subprocess.DEVNULL, capture_output=True, timeout=100)
text = run.stdout.decode()
if run.returncode or "--- SKIP:" in text or any("--- PASS: TestPC" + name + " (" not in text for name in tests):
    raise RuntimeError((run.returncode, text[-900:], run.stderr[-800:]))
rows = [json.loads(line.partition("PC_COMPARE ")[2]) for line in text.split("\n") if "PC_COMPARE " in line]
encoded = json.dumps(rows, sort_keys=True, ensure_ascii=True, separators=(",", ":")).encode()
print("PC_SOURCE_QEMU_OK " + json.dumps(dict(cases=len(rows), tests=len(tests), uid=os.geteuid(),
      interfaces=interfaces, sha256=hashlib.sha256(encoded).hexdigest())), flush=True)
'''


def verify_guest(samples, actual, args):
    # Import the shared lab only on request, including under python -I.
    sys.path.insert(0, str(ROOT / "scripts"))
    try:
        import qemu_lab
    finally:
        sys.path.pop(0)
    runtime = qemu_lab.find_runtime(args.runtime)
    if runtime is None:
        raise SystemExit("pc source comparison requires a local QEMU runtime for --qemu")
    with tempfile.TemporaryDirectory(prefix="pc-source-linux-") as name:
        overlay = write_overlay(Path(name))
        binary = Path(name) / "pc.test"
        env = dict(qemu_lab.build_environment(), GONOPROXY="none")
        subprocess.run([args.go, "test", "-c", "-overlay", str(overlay), "-o", str(binary), "./cmd/pc"],
                       cwd=ROOT, env=env, check=True, timeout=120, stdin=subprocess.DEVNULL)
        result = qemu_lab.run_guest(
            runtime, args.go, (), GUEST, "PC_SOURCE_QEMU_OK ", timeout=180,
            files={"cases.json": json.dumps(samples, ensure_ascii=False).encode()},
            executables={"pc.test": binary.read_bytes()},
        )
    encoded = json.dumps(actual, sort_keys=True, ensure_ascii=True, separators=(",", ":")).encode()
    digest = hashlib.sha256(encoded).hexdigest()
    if (result["cases"] != len(samples) or result["sha256"] != digest
            or result["qemu_exit"] or result["guest_exit"]):
        raise SystemExit(f"pc guest mismatch (host {digest}): {result}")
    print(json.dumps(result, ensure_ascii=False, sort_keys=True))


def normalize(case, result):
    if case["kind"] in ("entry", "scenario"):
        result = dict(result)
        if not case["args"] or case["args"][0] in ("-h", "--help", "help"):
            if result["out"].startswith("用法："):
                result["out"] = "<HELP>\n"
        elif "--json" in case["args"] and result["out"]:
            if re.search("[\x7f-\x9f\u200e\u200f\u202a-\u202e\u2066-\u2069]", result["out"]):
                return dict(result, unsafe_json=True)
            result["out"] = json.loads(result["out"])
    return result


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go", help="local Go executable")
    parser.add_argument("--qemu", action="store_true", help="also replay the Go fixtures in a no-NIC Linux guest")
    parser.add_argument("--runtime", help="directory containing qemu-system-x86_64.exe, kernel and base.cpio.gz")
    args = parser.parse_args()
    if args.runtime and not args.qemu:
        parser.error("--runtime requires --qemu")
    code = source_functions()
    samples = list(cases())
    expected = [reference(code, case) for case in samples]
    actual = go_results(samples, args.go)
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
    fixed = sum(c["kind"] == "fixed" for c in samples)
    folders = sum(c.get("folder", False) for c in samples)
    extensions = sum("extension" in c for c in samples)
    print(f"pc source comparison passed: {entry-extensions} command cases, "
          f"{fixed} fixed-task cases, {extensions} retained JSON extensions, "
          f"{len(samples)-entry-fixed-folders} station/job scenarios, {folders} folder scenarios "
          f"({len(samples)} total)", flush=True)
    if args.qemu:
        verify_guest(samples, actual, args)


if __name__ == "__main__":
    main()
