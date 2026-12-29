"""Check complete replies, per-part failures, recovery, and expiry on actual disk."""

import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from bootstrap import check
from chunks import PEER, station
from demo import build


def exercise(binary, root):
    def clean():
        check(not list(root.glob("wscompute-archives-*")), "临时存档未清理")

    state = root / "会话"
    text = "甲" * 2400 + "\nGenerated Image: └ demo Saved to: file:///sample.png\n" + "乙" * 2400 + "结束"
    with station(binary, root, state) as step:
        request = step("message", "forward", message=dict(
            id="long", title=PEER, side="L", text="@codex 生成长答复"))["id"]
        step("assistant", id=request, assistant={})
        check(step("assistant", id=request, assistant=dict(answer=text))["next"] == "completed", "生成失败")
        full, = step("archive-list", mode="outbox")["entries"]
        reply = step("dispatch-peek", "outbox")
        parts = reply["parts"]
        check(reply["truncated"] and reply["id"] == full["id"] and len(parts) == 3, full)
        check("Generated" not in "".join(parts) and "outbox/" + full["name"] in parts[2], parts[-1])
        check("text" not in full and step("archive-read", id=full["name"])["text"] == text,
              "全文应保留格式整理前的段落")
        check(list(root.glob("wscompute-archives-*")), "未创建磁盘存档")
        wrong = dict(id=reply["id"], index=0, delivery=[dict(title="无关对话")])
        check(step("drain", "drained", **wrong)["status"] == "retry", "应等待重试")
        count = step.count
    clean()
    print("1. 长答复保留完整原文，只向原会话展示两段正文与存档提示。")

    with station(binary, root, state) as step:
        failure = step("drain", "drained", **wrong)
        check(failure["status"] == "failed" and not failure["done"], failure)
        unsent, = step("archive-list", mode="unsent")["entries"]
        check(unsent["index"] == 0 and unsent["id"] == full["id"], unsent)
        check(step("archive-read", id=unsent["name"])["text"] == parts[0], "未投递分段不符")
        step("archive-read", "error", id=full["name"], mode="unsent")
        for index in (1, 2):
            if index == 2:
                step("advance", "flushed", seconds=2)
            rest = step("dispatch-peek", "outbox")
            check(rest["index"] == index and rest["parts"] == parts[index:], "恢复位置不符")
            before = [dict(side="L", text="前文")]
            after = before + [dict(side="R", text=parts[index])]
            sent = step("drain", "drained", id=reply["id"], index=index,
                        delivery=[dict(title=PEER, before=before, checks=[dict(after=after)])])
            check(sent["status"] == "sent", sent)
        notice = step("dispatch-peek", "notice")
        check("unsent/" + unsent["name"] in notice["parts"][0], "缺少失败提示")
        step("ack", id=notice["id"])
        count += step.count
    clean()
    print("2. 重启后只保存失败的第一段，其余两段按原编号确认。")

    with station(binary, root, state) as step:
        check(step("archive-list")["entries"] == [full, unsent], "重建后目录发生变化")
        # The last two confirmed parts were sent two seconds apart.
        step("advance", "advanced", mode="offline", days=29)
        for _ in range(23):
            step("advance", "flushed", seconds=3600)
        step("advance", "flushed", seconds=3598)
        before = step("bridge-tick", tick=dict(screen=dict(title=PEER, rows=[])))
        check(before["housekeeping"]["dropped"] == 0, before)
        step("advance", "flushed", seconds=3600)
        after = step("bridge-tick", tick=dict(screen=dict(title="项目组(3)", group=True, rows=[])))
        check(after["housekeeping"]["dropped"] == 2, after)
        count += step.count
    clean()
    with station(binary, root, state) as step:
        check(not step("archive-list")["entries"], "过期存档重新出现")
        step("archive-read", "error", id=full["name"])
        step("unsent", "error", id=reply["id"])
        count += step.count
    clean()
    print("3. 满 30 天仍保留，一小时后删除两条，重启后不再出现。")
    return count


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    with tempfile.TemporaryDirectory(prefix="offline-archives-") as tmp:
        root = Path(tmp).resolve()
        binary = root / ("station.exe" if os.name == "nt" else "station")
        build(binary)
        print(f"通过 {exercise(binary, root)} 次交互和三次重启。")
