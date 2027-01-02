"""Check documentation against the same declarations used by three_zones."""

import argparse
import json
from pathlib import Path
import re
import sys

sys.dont_write_bytecode = True
sys.path.insert(0, str(Path(__file__).resolve().parent))
from three_zones import ASSISTANT_CASES, scenario_cases

ROOT = Path(__file__).resolve().parents[1]


def need(ok, message):
    if not ok:
        raise ValueError(message)


def rows_after(text, header):
    lines = text.splitlines()
    need(lines.count(header) == 1, "missing or duplicate table " + header)
    start = lines.index(header) + 2
    rows = []
    for line in lines[start:]:
        if not line.startswith("|"):
            break
        rows.append(line)
    return rows


def totals(entries):
    return dict(groups=sum(n for _, _, _, _, n in entries), cases=len(entries),
                events=sum(n for _, _, n, _, _ in entries), sessions=sum(n for _, _, _, n, _ in entries))


def validate(home, scenarios, validation):
    default, all_cases = scenario_cases(), scenario_cases(True)
    offset = len(default) + len(ASSISTANT_CASES)
    need(all_cases[:offset] == default + list(ASSISTANT_CASES), "base and assistant cases have changed order")
    need(len({item[0] for item in all_cases}) == len(all_cases), "duplicate scenario name")
    for name, _, events, sessions, groups in all_cases:
        need(all(type(v) is int and v > 0 for v in (events, sessions, groups)), "invalid counts for " + name)
        script = "orca_tool" if name == "orca_tool_large" else name
        need(re.fullmatch(r"[a-z0-9_]+", script) and (ROOT / "scripts" / (script + ".py")).is_file(),
             "missing scenario runner " + name)

    basic, full = totals(default), totals(all_cases)
    end = full["groups"]
    first = totals(all_cases[:offset])["groups"] + 1
    for switch, record in (("", basic), (" --all", full)):
        cmd = "`python scripts/three_zones.py" + switch + "`"
        g, events, sessions = [record[key] for key in ("groups", "events", "sessions")]
        for source, doc in (("README", home), ("VALIDATION", validation)):
            matches = [line for line in doc.splitlines() if "|" in line and cmd in line]
            need(len(matches) == 1, f"{source} missing or duplicated command {cmd}")
            if source == "README":
                need(f"{g} 组，{events:,} 次交互，{sessions} 个" in matches[0], source + " counts " + cmd)
            else:
                need(matches[0].endswith(f"| {events} | {sessions} |"), source + " counts " + cmd)
                if switch:
                    need(f"完整 {g} 组联调" in matches[0], "validation summary group count")

    need(f"共 {full['cases']} 个分项" in validation and f"合计 {end} 组。" in validation
         and f"第 {first} 至 {end} 组。" in validation, "validation summary range")
    need(f"[{end} 组联调]" in scenarios and f"跑完 {end} 组联调" in scenarios
         and f"[{full['cases']} 个分项]" in scenarios
         and f"{full['events']:,} 次交互、{full['sessions']} 个外层会话" in scenarios, "scenario summary")
    covered = []
    for line in rows_after(scenarios, "| 组别 | 核对什么 |"):
        item = re.match(r"\| (\d+)(?:[–-](\d+))? \|", line)
        need(item, "bad scenario row " + line[:60])
        lo, hi = int(item[1]), int(item[2] or item[1])
        need(1 <= lo <= hi <= end, "invalid scenario range")
        covered.extend(range(lo, hi + 1))
    need(covered == list(range(1, end + 1)), "missing, duplicated or reordered scenario numbers")
    rows = rows_after(validation, "| 组号 | 分项 | 交互 | 有效会话 |")
    need(len(rows) == len(all_cases) - offset, "incomplete detailed validation table")
    for index, (line, item) in enumerate(zip(rows, all_cases[offset:]), first):
        name, _, events, sessions, groups = item
        parsed = re.fullmatch(r"\| (\d+) \| \[([a-z0-9_]+)\]\(([^)]+)\) \| (\d+) \| (\d+) \|", line)
        need(parsed and groups == 1 and (int(parsed[1]), parsed[2], int(parsed[4]), int(parsed[5]))
             == (index, name, events, sessions), f"unexpected validation row {index} ({name})")
        need((ROOT / "docs" / parsed[3].split("#", 1)[0]).is_file(), "missing evidence for " + name)
    return dict(default=basic, full=full, detailed_rows=len(rows))


def verify():
    return validate(*[(ROOT / item).read_text("utf-8") for item in
                      ("README.md", "docs/SCENARIOS.md", "docs/VALIDATION.md")])


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--json", action="store_true")
    args = parser.parse_args()
    result = verify()
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    print(json.dumps(result) if args.json else
          f"场景清单一致。共 {result['full']['groups']} 组，{result['full']['cases']} 个分项。")
