"""Execute each documented panel request against a fresh local station."""

import argparse
from contextlib import redirect_stdout
import hashlib
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tempfile

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from demo import build
from panel_evidence import check_manifest

TABLE = Path(__file__).resolve().parents[1] / "docs" / "PANEL.md"
WORKSPACES = "/api/workspaces"
ROW = re.compile(r"^\| (GET|POST) `([^`]+)` \| (无|`[^`]+`) \|")
TWO_STEPS = {
    "link", "pairing", "orcalink", "filelink", "compute/tiers",
    "compute/disconnect", "compute/mode",
}


def panel(method, path, body=None):
    request = {"method": method, "path": path}
    if body is not None:
        request["body"] = body
    return {"op": "panel-api", "api": request}


def admin(argv, payload):
    return {"op": "admin", "admin": {"argv": argv, "payload": payload}}


def example(method, path, body):
    """Prepare prerequisites without changing the request in the table."""
    events = []
    target = "ws01"
    action = path.removeprefix(WORKSPACES + "/:id/")
    if action in ("wxbridge-mode", "orcalink", "filelink", "contacts"):
        target = "ws02"
    if action in ("egress", "egress/test", "egress/clear", "start", "identity", "identity/clear", "resources"):
        events.append(panel("POST", WORKSPACES + "/ws01/stop"))
    if action == "identity/clear":
        identity = {"timezone": "Asia/Shanghai", "locale": "zh_CN.UTF-8", "screen": "1440x900"}
        events.append(panel("POST", WORKSPACES + "/ws01/identity", identity))
    if action == "destroy":
        events.append(panel("POST", WORKSPACES, {"name": "研发", "role": "work"}))
        target = "ws03"
    if action in ("provision", "setup"):
        events.append(admin(["allocate"], {"role": "work"}))
        target = "ws03"
        if action == "setup":
            events.append(panel("POST", WORKSPACES + "/ws03/provision"))
    if path == "/api/orca-runtime/update":
        events.append(admin(["orca-runtime", "status"], {
            "latest": "1.4.297", "installed": "1.4.249-1",
            "sha256": hashlib.sha256(b"synthetic").hexdigest(),
        }))
    if path in {"/api/mihomo/" + key for key in ("update", "remove", "default", "test", "refresh")}:
        src = {"kind": "manual", "name": "示例甲"}
        if path.endswith("/refresh"):
            src = {"kind": "subscription", "name": "示例甲", "nodes": [{"name": "节点甲"}]}
        events.append(admin(["mihomo", "add"], src))
    if action in ("egress/test", "egress/clear"):
        events.append(panel("POST", WORKSPACES + "/ws01/egress", {"mode": "follow"}))
    events.append(panel(method, path.replace(":id", target), body))
    if path == WORKSPACES:
        expected = (202, 4) if method == "POST" else (200, 0)
    elif action in ("tunnel", "rdp-tunnel", "novnc-tunnel", "/api/client-script", "/api/server-address"):
        expected = (200, 0)
    else:
        expected = (200, 2 if action in TWO_STEPS else 1)
    return events, expected


def requests(text):
    examples = {}
    for line in text.splitlines():
        match = ROW.match(line)
        if not match:
            continue
        method, path, raw = match.groups()
        if path.startswith("W"):
            path = WORKSPACES + "/:id" + path[1:]
        key = method, path
        if key in examples:
            raise ValueError(f"重复的示例 {method} {path}")
        body = None if raw == "无" else json.loads(raw[1:-1])
        examples[key] = body
    return examples


def exercise(binary, folder, examples=None):
    runs = {}
    if examples is None:
        examples = requests(TABLE.read_text(encoding="utf-8"))
    for key, body in examples.items():
        method, path = key
        events, expected = example(method, path, body)
        stream = b"".join(json.dumps(q).encode("ascii") + b"\n" for q in events)
        proc = subprocess.run(
            [binary, "-offline-zones"], cwd=folder, input=stream,
            stdout=subprocess.PIPE, check=True, timeout=20,
        )
        replies = [json.loads(row) for row in proc.stdout.splitlines()]
        if len(replies) != len(events):
            raise RuntimeError(f"{method} {path} 回执条数异常")
        for n, (q, reply) in enumerate(zip(events, replies), 1):
            if reply.get("action") != q["op"] or reply.get("ok") is not True:
                raise RuntimeError(f"{method} {path} 第 {n} 个事件未成功，错误码 {reply.get('code')}")
        data = replies[-1]
        result = data.get("status"), data.get("completed")
        if result != expected:
            raise RuntimeError(f"{method} {path} 期望 {expected}，实际 {result}")
        runs[key] = {"status": result[0], "steps": result[1], "ok": True}
    if len(runs) != 47:
        raise ValueError(f"文档应包含 47 个不同示例，读到 {len(runs)} 个")
    return runs


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--deployment", type=Path, help="optional saved opt/workspace-mgr directory")
    parser.add_argument("--manifest-only", action="store_true", help="compare the documented route set without running Go")
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()
    try:
        examples = requests(TABLE.read_text(encoding="utf-8"))
        result = check_manifest(examples, args.deployment)
    except ValueError as exc:
        parser.error(str(exc))
    result["exercised"] = 0
    if not args.manifest_only:
        with tempfile.TemporaryDirectory(prefix="panel-examples-") as folder:
            binary = Path(folder).resolve() / ("station.exe" if os.name == "nt" else "station")
            with redirect_stdout(sys.stderr):
                build(binary)
            runs = exercise(binary, folder, examples)
        result["exercised"] = len(runs)
        result["steps"] = sum(r["steps"] for r in runs.values())
        result["accepted"] = sum(r["status"] == 202 for r in runs.values())
    if args.json:
        print(json.dumps(result, ensure_ascii=False, sort_keys=True))
    else:
        print(f"40 条原版路由和 7 条扩展示例均已核对。已回放 {result['exercised']} 个示例。")
        if args.deployment:
            print("已静态核对两份原部署打包文件。")


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    main()
