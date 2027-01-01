#!/bin/bash
# managed-by: workspace-mgr
# 配对（设计 25 第七节）：在 wsNN-orcapair.service 里以 wsNN 身份运行。root 所有，工作区用户只能读和执行，改不了。
# 配对链接从 systemd 的凭据目录读（$CREDENTIALS_DIRECTORY/pair），不进环境变量、不进日志。
# 只有退出码有意义：0 成功（新加上，或名单里已经有这个名字）；2 凭据或名字不对；3 通讯区里还没有 orca 命令行；其他 = orca 命令失败。
# 标准输出和标准错误都丢掉：orca 的报错里可能带着链接里的内容，journal 里不留。
# 关通道不删通讯区家里已经加过的环境（设计 25 第 7.4 节）。同名再 add 会失败，页面就停在「已开通，还没有配对」。
# 所以先看 environment list：这个名字已经在，就算配对成功，不再把配对链接交给 environment add。
set -eu
umask 077

cred="${CREDENTIALS_DIRECTORY:-}/pair"
[ -n "${CREDENTIALS_DIRECTORY:-}" ] && [ -f "$cred" ] && [ ! -L "$cred" ] || exit 2

name="${ORCA_PAIR_NAME:-}"
case "$name" in
    ws0[1-8]) ;;
    *) exit 2 ;;
esac

cli="$HOME/.orca/cli/bin/orca"
[ -x "$cli" ] || exit 3

code=$(cat -- "$cred") || exit 2
case "$code" in
    orca://pair\?code=*) ;;
    *) exit 2 ;;
esac
case "$code" in
    *[[:space:]]*) exit 2 ;;
esac

# 名单读失败、或不是预期的 JSON，就照旧去 add，不把「看不懂」当成已经配对。
if listed=$("$cli" environment list --json 2>/dev/null); then
    if printf '%s' "$listed" | python3 -c '
import json, sys
want = sys.argv[1]
try:
    data = json.load(sys.stdin)
except Exception:
    sys.exit(1)
envs = data.get("result", {}).get("environments") if isinstance(data, dict) else None
if not isinstance(envs, list):
    sys.exit(1)
for item in envs:
    if isinstance(item, dict) and item.get("name") == want:
        sys.exit(0)
sys.exit(1)
' "$name" >/dev/null 2>&1; then
        exit 0
    fi
fi

"$cli" environment add --name "$name" --pairing-code "$code" --json >/dev/null 2>&1
