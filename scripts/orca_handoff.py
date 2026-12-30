"""A single-use, local fixture adapter for the fixed ZIP task, with no command text."""

import json
import os
from pathlib import Path
import re
import stat


class HandoffError(ValueError):
    """Invalid, stale, duplicate or currently unauthorized test request."""


def require(condition):
    if not condition:
        raise HandoffError("工具请求无效、已处理或不属于本轮")


def read_small(path):
    info = path.lstat()
    require(stat.S_ISREG(info.st_mode) and info.st_nlink == 1 and info.st_size <= 65536
            and not getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT)
    with path.open("rb") as stream:
        require(os.path.samestat(info, os.fstat(stream.fileno())))
        raw = stream.read(65537)
    require(len(raw) == info.st_size)
    return raw


def unique(pairs):
    obj = dict(pairs)
    require(len(obj) == len(pairs))
    return obj


def read_json(path):
    return json.loads(read_small(path).decode("utf-8"), object_pairs_hook=unique)


def write_new(path, data):
    # A partial or uncertain write is never retried as a new submission.
    with path.open("xb") as stream:
        stream.write(json.dumps(data, ensure_ascii=False).encode("utf-8"))


def handoff(step, state, task, handle):
    """Use only in the dedicated single-writer directory of the ZIP demonstration."""
    try:
        return dispatch(step, Path(state), task, handle)
    except (KeyError, ValueError, TypeError, OSError, AttributeError, RuntimeError) as exc:
        raise HandoffError("固定任务交接未确认，请先核对本轮回执") from exc


def integer(value, expected):
    return type(value) is int and value == expected


def check_transfer(trace, size):
    # One fresh attachment can use up to three 8 MiB lanes. Wait polls
    # vary with the worker and are the only optional events during a job.
    require(type(trace) is list and trace.count("run") == trace.count("get") == 1)
    run, get = trace.index("run"), trace.index("get")
    require(run < get and all(item == "wait" for item in trace[run + 1:get]))
    uploads = [["put"]] + [["put"] + ["xfer.pc"] * n + ["chunk"] * n + ["commit"] for n in range(1, 4)]
    require(trace[:run] in uploads)
    lanes = (size + (8 << 20) - 1) // (8 << 20)
    tail = ["xfer.pc"] * lanes + ["want"] * lanes + ["sum"] if size > 256 << 10 else []
    require(trace[get + 1:] == tail)


def dispatch(step, state, task, handle):
    require(re.fullmatch(r"term_lab-[0-9]{8}", handle))
    require(state.name == "orca-test-state" and state.resolve(strict=True) == state)
    request = state / f"request-{handle}.json"
    claimed = state / f"claimed-{handle}-2.json"
    result = state / f"result-{handle}.json"
    require(not os.path.lexists(claimed) and not os.path.lexists(result))
    require(read_small(state / "tool-profile") == b"zip-v1")
    # This profile is limited to one synthetic private contact and one inbox item.
    require(task["action"] == "forward" and integer(task["position"], 1)
            and task["peer"] == "主控" and task["agent"] == "codex"
            and task["work"] == "ws01" and task["comm"] == "ws02"
            and task["thread"] == "ext-codex" and integer(task["attachments"], 1)
            and integer(task["uploaded"], 1))
    name = task["inbound"]["name"]
    require(re.fullmatch(r"[\w-]{1,64}\.txt", name) and task["body"].count("data/transfer/in/") == 1
            and task["body"].endswith(" data/transfer/in/" + name))
    proposed = read_json(request)
    require(proposed == dict(version=1, workspace=task["work"], title=task["thread"],
                             handle=handle, count=2, op="archive", file=name))
    require(type(proposed["version"]) is int and type(proposed["count"]) is int)
    peer = read_json(state / "state.json")
    require(peer["format"] == "offline-orca-1")
    panes = [p for p in peer["panes"] if p["handle"] == handle]
    require(len(panes) == 1 and integer(panes[0]["count"], 2) and panes[0]["pending"] is True
            and panes[0].get("archive") is True and panes[0].get("closed", False) is False
            and panes[0]["title"] == task["thread"]
            and panes[0]["workspace"] == task["work"])
    rid = task["id"]
    status = step("status")
    require(status["mode"] == "auto" and status["work"] == task["work"]
            and status["comm"] == task["comm"] and status["linked"] is True and status["files"] is True
            and integer(status["slot"], 1))
    pending = step("assistant-status", mode="collect")["items"]
    matches = [p for p in pending if p["id"] == rid]
    require(len(matches) == 1)
    current = matches[0]
    require(current["transport"] == "orca" and current["synthetic"] is False
            and current["thread"] == task["thread"] and current["agent"] == task["agent"]
            and integer(current["position"], 1) and integer(current["delay"], 0)
            and current["next"] == "wait" and current["handle"] == handle
            and current["can_compute"] is True and current["has_result"] is False)
    # Reserve once before the only side effect. No untrusted field chooses
    # an operation, station, file path or task argument.
    write_new(claimed, dict(id=rid, handle=handle, count=2))
    request.unlink()
    pc = dict(thread=task["thread"], handle=handle,
              argv=["pc", "--站", "1", "run", "ZIP打包", "data/transfer/in/" + name])
    job = step("assistant-pc", "completed", id=rid, pc=pc)
    require(job["id"] == rid and job["task"] == "ZIP打包" and job["work"] == task["work"]
            and integer(job["slot"], 1) and re.fullmatch(r"[a-z0-9]{26}", job["job"]))
    size = re.fullmatch(r"ZIP打包已完成，生成 ([1-9][0-9]{0,7}) 字节的文件。", job["result"])
    require(size and 0 < int(size[1]) <= 20 << 20)
    check_transfer(job["requests"], int(size[1]))
    # The fixed worker publishes 成果/packed-<job>.zip. The receiving
    # chat must independently verify this inferred name and size.
    archive = f'packed-{job["job"]}.zip'
    write_new(result, dict(count=2, text=job["result"] + "\n" + archive))
    return dict(job, archive=archive, size=int(size[1]))
