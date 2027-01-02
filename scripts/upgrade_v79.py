"""Check recovery of v0.1.79 group and private pending notice sessions."""

import argparse
import os
from pathlib import Path
import sys
import tempfile

sys.dont_write_bytecode = True
if __name__ == "__main__" and sys.flags.isolated:
    sys.path.insert(0, str(Path(__file__).resolve().parent))

from bootstrap import check
from demo import build
from wechat_missing_channel_old_read import V79, verified_reader
from wechat_recovery_hints import upgrade


def exercise(binary, work, v79_station):
    if os.name != "nt":
        raise RuntimeError("旧版对照需要 Windows x64 体验包")
    with tempfile.TemporaryDirectory(prefix="offline-hints-v79-", dir=work) as tmp:
        root = Path(tmp)
        previous = verified_reader(root, 79, v79_station, V79)
        result = upgrade(previous, binary, root)
        check(result == (82, 16), "升级覆盖范围改变")
        return result


if __name__ == "__main__":
    if not sys.stdout.isatty():
        sys.stdout.reconfigure(encoding="utf-8")
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--v79-station", type=Path, required=True, help="本项目 v0.1.79 体验包的 station.exe")
    args = parser.parse_args()
    with tempfile.TemporaryDirectory(prefix="offline-hints-upgrade-") as tmp:
        root = Path(tmp).resolve()
        station = root / "station.exe"
        build(station)
        count, sessions = exercise(station, root, args.v79_station)
    print("群聊与私聊的旧失败记录保持原样，新失败只归档一次。")
    print(f"通过 {count} 次交互和 {sessions} 个外层会话，临时目录已清理。")
