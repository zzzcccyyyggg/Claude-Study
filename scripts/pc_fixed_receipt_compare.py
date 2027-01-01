"""Compare checksum and ZIP receipts against archived pc using synthetic frames.

No station, local user configuration, task engine or native tool is used.
Only the Go test overlay runs. Text parity, the Go JSON extension and known
stricter rejections are counted separately.
"""
from __future__ import annotations

import argparse
import ast
import builtins
from collections import Counter
import hashlib
import io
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
import pc_source_compare as pc


DIGEST, PACK, UNPACK = "文件校验", "ZIP打包", "ZIP解包"
RESULT = {DIGEST: "checksum", PACK: "output", UNPACK: "unpacked"}
INPUT = {DIGEST: ["素材/数据.txt"], PACK: ["素材/甲.txt", "素材/乙.txt"], UNPACK: ["素材/内容.zip"]}
HASH = "aabbccdd" * 8
ZIP = "成果/packed-job-1.zip"
DIRECTORY = "成果/unpacked-job-1"
VALID = {
    DIGEST: dict(sha256=HASH, bytes=1025),
    PACK: dict(path=ZIP, bytes=1536),
    UNPACK: dict(path=DIRECTORY, files=3, bytes=4096),
}


def archived_code():
    """Only pure parsers and receipt handling, never the original entry point."""
    raw = pc.SOURCE.read_bytes()
    if pc.SOURCE.is_symlink() or hashlib.sha256(raw).hexdigest() != pc.DIGEST:
        raise ValueError("unexpected pc source")
    functions = set("""
        safe parse fail_usage name_ok rel_ok windows_file_ok cmd_run job_action
        run_file follow_job job_line script_failed human_size archive_summary output_summary
    """.split())
    constants = {"_UNSAFE", "_BAD_NAME", "JOB_STATES", "OUTPUT_TASKS", "IMAGE_PARAMS"}
    nodes = []
    for node in ast.parse(raw, filename=str(pc.SOURCE)).body:
        if isinstance(node, ast.FunctionDef) and node.name in functions:
            if node.decorator_list:
                raise ValueError(node.name)
            functions.remove(node.name)
        elif (isinstance(node, ast.Assign) and len(node.targets) == 1
              and isinstance(node.targets[0], ast.Name) and node.targets[0].id in constants):
            constants.remove(node.targets[0].id)
        else:
            continue
        if any(isinstance(sub, (ast.Import, ast.ImportFrom)) for sub in ast.walk(node)):
            raise ValueError("unexpected archive import")
        nodes.append(node)
    if functions or constants:
        raise ValueError((functions, constants))
    return compile(ast.Module(body=nodes, type_ignores=[]), str(pc.SOURCE), "exec")


def reference(code, case):
    args = case["args"]
    if args[0] == "--json":
        args = args[1:]
    replies = [json.loads(frame) for frame in case["frames"]]
    if any(row["task"] not in RESULT for row in replies):
        raise ValueError("unsupported receipt")
    pending = iter(replies)
    out, err = io.StringIO(), io.StringIO()

    def submit(task, inputs, sent):
        if task not in RESULT or sent or inputs[:len(INPUT[task])] != INPUT[task]:
            raise ValueError("unexpected synthetic submission")
        return next(pending)

    def ask(action, body):
        if action not in ("wait", "cancel") or body != {"id": "job-1"}:
            raise ValueError("unexpected fixture query")
        return next(pending)

    env = dict(
        __builtins__={n: getattr(builtins, n) for n in pc.BUILTINS.split()},
        print=lambda *a, file=out, **kw: print(*a, file=file, **kw),
        Failed=pc.Failed, Offline=ConnectionError, re=re, sys=SimpleNamespace(stderr=err),
        time=SimpleNamespace(sleep=lambda _: None), submit_fixed_task=submit,
        ask=ask, across_stations=lambda operation: operation(),
    )
    exec(code, env)
    if args[0] == "run" and args[1] in RESULT:
        status = env["cmd_run"](args[1:])
    elif args[0] in ("wait", "cancel") and args[1:] == ["job-1"]:
        status = env["job_action"](args[0], args[1:])
    else:
        raise ValueError("unsupported fixture command")
    if next(pending, None) is not None:
        raise ValueError(("unused fixture frames", case))
    result = dict(exit=status, out=out.getvalue(), err=err.getvalue())
    if case["mode"] == "json":
        # No archive JSON switch for these jobs. Use the original decision
        # and the exact final synthetic object, including failed statuses.
        result["out"] = None if result["err"] else replies[-1]
    if case["mode"] == "stricter":
        if status != 0 or result["err"] or not result["out"]:
            raise ValueError(("unexpected archived rejection", case, result))
        result = dict(exit=1, out="", err=case["reason"] + "\n")
    return result


def encode(body):
    return json.dumps(body, ensure_ascii=False, separators=(",", ":"))


def frame(task, state="done", **fields):
    return encode(dict(id="job-1", task=task, state=state, **fields))


def finished(task, **values):
    return frame(task, **{RESULT[task]: dict(VALID[task], **values)})


def sample(group, args, *frames, reason=""):
    mode = "stricter" if reason else ("json" if args[0] == "--json" else "text")
    return dict(group=group, mode=mode, args=args, frames=frames, reason=reason)


def cases():
    wait = ["wait", "job-1"]
    cancel = ["cancel", "job-1"]
    for task, key in RESULT.items():
        run = ["run", task, *INPUT[task]]
        final = finished(task)
        queued = frame(task, "queued")
        active = frame(task, "running", step="处理中", message="第\t1\u202e项")
        for args in (run, wait, cancel, run + ["--bg"]):
            yield sample("complete", args, final)
            yield sample("complete", ["--json", *args], final)
        yield sample("progress", run, queued, final)
        yield sample("progress", wait, active, final)
        yield sample("progress", run, active, active, final)
        yield sample("progress", ["--json", *run], queued, final)
        yield sample("progress", ["--json", *wait], active, final)
        yield sample("progress", cancel, frame(task, "cancelling"))
        for state in ("queued", "running", "failed", "cancelled"):
            row = frame(task, state, message="内容\n可见\u0080")
            yield sample("background", run + ["--bg"], row)
            yield sample("background", ["--json", *run, "--bg"], row)
            if state in ("failed", "cancelled"):
                yield sample("failure", run, row)
                yield sample("failure", wait, row)
                yield sample("failure", ["--json", *run], row)
                yield sample("failure", ["--json", *wait], row)
        # Numeric boundaries include zero and the different inclusive limits.
        sizes = (0, 1, 1023, 1024, 1536, 1 << 20, (1 << 30) - 1, 1 << 30,
                 (1 << 30) + 1, (4 << 30) - 1, 4 << 30, (4 << 30) + 1)
        for size in sizes:
            yield sample("bytes", wait, finished(task, bytes=size))
        for value in (None, True, -1, 1.0, "0"):
            yield sample("bytes", run + ["--bg"], finished(task, bytes=value))
        for invalid in (None, {}, [], "x", False):
            yield sample("missing", wait, frame(task, **{key: invalid}))
        for field in VALID[task]:
            missing = {k: v for k, v in VALID[task].items() if k != field}
            yield sample("missing", wait, frame(task, **{key: missing}))
        yield sample("missing", run, frame(task))
        yield sample("missing", ["--json", *run], queued, frame(task))
        yield sample("missing", cancel, frame(task))
        yield sample("identity", wait, final.replace('"job-1"', '"other"'))
        yield sample("identity", run, queued, finished(PACK if task != PACK else DIGEST))

        # Python uses the last duplicate member and ignores additional fields.
        # Preserve raw frame strings: parsing and re-encoding loses duplicates.
        bad_result = {
            DIGEST: "算力站返回的 SHA-256 或文件大小不正确",
            PACK: "算力站返回的文件路径或大小不正确",
            UNPACK: "算力站返回的解包目录或文件数、大小不正确",
        }[task]
        for extra in ('"bytes":-1,', '"Bytes":5,', '"unexpected":1,'):
            yield sample("nested-keys", wait, final.replace('"bytes":', extra + '"bytes":'), reason=bad_result)
        for extra in ('"id":"other",', '"TASK":"other",', '"unexpected":1,'):
            yield sample("job-keys", wait, "{" + extra + final[1:], reason="算力站回复格式无效")

    for count in (0, 1, 2048, 2049, -1, True, None, "1", 1.5):
        yield sample("files", wait, finished(UNPACK, files=count))
    for task in (PACK, UNPACK):
        path = VALID[task]["path"]
        for wrong in (path + "/", path.replace("成果", "素材"), path.replace("job-1", "job-2"),
                      path.upper(), "../other", "", None, 0):
            yield sample("path", wait, finished(task, path=wrong))
    for sha in (None, "", HASH.upper(), HASH[:-1], HASH + "0", "z" * 64, 42):
        yield sample("digest", wait, finished(DIGEST, sha256=sha))
    for sha in (HASH, HASH.upper(), "b" * 64):
        run = ["run", DIGEST, *INPUT[DIGEST], sha]
        done = finished(DIGEST)
        running = frame(DIGEST, "running")
        yield sample("expected-digest", run, done)
        yield sample("expected-digest", run, running, done)
        yield sample("expected-digest", run + ["--bg"], done)
        yield sample("expected-digest", ["--json", *run], running, done)


def go_results(rows, go):
    package = pc.ROOT / "cmd/pc"
    env = dict(os.environ, GOENV="off", GOWORK="off", GOTOOLCHAIN="local",
               GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTELEMETRY="off", CGO_ENABLED="0", GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="pc-fixed-receipts-") as name:
        work = Path(name)
        inputs = work / "receipts.json"
        inputs.write_text(encode([dict(args=x["args"], frames=x["frames"]) for x in rows]), encoding="utf-8")
        env["PC_FIXED_RECEIPTS"] = str(inputs)
        overlay = work / "overlay.json"
        filename = "fixed_receipt_compare_test.go"
        overlay.write_text(json.dumps({"Replace": {
            str(package / filename): str(package / "testdata" / filename),
        }}), encoding="utf-8")
        proc = subprocess.run(
            [go, "test", "-overlay", str(overlay), "-count=1", "-v", "-run",
             "^TestPCFixedReceiptCompare$", "./cmd/pc"],
            cwd=pc.ROOT, env=env, stdin=subprocess.DEVNULL, stdout=subprocess.PIPE,
            stderr=subprocess.STDOUT, encoding="utf-8", timeout=210,
        )
        if proc.returncode:
            raise RuntimeError(proc.stdout[-3000:])
    actual = []
    marker = "PC_FIXED_RECEIPT "
    for line in proc.stdout.split("\n"):
        if marker not in line:
            continue
        result = json.loads(line.partition(marker)[2])
        if result.pop("index") != len(actual):
            raise ValueError("out of order receipt")
        if rows[len(actual)]["mode"] == "json":
            text = result["out"]
            if text and (not text.endswith("\n") or text.count("\n") != 1):
                raise ValueError(("unexpected JSON output", text[:200]))
            result["out"] = json.loads(text) if text else None
            if text and not isinstance(result["out"], dict):
                raise ValueError("expected a receipt object or empty stdout")
        actual.append(result)
    if len(actual) != len(rows):
        raise ValueError(("fixture count", len(rows), len(actual)))
    return actual


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--go", default="go")
    args = parser.parse_args()
    samples = list(cases())
    code = archived_code()
    expected = [reference(code, row) for row in samples]
    actual = go_results(samples, args.go)
    failures = []
    for index, (want, got) in enumerate(zip(expected, actual)):
        # Structural JSON comparison also distinguishes booleans from integers.
        if json.dumps(want, sort_keys=True) != json.dumps(got, sort_keys=True):
            failures.append((index, samples[index]["group"], want, got))
    for item in failures[:5]:
        print(encode(item)[:1000], file=sys.stderr)
    print(json.dumps(dict(total=len(samples), groups=Counter(x["group"] for x in samples),
                          modes=Counter(x["mode"] for x in samples),
                          unexpected_differences=len(failures)), sort_keys=True), flush=True)
    if failures:
        raise SystemExit(1)


if __name__ == "__main__":
    main()
