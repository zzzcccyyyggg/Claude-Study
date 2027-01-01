#!/bin/bash
# managed-by: workspace-mgr
# 现做 Orca 配对码（设计 25 第十四节）：在 wsNN-orcaoffer.service 里以 wsNN 身份运行。root 所有，工作区用户只能读和执行，改不了。
# 向这一套正在运行的 Orca 要一个给桌面版用的配对码，标准输出只有一行配对链接（systemd 把它写进 root 专用的文件）。
# 退出码：0 成功；3 这一套里还没有 orca 命令行（Orca 第一次启动时才装）；4 这一版 Orca 没有 pair，或者 pair 不认
# --grant-desktop-control（页面退回启动时的配对链接）；5 Orca 没给出配对链接。
# orca 自己的输出一律不转出去（标准错误丢掉）：失败时只有退出码有意义。
#
# --address 127.0.0.1：链接里写的地址是这一套自己的回环，和启动时的 --pairing-address 一样，workspace-ctl 只认这个。
# --grant-desktop-control：和启动时的码分开池子（Orca 同一个池子里还没用过的码会被原样再给出来，启动时的码要留给专用浏览器）。
# 不加 --rotate：它会把启动时还没用过的码一起作废。
set -eu
umask 077

cli="$HOME/.orca/cli/bin/orca"
[ -x "$cli" ] || exit 3

help=$("$cli" pair --help 2>/dev/null) || exit 4
case "$help" in
    *--grant-desktop-control*) ;;
    *) exit 4 ;;
esac

out=$("$cli" pair --address 127.0.0.1 --grant-desktop-control --json 2>/dev/null) || exit 5

printf '%s' "$out" | python3 -I -c '
import json, sys
try:
    data = json.loads(sys.stdin.read(65536))
except Exception:
    sys.exit(5)
result = data.get("result") if isinstance(data, dict) else None
if not isinstance(result, dict) or result.get("available") is not True or result.get("scope") != "runtime":
    sys.exit(5)
url = result.get("pairingUrl")
if not isinstance(url, str) or not url.startswith("orca://pair?code=") or len(url) > 2000 or any(c.isspace() for c in url):
    sys.exit(5)
sys.stdout.write(url + "\n")
' 2>/dev/null || exit 5
