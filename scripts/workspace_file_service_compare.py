"""Compare eight synthetic file-service receipts with the archived startup rules."""

import argparse
from contextlib import nullcontext
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
from types import SimpleNamespace

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from workspace_compute_status_compare import ROOT, check, selected
from workspace_file_unit_compare import expression, literal_field, return_expr
from workspace_files_list_compare import reference as files_reference
from workspace_record_status_compare import records


# Return value of the optional files.start call, followed by the later status
# observation. A successful start is neither necessary nor sufficient to prove
# that the unit still runs and accepts connections at the observation point.
CASES = (
    (False, "failed", "failed", True, False),
    (False, "inactive", "dead", False, True),
    (False, "unknown", "unknown", False, False),
    (True, "active", "running", True, False),
    (True, "active", "running", False, True),
    (True, "failed", "failed", True, True),
    (False, "active", "running", True, True),
    (True, "active", "running", True, True),
)


def reference():
    # Extract just two reviewed return expressions. No original file service,
    # grant or account preparation, service manager or listener probe is used.
    returned = return_expr("files.py", "status")
    unit = expression(literal_field(returned, "unit"), """{
        "name": info["filesUnit"],
        "active": unit_state.get("ActiveState") or "unknown",
        "sub": unit_state.get("SubState") or "unknown",
        "present": bool(ctx.files.is_regular_file(config.SYSTEMD_DIR + "/" + info["filesUnit"]))
    }""")
    ok = expression(literal_field(returned, "ok"), "bool(active and listening)")
    cfg = selected("config.py", "SYSTEMD_DIR")
    cfg.PORT_MIN, cfg.PORT_MAX = 6768, 6775
    rows = records()
    name = files_reference()(rows)["workspaces"][0]["files"]["unit"]["name"]
    check(name == "ws01-files.service", "unexpected unit")
    row = dict(rows["ws01"], state="stopped")
    log = []

    def set_state(ws_id, state):
        check(ws_id == "ws01", "cross-workspace state")
        row["state"] = state
        log.append(state)

    def lock(store, ws_id, state, admit):
        admit()
        set_state(ws_id, state)
        return nullcontext()

    ctx = SimpleNamespace(store=SimpleNamespace(get=lambda key: row, set_state=set_state))
    files = SimpleNamespace()
    # All effectful dependencies of the selected dispatcher are inert memory
    # stubs. The original module, CLI, lock, service code and runner are absent.
    lifecycle = selected(
        "lifecycle.py", "start _has_desktop component_on _is_simple_running",
        config=cfg, derive=lambda key: dict(units=(None, "main", None)), locked_work=lock,
        _capacity_ok=lambda *a: log.append("admit"), role=SimpleNamespace(is_comm=lambda record: False),
        _start_steps=lambda *a, **kw: log.append("main"), files=files,
        orcalink=SimpleNamespace(ensure_forwarder=lambda *a: log.append("forwarder")),
        openports=SimpleNamespace(reconcile=lambda *a, **kw: log.append("ports")))

    def observe(start_result, sample):
        log.clear()

        def start(*args):
            log.append("files")
            return start_result

        def present(path):
            check(path == cfg.SYSTEMD_DIR + "/" + name, "wrong file sample")
            return sample["present"]

        files.start = start
        result = lifecycle.start(SimpleNamespace(ws_id="ws01"), ctx)
        check(log == ["admit", "starting", "main", "files", "forwarder", "ports", "running"], log)
        shown = dict(ActiveState=sample["active"], SubState=sample["sub"])
        env = dict(__builtins__={"bool": bool}, config=cfg, info=dict(filesUnit=name), unit_state=shown,
                   ctx=SimpleNamespace(files=SimpleNamespace(is_regular_file=present)),
                   active=lifecycle._is_simple_running(shown), listening=[1] if sample["listening"] else [])
        return dict(result, files=dict(unit=eval(unit, env), ok=eval(ok, env)))
    return observe


def exercise():
    observe = reference()
    expected, inputs = [], []
    for start_result, active, sub, present, listening in CASES:
        files = dict(active=active, sub=sub, present=present, listening=listening)
        inputs.append(dict(files=files))
        expected.append(observe(start_result, files))
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="file-service-") as tmp:
        binary = Path(tmp).resolve() / ("observe.exe" if os.name == "nt" else "observe")
        subprocess.run(["go", "build", "-o", binary, "./workspace/testdata/file_service"],
                       cwd=ROOT, env=env, stdin=subprocess.DEVNULL, check=True)
        proc = subprocess.run([binary], cwd=tmp, input=json.dumps(inputs).encode(), timeout=15,
                              capture_output=True, check=True)
        actual = [json.loads(line) for line in proc.stdout.splitlines()]
        check(not proc.stderr and json.dumps(actual, sort_keys=True) == json.dumps(expected, sort_keys=True),
              "file service comparison failed")
    return dict(starts=len(actual), already_running=len(actual) - 1,
                original_false=sum(not case[0] for case in CASES),
                files_ok=[item["files"]["ok"] for item in actual])


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise()
    print(json.dumps(result) if args.json else
          f"文件服务对照通过。启动 {result['starts']} 次，其中运行中重试 {result['already_running']} 次。")
