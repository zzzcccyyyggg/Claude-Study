"""Compare closed former targets in read-only copied inventories with archived selectors."""

import argparse
from copy import deepcopy
import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from workspace_compute_status_compare import LIMITS, ROOT, check, selected, snapshot
from workspace_files_list_compare import reference as files_reference
from workspace_host_status_compare import reference as host_reference
from workspace_installed_profile_compare import fixture
from workspace_record_status_compare import SCOPE, STATE, write


def original_channels():
    cfg = selected("config.py", "IDS ROLE_WORK ROLE_COMM ROLES CONTACT_MAX_CHARS", tuple=tuple, range=range)
    state = selected("state.py", "_role_fields _link_fields _xfer_fields", config=cfg, ord=ord)

    def read(row):
        role, target, contact = state._role_fields("ws02", row)
        check((role, target, contact) == ("comm", "ws01", row["contact"]), "unexpected archived assignment")
        return state._link_fields(role, row), state._xfer_fields(role, row)

    return read


def prepare(root, group, retired=True):
    base = group * 1000
    limits = (b"COMM=private,group\nCOMPUTE=task\nCOMPUTE_STATIONS=2\nMAX_RUNNING=3\nMAX_SHARED=1\n"
              + f"RESERVED_PORTS={6775 + base}\n".encode())
    rows = fixture(root, limits, group)
    rows["ws03"] = dict(rows["ws01"], user="live_work", memoryMB=4096, port=6770 + base)
    if retired:
        # Only the retained former target still uses its old group.
        rows["ws01"].update(state="destroyed", homeKept=True, port=6768)
    rows["ws02"].update(state="stopped", link=dict(enabled=False, paired=False), xfer=dict(enabled=False, keyed=False))
    write(root, STATE, dict(version=1, workspaces=rows))
    return rows


def compare(binary, station=None):
    work = binary.parent
    roles, files, host = original_channels(), files_reference(), host_reference()
    report = dict(scope=SCOPE, queries=0, archived=0, rejected=0, station_calls=0, roundtrips=0)
    commands = ("files-list", "host-status")

    def query(root, command, expected=None):
        before = snapshot(root)
        result = subprocess.run([binary, "--offline-root", root, "--", *command.split()], cwd=work,
                                stdin=subprocess.DEVNULL, capture_output=True, timeout=15)
        check(before == snapshot(root), (root.name, command, "source changed"))
        check(not result.stderr and len(result.stdout.splitlines()) == 1, (root.name, command, result.returncode))
        reply = json.loads(result.stdout)
        report["queries"] += 1
        if expected is None:
            check(result.returncode == 6 and reply["ok"] is False and reply["code"] == 6
                  and set(reply) == {"ok", "code", "step", "message"}, (root.name, command, reply))
            report["rejected"] += 1
            return
        check(result.returncode == 0 and json.dumps(reply, sort_keys=True)
              == json.dumps(dict(ok=True, data=expected), sort_keys=True), (root.name, command, reply, expected))
        report["archived"] += 1

    def summaries(root, group):
        contents = snapshot(root)
        rows = json.loads(contents[Path(STATE)][1])["workspaces"]
        comm = rows["ws02"]
        check(roles(comm) == (comm["link"], comm["xfer"]), "archived role/channel readers disagree")
        listed, view = files(rows), host(rows, contents[Path(LIMITS)][1], group, b"", None)
        query(root, "files-list", listed)
        query(root, "host-status", view)
        return [item["id"] for item in listed["workspaces"]], view["capacity"]

    for group in (0, 1):
        root = work / f"retained-{group}"
        rows = prepare(root, group)
        ids, cap = summaries(root, group)
        check(ids == ["ws02", "ws03"] and cap["memCommittedMB"] == 4096
              and cap["reservedPorts"] == [6775 + 1000 * group], (ids, cap))

    # Derive each rejected copy from the same explicit, closed association.
    source = work / "retained-0"
    rows = json.loads((source / STATE).read_bytes())["workspaces"]
    for command in ("status ws03", "wxbridge-status ws02", "compute status ws03"):
        query(source, command)
    for name in ("unknown", "destroying", "no-proof", "missing-link", "null-xfer", "open-link", "open-xfer"):
        changed = deepcopy(rows)
        if name == "unknown":
            del changed["ws01"]
        elif name == "destroying":
            changed["ws01"]["state"] = "destroying"
        elif name == "no-proof":
            del changed["ws01"]["homeKept"]
        elif name == "missing-link":
            del changed["ws02"]["link"]
        elif name == "null-xfer":
            changed["ws02"]["xfer"] = None
        elif name == "open-link":
            changed["ws02"]["link"]["enabled"] = True
        else:
            changed["ws02"]["xfer"]["enabled"] = True
        if name in ("missing-link", "null-xfer"):
            # Archived normalization defaults these to off. Offline summaries
            # require explicit evidence for both channels on a former target.
            check(roles(changed["ws02"]) == roles(rows["ws02"]), name)
        write(source, STATE, dict(version=1, workspaces=changed))
        for command in commands:
            query(source, command)
    write(source, STATE, dict(version=1, workspaces=rows))
    for marker in ("study/host.json", "study/session.bin"):
        write(source, marker, b"synthetic marker")
        for command in commands:
            query(source, command)
        (source / marker).unlink()
    summaries(source, 0)

    if station:
        def transfer(action, src, dest, reject=False):
            before = snapshot(src)
            proc = subprocess.run([station, "-offline-host-" + action, src, dest], cwd=work,
                                  stdin=subprocess.DEVNULL, capture_output=True, timeout=30)
            check(before == snapshot(src), (action, "station modified source"))
            report["station_calls"] += 1
            if reject:
                check(proc.returncode == 1 and not proc.stdout and proc.stderr and not dest.exists(),
                      "unexpected import of detached records")
                return
            check(proc.returncode == 0 and not proc.stderr, (action, proc.returncode, proc.stderr[:100]))
            reply = json.loads(proc.stdout)
            check(reply["action"] == "host-" + action and not reply["history"] and reply["files"] > 0, reply)
            return reply["files"]

        transfer("import", source, work / "forbidden", reject=True)
        live, store, indexed = work / "current", work / "store", work / "indexed"
        prepare(live, 0, retired=False)
        before = summaries(live, 0)
        check(before[0] == ["ws01", "ws02", "ws03"] and before[1]["memCommittedMB"] == 10240, before)
        transfer("import", live, store)
        count = transfer("export", store, indexed)
        check((indexed / "study/host.json").is_file() and summaries(indexed, 0) == before, "indexed control")
        check(transfer("import", indexed, work / "reopened") == count, "indexed copy changed")
        report["roundtrips"] = 1
        # A real index must still disable the exception after a state change.
        write(indexed, STATE, dict(version=1, workspaces=rows))
        for command in commands:
            query(indexed, command)
        transfer("import", indexed, work / "forbidden-index", reject=True)
    return report


def exercise(roundtrip=False):
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="workspace-retired-summary-") as tmp:
        def build(name):
            binary = Path(tmp).resolve() / (name + (".exe" if os.name == "nt" else ""))
            subprocess.run(["go", "build", "-o", binary, "./cmd/" + name], cwd=ROOT, env=env, check=True)
            return binary

        return compare(build("workspace-ctl"), build("station") if roundtrip else None)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    parser.add_argument("--roundtrip", action="store_true", help="also check station rejection and a live-record control")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise(args.roundtrip)
    print(json.dumps(result) if args.json else
          f"保留目录拆除记录对照通过，{result['archived']} 次原函数对照，{result['rejected']} 次查询拒绝，"
          f"{result['station_calls']} 次站端调用。")
