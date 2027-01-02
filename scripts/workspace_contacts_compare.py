"""Compare offline set-contacts with the archived roster parser and file format."""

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
from workspace_compute_status_compare import LIMITS, ROOT, check, selected, snapshot
from workspace_record_status_compare import STATE, records, write


CONTROL = "etc/workspace-mgr/wxbridge/ws02/"
ROSTER = CONTROL + "contacts.json"
HOME = CONTROL + "target-home"
MODE = CONTROL + "mode.json"


class Rejected(Exception):
    pass


def reference():
    # selected checks the archive manifest before compiling the named pure
    # functions. Never load contacts.set_contacts, role.sync_control or a store.
    codes = selected("errors.py", "USAGE PRECONDITION")
    cfg = selected("config.py", "CONTACTS_MAX CONTACT_AGENTS CONTACT_MODEL_RE CONTACT_EFFORTS "
                   "GROUPS_MAX GROUP_MEMBERS_MAX NAME_BRACKETS CONTACT_MAX_CHARS")
    state = selected("state.py", "valid_contact_name check_contacts no_brackets check_groups",
                     config=cfg, ord=ord, re=re)
    features = selected("features.py", "COMM_LINE_RE PARTS OFF ALL NONE parse describe", re=re)
    contacts = selected("contacts.py", "STEP parse_request check_features current_contacts", config=cfg,
                        features=features, errors=codes, CtlError=Rejected, UsageError=ValueError,
                        check_contacts=state.check_contacts, check_groups=state.check_groups,
                        no_brackets=state.no_brackets, all=all, json=SimpleNamespace(loads=json.loads))
    role = selected("role.py", "contacts_text", json=SimpleNamespace(dumps=json.dumps))

    def project(raw, old, limits):
        try:
            people, rooms = contacts.parse_request(raw.decode("utf-8"))
            profile = features.parse(limits)
            contacts.check_features(profile, old, people, rooms)
        except ValueError as exc:
            return dict(ok=False, code=codes.USAGE, step="参数校验", message=str(exc)), None
        except Rejected as exc:
            code, step, message = exc.args
            return dict(ok=False, code=code, step=step, message=message), None
        change = dict(id="ws02", contacts=people, groups=rooms)
        return dict(ok=True, data=change), role.contacts_text(change, profile).encode("utf-8")

    return project


def payload(body):
    return body if isinstance(body, bytes) else json.dumps(body, ensure_ascii=False).encode("utf-8")


def call(binary, root, raw, code):
    p = subprocess.run([binary, "--offline-root", root, "--", "set-contacts", "ws02"],
                       cwd=binary.parent, input=raw, capture_output=True, timeout=15)
    check(p.returncode == code and not p.stderr and len(p.stdout.splitlines()) == 1,
          ("unexpected set-contacts exit", p.returncode, code))
    return json.loads(p.stdout)


def compare(binary, station=None):
    root = binary.parent / "source"
    rows = records()
    rows["ws02"].update(link=dict(enabled=False, paired=False), xfer=dict(enabled=False, keyed=False))
    write(root, STATE, dict(version=1, workspaces=rows))
    write(root, MODE, dict(mode="manual", seq=7))
    project = reference()
    report = dict(commands=0, archived=0, saved=0, invalid=0, feature_denied=0,
                  stricter=0, station_calls=0)

    def run(name, body, comm="private,group", *, strict=False):
        raw = payload(body)
        limits = f"COMM={comm}\nCOMPUTE=task\nCOMPUTE_STATIONS=3\n"
        write(root, LIMITS, limits.encode())
        before = snapshot(root)
        old = json.loads(before[Path(STATE)][1])["workspaces"]["ws02"]
        if strict:
            code = 2
            report["stricter"] += 1
        else:
            expected, roster = project(raw, old, limits)
            code = expected.get("code", 0)
            report["archived"] += 1
        result = call(binary, root, raw, code)
        report["commands"] += 1
        if strict:
            check(result["ok"] is False and result["code"] == 2 and result["step"] == "参数校验"
                  and "DENIED_MARKER" not in result["message"], name)
        else:
            check(result == expected, (name, "response differs from original"))
        after = snapshot(root)
        # Taking the exclusive local writer lock can touch its parent directory.
        changed = {key for key in set(before) | set(after) if before.get(key) != after.get(key)}
        changed.discard(Path(STATE).parent)
        if code:
            check(not changed, (name, "rejection changed a file"))
            if not strict:
                report["feature_denied" if code == 3 else "invalid"] += 1
            return
        check(changed <= {Path(STATE), Path(CONTROL), Path(ROSTER), Path(HOME)}, (name, "unrelated write"))
        stored = json.loads(after[Path(STATE)][1])["workspaces"]["ws02"]
        data = expected["data"]
        check(stored["contact"] == data["contacts"][0]["name"] and stored["contacts"] == data["contacts"]
              and stored["groups"] == data["groups"] and all(stored[k] == old[k] for k in ("target", "link", "xfer")),
              (name, "saved inventory differs"))
        check(after[Path(ROSTER)][1] == roster and after[Path(HOME)][1] == b"/home/lab_work\n",
              (name, "published text differs"))
        report["saved"] += 1

    master = dict(name="合成甲", model=None, effort=None)
    other = dict(name="合成乙", agent="codex", model="m.1", effort="minimal")
    group = dict(name="合成群", self="助手", members=["甲", "乙"], agent="codex", model=None, effort="ultra")
    people = [master, other]
    full = dict(contacts=people, groups=[group])
    legacy = dict(name=rows["ws02"]["contact"], model=None, effort=None)
    run("legacy_hidden_name", dict(contacts=[legacy], groups=[group]), "group")
    run("nullable", full)
    normalized = json.loads((root / ROSTER).read_bytes())
    run("equivalent", normalized)
    run("private_only", dict(contacts=people[::-1], groups=[group]), "private")
    run("hidden_group_changed", dict(contacts=people[::-1]), "private")
    run("hidden_model_cleared", dict(contacts=[dict(other, model=None), master]), "group")
    run("group_only", dict(contacts=people[::-1], groups=[dict(group, effort=None)]), "group")
    run("absent_groups", dict(contacts=people))
    run("empty_strings", dict(contacts=[dict(master, model="", effort="")], groups=[]))
    run("disabled", full, "off")
    run("bad_profile", full, "private,private")
    run("invalid_before_feature_guard", dict(contacts=[]), "off")

    for name, body in (
        ("empty", b""), ("whitespace", b" \n"), ("truncated", b'{"contacts":'),
        ("not_object", []), ("missing_contacts", dict(groups=[])), ("extra", dict(full, unexpected=1)),
        ("contacts_null", dict(contacts=None)), ("bad_both", dict(contacts=[], groups=None)),
        ("duplicate", dict(contacts=[{"name": "A"}, {"name": "a"}])),
        ("brackets", dict(contacts=[{"name": "甲(2)"}])),
        ("too_many", dict(contacts=[dict(name=str(i)) for i in range(6)])),
        ("too_long", dict(contacts=[dict(name="甲" * 33)])),
        ("agent_null", dict(contacts=[dict(master, agent=None)])),
        ("bad_model", dict(contacts=[dict(master, model="bad model")])),
        ("bad_effort", dict(contacts=[dict(master, effort="ultra")])),
        ("groups_null", dict(contacts=people, groups=None)),
    ):
        run(name, body)
    for name, room in (
        ("same_name", dict(group, name=master["name"])), ("no_self", dict(group, self=None)),
        ("duplicate_members", dict(group, members=["A", "a"])), ("empty_members", dict(group, members=[])),
        ("many_members", dict(group, members=[str(i) for i in range(11)])),
        ("group_agent_null", dict(group, agent=None)), ("group_bad_effort", dict(group, agent="claude")),
    ):
        run(name, dict(contacts=people, groups=[room]))
    for name, body in (
        ("duplicate_key", b'{"contacts":[{"name":"old","name":"DENIED_MARKER"}]}'),
        ("surrogate", b'{"contacts":[{"name":"\\ud800"}]}'),
        ("non_utf8", b'{"contacts":[{"name":"\xff"}]}'),
        ("model_bool", dict(contacts=[dict(master, model=False)])),
        ("group_effort_number", dict(contacts=people, groups=[dict(group, effort=0)])),
        ("too_large", payload(full).ljust(16385)),
    ):
        run(name, body, strict=True)
    run("byte_limit", payload(full).ljust(16384))
    if station:
        report.update(roundtrip(binary, station, root, full))
        report["commands"] += 2
    return report


def roundtrip(binary, station, root, body):
    # Both transfers are local file operations on synthetic snapshots.
    def transfer(action, source, destination):
        p = subprocess.run([station, "-offline-host-" + action, source, destination], cwd=binary.parent,
                           stdin=subprocess.DEVNULL, capture_output=True, timeout=30)
        check(p.returncode == 0 and not p.stderr and len(p.stdout.splitlines()) == 1, (action, p.returncode))
        info = json.loads(p.stdout)
        check(info["work"] == "ws01" and info["comm"] == "ws02" and info["routes"] == 1
              and not info["history"] and info["files"] > 0, "unexpected roundtrip result")
        return info["files"]

    def roster_state(path):
        row = json.loads((path / STATE).read_bytes())["workspaces"]["ws02"]
        return {k: row[k] for k in ("contact", "contacts", "groups", "target", "link", "xfer")}

    expected = roster_state(root)
    published = (root / ROSTER).read_bytes()
    counts = []
    for i in range(2):
        store, exported = binary.parent / f"store-{i}", binary.parent / f"export-{i}"
        counts.append(transfer("import", root, store))
        counts.append(transfer("export", store, exported))
        before = snapshot(exported)
        check(Path("study/host.json") in before and roster_state(exported) == expected
              and before[Path(ROSTER)][1] == published, "roster changed on reopen")
        blocked = call(binary, exported, payload(body), 3)
        check(blocked["ok"] is False and blocked["code"] == 3 and snapshot(exported) == before,
              "indexed export was writable")
        root = exported
    check(counts[1] == counts[2] == counts[3], "unexpected file count on reopen")
    return dict(station_calls=4, indexed_rejections=2, roundtrip_files=counts)


def exercise(roundtrip=False):
    env = dict(os.environ, GOPROXY="off", GONOPROXY="none", GOSUMDB="off", GOVCS="*:off",
               GOTOOLCHAIN="local", GOWORK="off", GOENV="off", GOTELEMETRY="off", CGO_ENABLED="0",
               GOFLAGS="-buildvcs=false -trimpath -mod=readonly")
    for key in ("GOOS", "GOARCH"):
        env.pop(key, None)
    with tempfile.TemporaryDirectory(prefix="workspace-contacts-") as tmp:
        def build(name):
            binary = Path(tmp).resolve() / (name + (".exe" if os.name == "nt" else ""))
            subprocess.run(["go", "build", "-o", binary, "./cmd/" + name], cwd=ROOT, env=env,
                           check=True, stdin=subprocess.DEVNULL)
            return binary

        return compare(build("workspace-ctl"), build("station") if roundtrip else None)


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    parser.add_argument("--roundtrip", action="store_true", help="check two offline station imports and exports")
    args = parser.parse_args()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    result = exercise(args.roundtrip)
    print(json.dumps(result) if args.json else
          f"通信名单通过。离线命令 {result['commands']} 次，原函数对照 {result['archived']} 次，"
          f"成功保存 {result['saved']} 次，站端导入导出 {result['station_calls']} 次。")
