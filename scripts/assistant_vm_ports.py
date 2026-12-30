"""Check simulated guest port registrations through two local station workers."""

import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from assistant_folder import SECOND, deny
from assistant_messages import send
from assistant_pc import pc
from bootstrap import check
from chunks import PEER, station
from demo import build
from host_files import message
from vm_files import policy, vm_session


LOW, HIGH = 31419, 31421


def private_turn(step, agent, question):
    task = message(step, "ask-" + agent, PEER, "forward", text="@" + agent + " " + question)
    check(task["agent"] == agent and task["attachments"] == 0, task)
    return send(step, task, question, "ext-" + agent)


def start(step):
    check(step("station-mode", mode="multi")["slot"] == 1, "默认站点应为一号站")
    check(step("bridge-tick", tick={})["state"] == "running", "工作区未就绪")
    return private_turn(step, "codex", "请核对两台算力站的临时客机端口登记。")


def answer(step, key, text):
    result = step("assistant", id=key["id"], assistant=dict(answer=text))
    check(result["next"] == "completed" and result["steps"] == ["wait", "after"]
          and all(result[k] == v for k, v in key.items()), result)
    step("advance", "flushed", seconds=3)
    row = step("dispatch-peek", "outbox")
    agent = key["thread"].removeprefix("ext-")
    check(row["request"] == key["id"] and row["to"] == PEER and row["parts"] == [f"[{agent}] {text}"]
          and "file" not in row and "attachment" not in row, row)
    step("ack", id=row["id"])
    step("ack", "error", id=row["id"])
    step("dispatch-peek", "error")
    deny(step, key, ["port"])


def port(step, key, slot, op, expected, number=None, *, cold=False, off=False, explicit=False):
    prefix = SECOND if slot == 2 else ["pc"]
    args = ["--列出"] if explicit else []
    request = dict(op=op)
    if number is not None:
        request["port"] = number
        args = [str(number)] + (["--关"] if op == "close" else [])
    row = pc(step, key, [*prefix, "port", *args], "pc-port")
    check(row["fixture"] is True and row["slot"] == slot and row["request"] == request
          and row["probes"] == ([3 - slot] if op == "open" else [])
          and "attachment" not in row and "job" not in row, row)
    if expected is None:
        owner = 3 - slot
        hint = f"pc --站 {owner} port {number} --关"
        check(row["owner"] == owner and row["exit_code"] == 1 and not row["stdout"]
              and row["stderr"] == f"端口 {number} 已被 {owner} 号算力站占用：换一个端口，或先关掉那边的（{hint}）"
              and row["requests"] == [] and "ports" not in row, row)
        return row
    trace = row["requests"]
    if cold:
        # Status delivery can lag behind the boot and stream acknowledgements.
        check(trace[:2] == ["status", "vm.ensure"] and trace.count("stream") == 1 and trace[-1] == "port", trace)
        opened = trace.index("stream")
        check(opened >= 4 and len(trace) >= opened + 3
              and set(trace[2:opened] + trace[opened + 1:-1]) == {"status"}, trace)
    else:
        check(trace == ["status", "port"], trace)
    check(row["exit_code"] == 0 and row["ports"] == expected
          and row["state"] == ("off" if off else "running") and row["stream_connected"] is (not off), row)
    # These are CLI display strings only. The test never follows an address.
    if op == "open":
        output = f"已开启 TCP 转发 127.0.0.1:{number}。HTTP 服务可在隔离区访问 http://127.0.0.1:{number}/"
    elif op == "close":
        output = f"端口 {number} 的转发已关闭"
    else:
        output = "\n".join(f"127.0.0.1:{n}" for n in expected) or "当前没有已登记的虚拟机端口"
    check(row["stdout"] == output, row)
    return row


def permissions(step, key):
    policy(step, ["task"])
    deny(step, key, ["port", str(HIGH)])
    policy(step, ["task", "native"])
    for args in (["0"], ["65536"], ["031419"], ["--关"], ["--列出", "1"], [str(HIGH), "--关", "--关"]):
        deny(step, key, ["port", *args])
    deny(step, dict(key, handle=key["handle"] + "x"), ["port"])
    deny(step, dict(key, thread="ext-claude"), ["port", str(HIGH)])
    pc(step, key, ["pc", "--站", "3", "port"])
    check(not step("runtime-status")["stations"], "拒绝无效请求时启动了算力站")


def two_stations(step):
    key = start(step)
    permissions(step, key)
    port(step, key, 1, "list", [], off=True)
    port(step, key, 2, "list", [], explicit=True, off=True)
    port(step, key, 2, "open", [HIGH], HIGH, cold=True)
    port(step, key, 2, "open", [LOW, HIGH], LOW)
    port(step, key, 2, "open", [LOW, HIGH], HIGH)
    listing = port(step, key, 2, "list", [LOW, HIGH])
    conflict = port(step, key, 1, "open", None, LOW)
    port(step, key, 1, "list", [], off=True)
    count = len(listing["ports"])
    answer(step, key, f"二号站已有 {count} 项模拟登记。一号站申请的 {LOW} 已由 {conflict['owner']} 号站占用。")
    print("1. 二号站登记两项，重复登记不增加条目。一号站同号请求被拒绝，主控收到冲突说明。")

    other = private_turn(step, "claude", "请将较小的登记号从二号站移到一号站。")
    check(all(other[k] != key[k] for k in key), "两个助手意外共用了请求或终端")
    deny(step, dict(other, handle=key["handle"]), ["port", str(LOW), "--关"])
    port(step, other, 2, "list", [LOW, HIGH], explicit=True)
    port(step, other, 2, "close", [HIGH], LOW)
    port(step, other, 1, "open", [LOW], LOW, cold=True)
    port(step, other, 2, "open", None, LOW)
    port(step, other, 2, "open", [HIGH], HIGH)
    stop = pc(step, other, [*SECOND, "vm", "stop"], "pc-vm-stop")
    check(stop["slot"] == 2 and stop["state"] == "off" and stop["exit_code"] == 0
          and stop["requests"] == ["vm.stop"], stop)
    port(step, other, 2, "list", [], off=True)
    current = port(step, other, 1, "list", [LOW], explicit=True)
    port(step, other, 2, "open", [HIGH], HIGH, cold=True)
    answer(step, other, f"模拟登记 {current['ports'][0]} 已由二号站转到一号站。")
    live, state = step("runtime-status"), step("status")
    check(sorted(r["slot"] for r in live["stations"]) == [1, 2]
          and all(r["process"] and not r["outstanding"] for r in live["stations"])
          and state["slot"] == 1 and not state["pending"] and not state["notices"], (live, state))
    print("2. 新回合释放二号站的登记，一号站才能登记同号。二号站停机清空自身登记，一号站不受影响。")


def exercise(binary, work):
    counts = []
    with tempfile.TemporaryDirectory(prefix="vm-ports-", dir=work) as tmp:
        folder = Path(tmp)
        with station(binary, folder) as step:
            key = start(step)
            denied = step("admin", admin=dict(argv=["compute", "set", "ws01"], payload=dict(tiers=["task", "native"])))
            check(not denied["ok"] and denied["code"] == 3, denied)
            deny(step, key, ["port", str(LOW)])
            check(not step("runtime-status")["stations"], "普通入口意外启动客机")
            counts.append(step.count)
        with vm_session(binary, folder) as step:
            two_stations(step)
            counts.append(step.count)
        with vm_session(binary, folder) as step:
            key = start(step)
            policy(step, ["task", "native"])
            port(step, key, 1, "list", [], off=True)
            port(step, key, 2, "list", [], off=True)
            answer(step, key, "新会话中的两台算力站均无客机端口登记。")
            counts.append(step.count)
        print("3. 退出并重新启动后，两台站的登记都已清空。全程只检查离线控制帧，没有监听或转发。")
    return sum(counts), len(counts)


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-assistant-vm-ports-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        count, sessions = exercise(binary, root)
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
