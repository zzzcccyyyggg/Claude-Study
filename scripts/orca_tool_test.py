"""Exercise the single-turn ZIP adapter with synthetic JSON and an in-memory station."""

import json
import os
from pathlib import Path
import subprocess
import sys
import tempfile
import unittest
from unittest.mock import patch

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from orca_handoff import HandoffError, handoff


HANDLE = "term_lab-00000001"
RID = "req-000000000004"
NAME = "合成记录.txt"
PREFIX = "data/transfer/in/"
JOB = "abcde23456abcde23456abcdef"


def encode(value):
    return json.dumps(value, ensure_ascii=False, separators=(",", ":")).encode("utf-8")


class Fixture:
    """One independent temporary pane and its authorized station observations."""

    def __init__(self, root, name=NAME):
        self.state = root / "orca-test-state"
        self.state.mkdir(parents=True)
        self.profile = self.state / "tool-profile"
        self.profile.write_bytes(b"zip-v1")
        self.request = self.state / f"request-{HANDLE}.json"
        self.claim = self.state / f"claimed-{HANDLE}-2.json"
        self.result = self.state / f"result-{HANDLE}.json"
        self.session = self.state / "state.json"
        self.proposal = dict(version=1, workspace="ws01", title="ext-codex", handle=HANDLE,
                             count=2, op="archive", file=name)
        self.pane = dict(workspace="ws01", title="ext-codex", handle=HANDLE, count=2,
                         pending=True, archive=True)
        self.task = dict(action="forward", position=1, peer="主控", agent="codex", work="ws01",
                         comm="ws02", thread="ext-codex", session="session-000000000001",
                         id=RID, attachments=1, uploaded=1, body="请打包合成记录 " + PREFIX + name,
                         inbound=dict(name=name, kind="file", attempts=1, polls=1, elapsed_ms=0))
        self.status = dict(action="status", mode="auto", work="ws01", comm="ws02",
                           linked=True, files=True, slot=1)
        self.head = dict(id=RID, agent="codex", thread="ext-codex", position=1, next="wait",
                         handle=HANDLE, can_compute=True, has_result=False, transport="orca",
                         synthetic=False, delay=0)
        self.items = [self.head]
        self.job = dict(action="completed", id=RID, task="ZIP打包", work="ws01", slot=1, job=JOB,
                        result="ZIP打包已完成，生成 235 字节的文件。", requests=["put", "run", "wait", "get"])
        self.calls = []
        self.submissions = []
        self.after_submit = None
        self.save()

    def save(self):
        self.request.write_bytes(encode(self.proposal))
        self.session.write_bytes(encode(dict(format="offline-orca-1", panes=[self.pane])))

    def step(self, op, action=None, **fields):
        self.calls.append((op, action, fields))
        if (op, action, fields) == ("status", None, {}):
            return self.status
        if (op, action, fields) == ("assistant-status", None, {"mode": "collect"}):
            return dict(action="assistant-status", items=self.items)
        if op == "assistant-pc":
            self.submissions.append((action, fields))
            if not self.claim.is_file() or self.request.exists():
                raise AssertionError("assistant-pc ran before the single-use claim")
            if self.after_submit is not None:
                self.after_submit()
            return self.job
        raise AssertionError("unexpected operation")

    def run(self, handle=HANDLE):
        return handoff(self.step, self.state, self.task, handle)


class HandoffTest(unittest.TestCase):
    def setUp(self):
        temp = tempfile.TemporaryDirectory(prefix="handoff-test-")
        self.addCleanup(temp.cleanup)
        self.root = Path(temp.name).resolve()
        self.case = 0

    def fixture(self, name=NAME):
        self.case += 1
        return Fixture(self.root / str(self.case), name)

    def reject(self, f, handle=HANDLE):
        before = {p.name: p.read_bytes() for p in f.state.iterdir()}
        with self.assertRaises(HandoffError):
            f.run(handle)
        self.assertEqual(f.submissions, [])
        self.assertEqual(before, {p.name: p.read_bytes() for p in f.state.iterdir()})

    def already_claimed(self, f):
        call = dict(handle=HANDLE, thread="ext-codex",
                    argv=["pc", "--站", "1", "run", "ZIP打包", PREFIX + f.task["inbound"]["name"]])
        self.assertEqual(f.submissions, [("completed", dict(id=RID, pc=call))])
        self.assertFalse(f.request.exists())
        self.assertEqual(json.loads(f.claim.read_bytes()), dict(id=RID, handle=HANDLE, count=2))
        # Even a restored copy of the consumed proposal cannot start a new job.
        f.request.write_bytes(encode(f.proposal))
        before = {p.name: p.read_bytes() for p in f.state.iterdir()}
        calls = list(f.calls)
        with self.assertRaises(HandoffError):
            f.run()
        self.assertEqual(f.calls, calls)
        self.assertEqual(before, {p.name: p.read_bytes() for p in f.state.iterdir()})

    def test_success_and_result_consumed_only_once(self):
        f = self.fixture()
        received = f.run()
        archive = f"packed-{JOB}.zip"
        self.assertEqual(received, dict(f.job, archive=archive, size=235))
        self.assertEqual([x[0] for x in f.calls], ["status", "assistant-status", "assistant-pc"])
        self.assertEqual(json.loads(f.result.read_bytes()), dict(count=2, text=f.job["result"] + "\n" + archive))
        self.already_claimed(f)
        f.result.unlink()
        with self.assertRaises(HandoffError):
            f.run()
        self.assertFalse(f.result.exists())
        self.assertEqual(len(f.submissions), 1)

    def test_json_syntax_size_and_duplicate_keys(self):
        for label in ("truncated", "utf8", "array", "trailing", "oversize", "duplicate", "escaped", "nested"):
            with self.subTest(label=label):
                f = self.fixture()
                valid = encode(f.proposal)
                invalid = {
                    "truncated": valid[:-1], "utf8": b"\xff", "array": b"[]", "trailing": valid+b"{}",
                    "oversize": valid.ljust(65537),
                    "duplicate": b'{"op":"archive",' + valid[1:],
                    "escaped": b'{"\\u0063ount":1,' + valid[1:],
                }
                if label == "nested":
                    f.session.write_bytes(f.session.read_bytes().replace(b'"pending":true', b'"pending":false,"pending":true'))
                else:
                    f.request.write_bytes(invalid[label])
                self.reject(f)

    def test_request_never_selects_executable_or_argument(self):
        for changes in ({"version": True}, {"version": 1.0}, {"count": 2.0}, {"op": "script"},
                        {"command": "demo"}, {"args": ["--output"]}, {"task": "其他任务"},
                        {"file": "../outside.txt"}, {"file": "example.py"}, {"executable": "demo"}):
            with self.subTest(changes=changes):
                f = self.fixture()
                f.proposal.update(changes)
                f.save()
                self.reject(f)
        for name in ("../outside.txt", "note\\other.txt", "example.cmd", "a;z.txt", "a|b.txt", "a.txt\n", "a" * 65 + ".txt"):
            with self.subTest(name=name):
                self.reject(self.fixture(name))
        f = self.fixture()
        f.task["body"] = '说明 "$(demo)" --command X ; | & ' + PREFIX + NAME
        with patch.object(subprocess, "Popen", side_effect=AssertionError("external process")), \
             patch.object(os, "system", side_effect=AssertionError("shell")):
            f.run()
        self.already_claimed(f)

    def test_renamed_matches_actual_inbox_receipt(self):
        renamed = "合成记录-2.txt"
        for stale in ("proposal", "body", "inbound"):
            with self.subTest(stale=stale):
                f = self.fixture(renamed)
                if stale == "proposal":
                    f.proposal["file"] = NAME
                elif stale == "body":
                    f.task["body"] = "请打包 " + PREFIX + NAME
                else:
                    f.task["inbound"]["name"] = NAME
                f.save()
                self.reject(f)
        f = self.fixture(renamed)
        f.task["inbound"]["attempts"] = 2
        f.job["requests"] = ["put", "run", "get"]
        self.assertEqual(f.run()["archive"], f"packed-{JOB}.zip")
        self.already_claimed(f)

    def test_typed_reference_is_not_an_attachment(self):
        for changes in (dict(attachments=0, uploaded=0), dict(inbound=None), dict(uploaded=0),
                        dict(attachments=2, uploaded=2), dict(attachments=True), dict(uploaded=1.0),
                        dict(body="没有引用"), dict(body="请读 " + PREFIX + NAME + " 再操作"),
                        dict(body="手写 " + PREFIX + "旧名.txt " + PREFIX + NAME)):
            with self.subTest(changes=changes):
                f = self.fixture()
                f.task.update(changes)
                self.reject(f)

    def test_wrong_target_pane_and_turn(self):
        for source, changes in (
            ("proposal", dict(workspace="ws02", title="ext-codex-g1", handle="term_lab-00000002", count=1)),
            ("pane", dict(workspace="ws03", title="ext-codex-2", handle="term_lab-00000002",
                          count=3, closed=True, pending=False, archive=False)),
            ("task", dict(id="req-000000000002", agent="claude", work="ws03", comm="ws04",
                          thread="ext-codex-2", peer="其他", position=2)),
            ("status", dict(work="ws03", comm="ws04", mode="manual", slot=2, linked=False, files=False)),
            ("head", dict(id="req-000000000002", transport="offline", synthetic=True, agent="claude",
                          handle="term_lab-00000002", thread="ext-codex-g1", position=2,
                          next="queued", delay=1, can_compute=False, has_result=True)),
        ):
            for key, value in changes.items():
                with self.subTest(source=source, key=key):
                    f = self.fixture()
                    getattr(f, source)[key] = value
                    f.save()
                    self.reject(f)
        for handle in ("term_lab-00000002", "term_lab-123", "../other", "", "term_lab-00000001/.."):
            with self.subTest(handle=handle):
                self.reject(self.fixture(), handle)

    def test_separate_session_rejected_before_submission(self):
        # Session continuity is checked at the caller, before handoff.
        import orca_tool
        f = self.fixture()
        first = dict(id="req-000000000002", session="session-000000000099")

        def step(op, *args, **kw):
            if op == "message":
                return dict(action="buffer", inbound=f.task["inbound"])
            if op == "advance":
                return dict(action="flushed", items=[f.task])
            raise AssertionError("unexpected operation before session validation")

        with patch.object(orca_tool.cli, "submit", side_effect=AssertionError("wrong session")):
            with self.assertRaises(RuntimeError):
                orca_tool.second_turn(step, first, f.state, HANDLE)
        self.assertFalse(f.claim.exists())

    def test_integer_and_authorization_types(self):
        for section, field, value in (
            ("task", "position", True), ("pane", "count", 2.0), ("pane", "pending", 1),
            ("pane", "archive", 1), ("status", "files", "false"), ("status", "linked", 1),
            ("status", "slot", True), ("head", "position", 1.0), ("head", "delay", False),
            ("head", "synthetic", 0), ("head", "can_compute", "false"), ("head", "has_result", 0),
        ):
            with self.subTest(section=section, field=field):
                f = self.fixture()
                getattr(f, section)[field] = value
                f.save()
                self.reject(f)

    def test_missing_or_ambiguous_authority(self):
        for condition in ("no-profile", "profile", "no-pane", "duplicate-pane", "no-head", "duplicate-head",
                          "claim", "result", "linked-request"):
            with self.subTest(condition=condition):
                f = self.fixture()
                if condition == "no-profile":
                    f.profile.unlink()
                elif condition == "profile":
                    f.profile.write_bytes(b"zip-v2")
                elif condition in ("no-pane", "duplicate-pane"):
                    rows = [] if condition == "no-pane" else [f.pane, f.pane]
                    f.session.write_bytes(encode(dict(format="offline-orca-1", panes=rows)))
                elif condition in ("no-head", "duplicate-head"):
                    f.items = [] if condition == "no-head" else [f.head, f.head]
                elif condition == "claim":
                    f.claim.write_bytes(b"{")
                elif condition == "result":
                    f.result.write_bytes(b"pending")
                else:
                    os.link(f.request, f.state / "copy")
                self.reject(f)

    def test_interrupted_compute_never_resubmits(self):
        for problem in (OSError("uncertain delivery"), RuntimeError("station disconnected"), KeyboardInterrupt()):
            with self.subTest(problem=type(problem).__name__):
                f = self.fixture()

                def interrupt():
                    raise problem

                f.after_submit = interrupt
                with self.assertRaises(KeyboardInterrupt if isinstance(problem, KeyboardInterrupt) else HandoffError):
                    f.run()
                self.assertFalse(f.result.exists())
                self.already_claimed(f)

    def test_chunked_round_trips(self):
        for sent in range(4):
            for received in range(4):
                with self.subTest(sent=sent, received=received):
                    f = self.fixture()
                    size = 235 if not received else (received - 1) * (8 << 20) + 300000
                    put = (["xfer.pc"] * sent + ["chunk"] * sent + ["commit"]) if sent else []
                    get = (["xfer.pc"] * received + ["want"] * received + ["sum"]) if received else []
                    f.job["requests"] = ["put", *put, "run", "wait", "get", *get]
                    f.job["result"] = f"ZIP打包已完成，生成 {size} 字节的文件。"
                    self.assertEqual(f.run()["size"], size)
                    self.already_claimed(f)

    def test_bad_completion_does_not_publish_or_retry(self):
        for changes in (
            dict(job="../other"), dict(job="a"*25), dict(work="ws03"), dict(id="old"),
            dict(task="其他"), dict(slot=2), dict(slot=True), dict(result="ZIP打包已完成，生成 0 字节的文件。"),
            dict(result="ZIP打包已完成，生成 0235 字节的文件。"),
            dict(result="ZIP打包已完成，生成 20971521 字节的文件。"), dict(result="not a receipt"),
            dict(requests=["put", "run"]), dict(requests=["put", "run", "run", "get"]),
            dict(requests=["put", "xfer.pc", "chunk", "run", "get"]),
            dict(requests=["put", "xfer.pc", "chunk", "chunk", "commit", "run", "get"]),
            dict(requests=["put", "run", "get", "xfer.pc", "want", "sum"]),
            dict(result="ZIP打包已完成，生成 400000 字节的文件。"),
            dict(requests=["put", "run", "get", "sum"]),
        ):
            with self.subTest(changes=changes):
                f = self.fixture()
                f.job.update(changes)
                with self.assertRaises(HandoffError):
                    f.run()
                self.assertFalse(f.result.exists())
                self.already_claimed(f)

    def test_preexisting_result_is_never_replaced(self):
        f = self.fixture()
        f.after_submit = lambda: f.result.write_bytes(b"other receipt")
        with self.assertRaises(HandoffError):
            f.run()
        self.assertEqual(f.result.read_bytes(), b"other receipt")
        self.already_claimed(f)


if __name__ == "__main__":
    unittest.main()
