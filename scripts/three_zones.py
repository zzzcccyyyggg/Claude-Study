"""Run the three-zone offline acceptance suite against a single build."""

import argparse
from contextlib import redirect_stdout
from importlib import import_module
import json
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
from demo import build


# Counts describe the outer sessions. Each can start other local workers.
CASES = (
    ("integrated_route", "从未读私聊到隔离区、算力站和原会话回执", 36, 3),
    ("pair_retry", "通信区配对、冷启动和撤权", 40, 4),
    ("host_files", "两个隔离区、两个通信区和指定算力站", 154, 10),
    ("staged_files", "发送前暂存、同名替换和接收人核验", 60, 5),
    ("offer_files", "隔离区收取 ZIP，跨两次迁移确认领取", 66, 5),
    ("resume", "接收进程重新启动，只取回缺少的块", 60, 2),
    ("upload_resume", "上传中断后只补缺块，取回同一份打包结果", 64, 2),
    ("turns", "迁移后按处理时间核对延迟生成的文件归属", 186, 14),
    ("vm_files", "隔离区把两份私聊附件放入指定客机，停机再取并核对收件人", 57, 2),
)


def exercise(binary, root):
    """Use a new directory for each scenario, sharing only the executable."""
    if not __debug__:
        raise RuntimeError("验收时请勿使用 -O")
    print("仅使用合成消息和临时目录，不会打开已有会话。")
    results = {}
    for number, (name, title, count, processes) in enumerate(CASES, 1):
        print(f"\n[{number}/{len(CASES)}] {title}", flush=True)
        work = root / name
        work.mkdir()
        case = import_module(name)
        if Path(case.__file__).resolve().parent != Path(__file__).resolve().parent:
            raise RuntimeError("示例来源不符合预期")
        result = case.exercise(binary, work)
        if name in {"resume", "upload_resume"}:
            result = result["events"], result["processes"]
        elif name == "pair_retry":
            result = sum(result), len(result)
        if result != (count, processes):
            raise RuntimeError(f"{title} 次数不一致 {result}")
        results[name] = dict(events=result[0], sessions=result[1])
        print(f"已通过 {count} 次交互，启动 {processes} 个会话进程。")
    return dict(events=sum(v["events"] for v in results.values()),
                sessions=sum(v["sessions"] for v in results.values()), cases=results)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true", help="向标准输出写入汇总 JSON，过程写入标准错误")
    args = parser.parse_args()
    with redirect_stdout(sys.stderr if args.json else sys.stdout):
        with tempfile.TemporaryDirectory(prefix="three-zones-") as tmp:
            root = Path(tmp).resolve()
            binary = root / ("station.exe" if os.name == "nt" else "station")
            build(binary)
            result = exercise(binary, root)
        print(f"\n全部通过。{result['events']} 次交互，{result['sessions']} 个会话进程。临时目录已清理。")
    if args.json:
        print(json.dumps(result, sort_keys=True))


if __name__ == "__main__":
    for stream in (sys.stdout, sys.stderr):
        if not stream.isatty():
            stream.reconfigure(encoding="utf-8")
    main()
