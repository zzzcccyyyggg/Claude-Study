#!/bin/bash
# managed-by: workspace-mgr
# 文件互传钥匙（设计 26 第 6.2 节）：在 wsNN-xferkey.service 里以 wsNN 身份运行。root 所有，工作区用户只能读和执行，改不了。
# 私钥和钉住的主机公钥从 systemd 的凭据目录读（$CREDENTIALS_DIRECTORY/key、hosts），不进环境变量、不进日志。
# 只有退出码有意义：0 成功；2 输入不对（凭据缺失、格式不对、目标不对）。标准输出和标准错误都丢掉。
# 写三个文件到通讯区自己的 ~/.ssh（0700）：xfer_ed25519（私钥 0600）、xfer_known_hosts（钉住的主机公钥）、xfer_target（用户@地址）。
# 先写临时文件再改名，所以不会留下写了一半的私钥。
set -eu
umask 077

dir="${CREDENTIALS_DIRECTORY:-}"
[ -n "$dir" ] && [ -f "$dir/key" ] && [ ! -L "$dir/key" ] && [ -f "$dir/hosts" ] && [ ! -L "$dir/hosts" ] || exit 2

target="${XFER_TARGET:-}"
[[ $target =~ ^ws0[1-8]f@10\.200\.[0-9]{1,3}\.2$ ]] || exit 2

key=$(cat -- "$dir/key") || exit 2
[ "${#key}" -ge 100 ] && [ "${#key}" -le 4096 ] || exit 2
nl=$'\n'
[ "${key%%"$nl"*}" = "-----BEGIN OPENSSH PRIVATE KEY-----" ] || exit 2
[ "${key##*"$nl"}" = "-----END OPENSSH PRIVATE KEY-----" ] || exit 2
[[ $key =~ ^[A-Za-z0-9+/=\ $'\n'-]+$ ]] || exit 2

hosts=$(cat -- "$dir/hosts") || exit 2
[[ $hosts =~ ^\[10\.200\.[0-9]{1,3}\.2\]:2222\ ssh-ed25519\ [A-Za-z0-9+/]{40,120}={0,2}$ ]] || exit 2

ssh_dir="$HOME/.ssh"
[ ! -L "$ssh_dir" ] || exit 2
mkdir -p -m 0700 -- "$ssh_dir"

put() {  # put <名字> <内容>：先写临时文件，再改名
    local tmp
    tmp=$(mktemp -- "$ssh_dir/.xfer.XXXXXX")
    printf '%s\n' "$2" > "$tmp"
    chmod 0600 -- "$tmp"
    mv -f -- "$tmp" "$ssh_dir/$1"
}
put xfer_ed25519 "$key"
put xfer_known_hosts "$hosts"
put xfer_target "$target"
