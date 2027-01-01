#!/bin/bash
# managed-by: workspace-mgr
# 文件通道的 ACL。由 wsNN-acl.service 以 wsNN 自己的身份运行（隔离收紧 4，设计 14 第十一节）。
#   data 目录本身：访问 ACL 和默认 ACL 里 wsNN、wsNNf 都是 rwx。有默认 ACL 的目录里新建的文件不受 umask 影响，
#   按程序给的权限（一般 0666/0777）和继承的 ACL 算，所以平常两边都能读写，不用这里再管。
#   这里补的是例外：程序显式用 0600 建的文件、从别处 mv 进来的文件（不继承默认 ACL）。
# 只处理属主是自己的文件和目录（改自己文件的 ACL 不需要特权）；wsNNf 建的文件它自己的默认 ACL 已经管了。
# 第一次全部处理，之后只处理上次以来 ctime 变过的（时间戳在 ~/.cache/workspace-mgr/）。
# 不跟随符号链接（find 默认不跟随，只挑普通文件和目录），不跨文件系统。
# 顺带删掉旧版本文件通道留下的 ~/.mutagen（升级后第一次启动就清掉，不用一套一套重新安装环境）。

set -u
umask 077

log() { printf '[files-acl] %s\n' "$*" >&2; }

uid=$(id -u)
[ "$uid" != "0" ] || { log "不能以 root 运行"; exit 1; }
me=$(id -un)
[ "$uid" -ge 1000 ] || { log "只能以工作区用户运行"; exit 1; }
# 文件通道的专用用户由单元给（wsNNf，按编号）：用户名可以自己指定以后，不能再拿自己的用户名加 f 算
peer="${WS_FILES_USER:-}"
[[ "$peer" =~ ^ws0[1-8]f$ ]] || { log "单元没有给出文件通道的用户（WS_FILES_USER），先停止再启动这一套"; exit 1; }
data="$HOME/data"

# 旧版本的文件通道以 wsNN 运行时，Mutagen 把它的代理程序装在 ~/.mutagen（agents、caches、staging）。
# 隔离收紧 4 起文件通道以 wsNNf 运行，代理程序在 wsNNf 自己的家目录里，这些没人用了，删掉。
# 里面有别的东西（比如 daemon：用户自己在这里运行 Mutagen）就整个不动。
cleanup_old_mutagen() {
    local d="$HOME/.mutagen" entry
    [ -d "$d" ] && [ ! -L "$d" ] || return 0
    for entry in "$d"/* "$d"/.[!.]* "$d"/..?*; do
        [ -e "$entry" ] || [ -L "$entry" ] || continue
        case "${entry##*/}" in agents|caches|staging) ;; *) return 0 ;; esac
    done
    rm -rf -- "$d" && log "已删除旧版本文件通道留下的 ~/.mutagen"
}
cleanup_old_mutagen

command -v setfacl >/dev/null 2>&1 || { log "缺少 setfacl（acl 软件包）：在服务器上执行 workspace-ctl host-packages"; exit 1; }
getent passwd "$peer" >/dev/null 2>&1 || { log "没有文件通道的用户 $peer（工作区还没用新版本启动过）"; exit 0; }
if [ -L "$data" ] || [ ! -d "$data" ]; then log "没有 data 目录（还没执行 setup），跳过"; exit 0; fi

dir_spec="u:$me:rwx,u:$peer:rwx,d:u:$me:rwx,d:u:$peer:rwx"
file_spec="u:$me:rwX,u:$peer:rwX"

setfacl -m "$dir_spec" "$data" || { log "无法设置 data 目录的 ACL（文件系统不支持 ACL？）"; exit 1; }

state="$HOME/.cache/workspace-mgr"
stamp="$state/files-acl.stamp"
mkdir -p "$state" || { log "无法创建 $state"; exit 1; }
next="$stamp.next"
rm -f -- "$next"
: > "$next" || { log "无法写时间戳"; exit 1; }

since=()
if [ -f "$stamp" ] && [ ! -L "$stamp" ]; then since=(-cnewer "$stamp"); fi

# 文件消失、权限变了之类的个别失败不算失败：下一轮还会再试
find "$data" -xdev -mindepth 1 -uid "$uid" "${since[@]}" \( \
    \( -type d -exec setfacl -m "$dir_spec" {} + \) -o \
    \( -type f -exec setfacl -m "$file_spec" {} + \) \) 2>/dev/null

mv -f -- "$next" "$stamp" || { log "无法更新时间戳"; exit 1; }
exit 0
