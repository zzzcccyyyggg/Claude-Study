"""Compare mixed limits.conf with archived resource readers, task writes and offline station reopens."""

import argparse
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
from workspace_compute_status_compare import LIMITS, PUBLISHED, ROOT, check, selected, snapshot
from workspace_record_status_compare import STATE, records, write
from workspace_task_policy_compare import CHOICE, ENABLED, LOCAL, OFF, ON, POLICY, REGISTRY, reference as task_reference


KEYS = ("MAX_RUNNING", "MAX_SHARED", "HOST_RESERVE_MB", "RESERVED_PORTS")


def reference():
    cfg = selected("config.py", "ETC_DIR LIMITS_FILE DEFAULT_MAX_SHARED MAX_SHARED_LIMIT HOST_RESERVE_MB "
                   "PORT_GROUPS PORT_GROUP_STEP _BASE_PORT_MIN _BASE_PORT_MAX _BASE_MGMT_PORT group_ports")
    host = selected("hoststatus.py", "MAX_RUNNING_RE MAX_SHARED_LINE_RE MAX_SHARED_RE RESERVED_PORTS_RE "
                    "read_max_running read_max_shared read_reserved_ports", config=cfg, re=re)
    mem = selected("resources.py", "_RESERVE_LINE_RE _RESERVE_RE RESERVE_MAX_MB reserve_mb", config=cfg, re=re)

    def read(raw, group):
        cfg.PORT_MIN, cfg.PORT_MAX, _ = cfg.group_ports(group)

        def read_text(path):
            check(path == cfg.LIMITS_FILE, "unexpected archived read")
            # runner.py decodes bytes directly. Do not translate CRLF before matching.
            return raw.decode("utf-8")

        files = SimpleNamespace(read_text=read_text)
        ports = host.read_reserved_ports(files)
        return (host.read_max_running(files), host.read_max_shared(files), mem.reserve_mb(files),
                None if ports is None else sorted(ports))

    return read


def cases():
    # Explicit expected values pin both the archived defaults and the intentionally
    # stricter offline treatment of ambiguous or unsupported input.
    yield "omitted", ENABLED, 0, (None, 1, 768, []), "ok"
    yield "zero-empty", ENABLED + "MAX_RUNNING=0\nMAX_SHARED=0\nHOST_RESERVE_MB=0\nRESERVED_PORTS=\n", \
        0, (0, 0, 0, []), "ok"
    yield "interleaved", ("MAX_SHARED=02\nCOMM=private,group\nRESERVED_PORTS=6775, 6771\n"
                          "COMPUTE=task\n MAX_RUNNING = 03 \nHOST_RESERVE_MB=02048\n"
                          "COMPUTE_STATIONS=2\nRESERVED_PORTS=\nRESERVED_PORTS=6771,6773"), \
        0, (3, 2, 2048, [6771, 6773, 6775]), "ok"
    yield "maxima", ENABLED + "MAX_RUNNING=99\nMAX_SHARED=8\nHOST_RESERVE_MB=65536\nRESERVED_PORTS=6775\n", \
        0, (99, 8, 65536, [6775]), "ok"
    yield "crlf-running-ports", ENABLED + "MAX_RUNNING=99\r\nRESERVED_PORTS=6773\r\n", \
        0, (99, 1, 768, [6773]), "ok"
    yield "group-one", ENABLED + "RESERVED_PORTS=7775,7771\nMAX_SHARED=01\n", 1, (None, 1, 768, [7771, 7775]), "ok"
    for name, extra, index in (
        ("crlf-shared", "MAX_SHARED=2\r\n", 1),
        ("crlf-reserve", "HOST_RESERVE_MB=2048\r\n", 2),
        ("empty-running", "MAX_RUNNING=\n", 0),
        ("empty-shared", "MAX_SHARED=\n", 1),
        ("empty-reserve", "HOST_RESERVE_MB=\n", 2),
        ("bad-running", "MAX_RUNNING=100\n", 0),
        ("bad-shared", "MAX_SHARED=9\n", 1),
        ("bad-reserve", "HOST_RESERVE_MB=65537\n", 2),
        ("duplicate-reserve", "HOST_RESERVE_MB=0\nHOST_RESERVE_MB=1\n", 2),
        ("empty-port-token", "RESERVED_PORTS=6773,,6774\n", 3),
        ("nondecimal-port", "RESERVED_PORTS=677x\n", 3),
        ("outside-group", "RESERVED_PORTS=7771\n", 3),
        ("mixed-groups", "RESERVED_PORTS=6775\nRESERVED_PORTS=7771\n", 3),
    ):
        values = [3, 1, 768, []]
        values[index] = None
        yield name, ENABLED + ("" if index == 0 else "MAX_RUNNING=3\n") + extra, 0, tuple(values), "invalid"
    for name, extra, values in (
        ("duplicate-running", "MAX_RUNNING=3\nMAX_RUNNING=4\n", (3, 1, 768, [])),
        ("duplicate-shared", "MAX_SHARED=2\nMAX_SHARED=4\n", (None, 2, 768, [])),
        ("malformed-then-valid", "HOST_RESERVE_MB=x\nHOST_RESERVE_MB=0\n", (None, 1, 0, [])),
        ("unknown-key", "OTHER=1\n", (None, 1, 768, [])),
    ):
        yield name, ENABLED + extra, 0, values, "stricter"


def canonical(text, values):
    # This ordering, deduplication and LF normalization belong to the offline
    # exporter. The archived readers have no equivalent export operation.
    present = {line.partition("=")[0].strip() for line in text.splitlines()}
    result = ENABLED
    for key, value in zip(KEYS, values):
        if key in present:
            if key == "RESERVED_PORTS":
                value = ",".join(map(str, value))
            result += f"{key}={value}\n"
    return result.encode()


def fixture(source, raw, group):
    rows = records()
    for row in rows.values():
        row["port"] += group * 1000
    write(source, STATE, dict(version=1, workspaces=rows))
    write(source, LIMITS, raw)
    control = "etc/workspace-mgr/wxbridge/ws02/"
    write(source, control + "contacts.json", dict(contacts=[dict(name=rows["ws02"]["contact"], agent="claude")]))
    write(source, control + "target-home", b"/home/lab_work\n")
    return rows


def compare(binary, station=None):
    resources, set_tiers = reference(), task_reference()
    summary = dict(archived_cases=0, policy_writes=0, invalid=[], stricter=[],
                   compute_calls=0, station_calls=0, host_status=0, roundtrips={})

    def run(args, body="", code=0):
        result = subprocess.run(args, cwd=binary.parent, input=body.encode(), capture_output=True, timeout=30)
        key = "compute_calls" if args[0] == binary else "station_calls"
        summary[key] += 1
        check(result.returncode == code, (name, args[1], code, result.returncode, result.stderr[:256]))
        if code == 1:
            check(not result.stdout and result.stderr.strip(), (name, "expected rejected import"))
            return
        check(not result.stderr and len(result.stdout.splitlines()) == 1, (name, args[1], "response"))
        return json.loads(result.stdout)

    def ctl(root, action, body="", code=0):
        return run([binary, "--offline-root", root, "--", "compute", action, "ws01"], body, code)

    def verify_policy(root, tiers):
        before = snapshot(root)
        response = ctl(root, "status")
        data = response["data"]
        check(response["ok"] and data["server"] == ["task"] and data["set"] == tiers
              and data["maxStations"] == 2 and len(data["stations"]) == 2
              and not any(s["paired"] or s["waiting"] or s["online"] for s in data["stations"]), (name, data))
        check(snapshot(root) == before, (name, "status wrote files"))

    def verify_host(store, values):
        running, shared, reserve, ports = values
        result = run([station, "-offline-zones-store", store], '{"op":"admin","admin":{"argv":["host-status"]}}\n')
        check(result["ok"] and result["action"] == "admin", (name, "host-status"))
        data = result["data"]
        # Only the offline lab supplies a default of four and a simulated 16 GiB.
        capacity = dict(maxRunning=4 if running is None else running, maxShared=shared, memReserveMB=reserve,
                        memAllocatableMB=max(0, 16384 - reserve), reservedPorts=ports)
        check(all(data["capacity"][k] == v for k, v in capacity.items()), (name, capacity, data["capacity"]))
        check(data["features"] == dict(comm=True, private=True, group=True, valid=True,
              compute=dict(enabled=True, tiers=["task"], valid=True, stations=2)), (name, data["features"]))
        summary["host_status"] += 1

    def transfer(action, src, dst):
        info = run([station, "-offline-host-" + action, src, dst])
        check(info["action"] == "host-" + action and info["work"] == "ws01" and info["comm"] == "ws02"
              and info["routes"] == 1 and not info["history"] and info["files"] > 0, (name, info))
        return info["files"]

    def other_files(view):
        return {k: v for k, v in view.items() if v[1] is not None and k != Path(POLICY)}

    for name, text, group, values, kind in cases():
        base = binary.parent / name
        source, store, exported, reopened = (base / key for key in ("source", "store", "export", "again"))
        raw = text.encode()
        rows = fixture(source, raw, group)
        original = resources(raw, group)
        check(original == values, (name, original, values))
        body = OFF if name == "zero-empty" else ON
        # The archived task editor validates COMPUTE independently. Even a bad
        # resource line can produce a write there. The offline editor checks both.
        expected, policy = set_tiers(rows, "ws01", body, text)
        check(expected["ok"] and policy, (name, expected))
        summary["archived_cases"] += 1
        before = snapshot(source)
        actual = ctl(source, "set", body, 0 if kind == "ok" else 3)
        after = snapshot(source)
        check(other_files(before) == other_files(after), (name, "unrelated file changed"))
        if kind != "ok":
            check(not actual["ok"] and actual["code"] == 3 and before.keys() == after.keys(), (name, actual))
            summary[kind].append(name)
            if station:
                run([station, "-offline-host-import", source, store], code=1)
                check(not store.exists() and snapshot(source) == after, (name, "rejected import wrote files"))
            continue
        check(actual == expected and (source / POLICY).read_bytes() == policy, (name, actual, expected))
        check(not any((source / path).exists() for path in (REGISTRY, PUBLISHED, LOCAL, CHOICE)),
              (name, "unexpected station data"))
        summary["policy_writes"] += 1
        tiers = json.loads(policy)["set"]
        verify_policy(source, tiers)
        if not station:
            continue
        count = transfer("import", source, store)
        check(snapshot(source) == after, (name, "import modified source"))
        verify_host(store, original)
        published = transfer("export", store, exported)
        indexed = snapshot(exported)
        exported_limits = (exported / LIMITS).read_bytes()
        check(exported_limits == canonical(text, original) and resources(exported_limits, group) == original,
              (name, "exported resource settings", exported_limits))
        compact = json.dumps(json.loads(policy), sort_keys=True, separators=(",", ":")) + "\n"
        check((exported / POLICY).read_bytes() == compact.encode(), (name, "exported policy bytes"))
        verify_policy(exported, tiers)
        check(Path("study/host.json") in indexed and not ctl(exported, "set", OFF if body == ON else ON, 3)["ok"],
              (name, "indexed edit"))
        imported = transfer("import", exported, reopened)
        check(published == imported and snapshot(exported) == indexed, (name, "indexed export changed"))
        verify_host(reopened, original)
        summary["roundtrips"][name] = [count, published, imported]
    return summary


def exercise(roundtrip=False):
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="workspace-installed-profile-") as tmp:
        def build(name):
            binary = Path(tmp).resolve() / (name + (".exe" if os.name == "nt" else ""))
            subprocess.run(["go", "build", "-o", binary, "./cmd/" + name], cwd=ROOT, env=env, check=True)
            return binary

        return compare(build("workspace-ctl"), build("station") if roundtrip else None)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    parser.add_argument("--roundtrip", action="store_true", help="check host import, status, export and indexed reopen")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise(args.roundtrip)
    print(json.dumps(result) if args.json else
          f"混合配置对照通过，共 {result['archived_cases']} 项，资源读取无效 {len(result['invalid'])} 项，"
          f"离线额外拒绝 {len(result['stricter'])} 项，站端往返 {len(result['roundtrips'])} 项。")
