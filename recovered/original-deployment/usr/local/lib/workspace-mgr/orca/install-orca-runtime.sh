#!/bin/bash
# managed-by: workspace-mgr
# 安装工作区用的 Orca IDE 运行程序（/usr/bin/orca-ide）。root 执行，可重复执行。
#
# 用法：
#   install-orca-runtime.sh --check      只读检查，不要求 root，不修改任何东西
#   install-orca-runtime.sh --latest     只读：问 GitHub 最新的正式版，打印 version=… 和 sha256=…，查不到退出 1
#   install-orca-runtime.sh --dry-run    只打印将要做的事（要求 root）
#   install-orca-runtime.sh --fetch      只把要装的那一版下载到 /var/tmp 并核对，不安装（要求 root）。管理页面「更新 Orca」
#                                        的第一步：先把新版拿到手，再去停各套的 Orca，下载慢、下载失败都不打扰任何人
#   install-orca-runtime.sh              安装（已是目标版本或更新的版本则只收紧权限并检查）
#   以上安装、演练都可以加 --want 版本 SHA256：装这一版（面板在管理员的电脑上查好的最新版），不再自己去问
#
# 装哪一版（管理员 2026-12-07：「每次给客户安装时，orca 组件做成最新」）：默认是 GitHub 上 stablyai/orca 最新的正式版
# （releases/latest，不含预发布），SHA256 用 GitHub 给每个发布文件算的 digest；下载后（或用 /var/tmp 里的文件）
# 照样在要装的那个副本上核对，对不上就停。问不到 GitHub（这台服务器连不上 api.github.com）、又没给 --want 时，
# 装下面写死的 PINNED_VERSION：最后一次人工验收过的版本，也是最低要求（已装的比它旧，检查不通过）。
# 已装的版本比要装的新时不降级：2026-12-01 有台服务器被人手动换成了 1.4.285，降级会被 apt 拒绝，安装停在第 6 步。
set -euo pipefail
umask 022

PINNED_VERSION=1.4.249
PINNED_SHA256=3bdac16987c38e5527de8808f1ea2baa17bee92c347bcc09293ddc858986feab
API=https://api.github.com/repos/stablyai/orca/releases/latest
APP=/opt/Orca
LINK=/usr/bin/orca-ide
MIN_FREE_MB=3000

# 要装的这一版：VERSION、SHA256，和由它们算出来的文件名、下载地址、本机文件（set_target 设）。
# 下载不了时（例如这台服务器到 GitHub 的下载地址返回 504）：面板会把同一个文件传到 LOCAL，或者自己放到那里，
# 脚本校验 SHA256 对得上就直接用，不联网。
set_target() {
    VERSION=$1
    SHA256=$2
    DEB=orca-ide_${VERSION}_amd64.deb
    URL=https://github.com/stablyai/orca/releases/download/v${VERSION}/${DEB}
    LOCAL=/var/tmp/${DEB}
}
set_target "$PINNED_VERSION" "$PINNED_SHA256"

MODE=install
WANT_VERSION=
WANT_SHA256=

say() { printf '[orca-runtime] %s\n' "$*"; }
die() { printf '[orca-runtime] 停止：%s\n' "$*" >&2; exit 1; }
run() {
    if [ "$MODE" = dry-run ]; then printf '[dry-run] %s\n' "$*"; else "$@"; fi
}

usage() { echo "用法：$0 [--check|--latest|--dry-run|--fetch] [--want 版本 SHA256]" >&2; exit 2; }
valid_version() { [[ "$1" =~ ^[0-9]{1,6}(\.[0-9]{1,6}){1,3}$ ]]; }
valid_sha() { [[ "$1" =~ ^[0-9a-f]{64}$ ]]; }
while [ $# -gt 0 ]; do
    case "$1" in
        --check) MODE=check ;;
        --latest) MODE=latest ;;
        --dry-run) MODE=dry-run ;;
        --fetch) MODE=fetch ;;
        --want) [ $# -ge 3 ] || usage; WANT_VERSION=$2; WANT_SHA256=$3; shift 2 ;;
        *) usage ;;
    esac
    shift
done
if [ -n "$WANT_VERSION" ]; then
    case "$MODE" in install|dry-run|fetch) ;; *) usage ;; esac
    valid_version "$WANT_VERSION" && valid_sha "$WANT_SHA256" || die "--want 给的版本或 SHA256 不像样"
fi

# GitHub 上最新的正式版：打印「版本 SHA256」一行，问不到、样子不对返回 1。只读，不要求 root。
# 版本取 tag（v1.4.295 → 1.4.295），文件必须叫 orca-ide_<版本>_amd64.deb、下载地址必须是 URL 的那个样子、digest 是 sha256。
latest_info() {
    local json
    command -v python3 >/dev/null 2>&1 || return 1
    json=$(curl -fsSL --proto '=https' --tlsv1.2 --connect-timeout 15 --max-time 40 \
        -H 'Accept: application/vnd.github+json' "$API" 2>/dev/null) || return 1
    printf '%s' "$json" | python3 -I -c '
import json, re, sys
try:
    d = json.loads(sys.stdin.read(8 << 20))
except ValueError:
    sys.exit(1)
if not isinstance(d, dict) or d.get("draft") is not False or d.get("prerelease") is not False:
    sys.exit(1)
m = re.fullmatch(r"v([0-9]{1,6}(?:\.[0-9]{1,6}){1,3})", str(d.get("tag_name", "")))
if not m:
    sys.exit(1)
v = m.group(1)
name = "orca-ide_%s_amd64.deb" % v
url = "https://github.com/stablyai/orca/releases/download/v%s/%s" % (v, name)
for a in d.get("assets") or []:
    if isinstance(a, dict) and a.get("name") == name and a.get("browser_download_url") == url:
        digest = a.get("digest")
        if isinstance(digest, str) and re.fullmatch(r"sha256:[0-9a-f]{64}", digest):
            print(v, digest[7:])
            sys.exit(0)
sys.exit(1)
'
}

# 读 apt-get 的输出：每行原样打印（进服务器上的安装日志；面板不显示没有前缀的行），
# 另外把几条关键进度换成 [orca-runtime] 行，面板上才看得到装到哪了。
apt_progress() {
    local line got=0 conf=0 f
    while IFS= read -r line; do
        printf '%s\n' "$line"
        case $line in
            "Need to get "*) f=${line#Need to get }; say "要从软件源下载 ${f%% of archives*}" ;;
            Get:*) got=$((got + 1)); [ $((got % 20)) != 1 ] || say "正在下载第 $got 个包" ;;
            "Fetched "*) f=${line#Fetched }; say "下载完成，共 ${f%% in *}" ;;
            "Unpacking orca-ide "*) say "正在解包 orca-ide（文件多，要一两分钟）" ;;
            "Setting up "*) conf=$((conf + 1)); [ $((conf % 20)) != 1 ] || say "正在配置第 $conf 个包" ;;
            "E: "*) say "apt 报错：${line#E: }" ;;
        esac
    done
}

installed_version() {
    dpkg-query -W -f='${Version}' orca-ide 2>/dev/null || true
}

# 检查：全部通过返回 0；有问题时逐条打印并返回 1。只读。
check() {
    local bad=0 v n links sb
    v=$(installed_version)
    if [ -z "$v" ]; then say "没有安装 orca-ide 包"; return 1; fi
    if dpkg --compare-versions "$v" ge "$PINNED_VERSION"; then say "版本 $v"
    else say "版本 $v，比最低要求的 $PINNED_VERSION 旧"; bad=1; fi

    if [ -x "$LINK" ] && [ -f "$(readlink -f -- "$LINK" 2>/dev/null)" ]; then
        say "$LINK 可执行，指向 $(readlink -f -- "$LINK")"
    else
        say "$LINK 不存在或不可执行"; bad=1
    fi

    if [ -f "$APP/orca-ide" ]; then
        n=$(ldd "$APP/orca-ide" 2>&1 | grep -c 'not found' || true)
        if [ "$n" = 0 ]; then say "没有缺少的共享库"
        else say "有 $n 个共享库缺失（运行 ldd $APP/orca-ide | grep 'not found' 查看）"; bad=1; fi
    else
        say "找不到 $APP/orca-ide"; bad=1
    fi

    # 工作区用户都是普通用户。主程序和库对「其他人可写」，任何普通用户都能改写它们。
    n=$(find "$APP" ! -type l \( -perm -o+w \) -print 2>/dev/null | wc -l)
    if [ "$n" = 0 ]; then say "$APP 里没有对其他人可写的文件"
    else say "$APP 里有 $n 个对其他人可写的文件（需要收紧）"; bad=1; fi
    n=$(find "$APP" ! -type l ! -user root -print 2>/dev/null | wc -l)
    if [ "$n" = 0 ]; then say "$APP 里的文件都属于 root"
    else say "$APP 里有 $n 个文件不属于 root"; bad=1; fi

    sb=$(stat -c '%a %U' "$APP/chrome-sandbox" 2>/dev/null || true)
    if [ "$sb" = "4755 root" ]; then say "chrome-sandbox 权限正确（4755 root）"
    else say "chrome-sandbox 权限不是 4755 root（现在：${sb:-不存在}）"; bad=1; fi

    return "$bad"
}

if [ "$MODE" = check ]; then
    if check; then say "检查通过"; exit 0; fi
    say "检查没有通过"; exit 1
fi

if [ "$MODE" = latest ]; then
    info=$(latest_info) || { say "查不到 GitHub 上 Orca 的最新正式版" >&2; exit 1; }
    printf 'version=%s\nsha256=%s\n' "${info%% *}" "${info##* }"
    exit 0
fi

[ "$(id -u)" = 0 ] || die "需要以 root 运行（只读检查用 --check）"
# shellcheck disable=SC1091
( . /etc/os-release && [ "${ID:-}" = ubuntu ] && { [ "${VERSION_ID:-}" = 22.04 ] || [ "${VERSION_ID:-}" = 24.04 ] || [ "${VERSION_ID:-}" = 26.04 ]; } ) || die "只支持 Ubuntu 22.04、24.04 和 26.04"
[ "$(uname -m)" = x86_64 ] || die "只支持 x86_64"

# 装哪一版：面板给的 → GitHub 上最新的正式版 → 写死的测过的版本
if [ -n "$WANT_VERSION" ]; then
    set_target "$WANT_VERSION" "$WANT_SHA256"
    say "要装的版本：$VERSION（GitHub 上最新的正式版，面板在你的电脑上查到的）"
elif info=$(latest_info); then
    set_target "${info%% *}" "${info##* }"
    say "要装的版本：$VERSION（GitHub 上最新的正式版）"
else
    say "这台服务器查不到 GitHub 上 Orca 的最新版（连不上 api.github.com），改装测过的 $VERSION"
fi
if dpkg --compare-versions "$VERSION" lt "$PINNED_VERSION"; then
    say "$VERSION 比最低要求的 $PINNED_VERSION 还旧，改装 $PINNED_VERSION"
    set_target "$PINNED_VERSION" "$PINNED_SHA256"
fi

have=$(installed_version)

if [ "$MODE" = fetch ]; then
    if [ -n "$have" ] && dpkg --compare-versions "$have" ge "$VERSION"; then say "已经装了 $have，不用下载"; exit 0; fi
    if [ -f "$LOCAL" ] && [ ! -L "$LOCAL" ] && echo "$SHA256  $LOCAL" | sha256sum -c - >/dev/null 2>&1; then
        say "$LOCAL 已经在了，SHA256 校验通过"
        exit 0
    fi
    free=$(df -Pm /var/tmp | awk 'NR==2 {print $4}')
    [ "${free:-0}" -ge "$MIN_FREE_MB" ] || die "/var/tmp 可用空间不足 ${MIN_FREE_MB} MB（现在 ${free:-0} MB）"
    # 和安装时一样：只下载进全新的空目录，核对通过才改名成 LOCAL（改名不跟随链接，别人预先放的同名文件或链接被换掉）
    D=$(mktemp -d /var/tmp/orca-runtime.XXXXXX)
    trap 'rm -rf "$D"' EXIT
    say "下载 $DEB（约 200 MB）"
    rc=0
    curl -fsSL --proto '=https' --tlsv1.2 --connect-timeout 20 --retry 3 --retry-delay 5 --retry-all-errors \
        -o "$D/$DEB" "$URL" || rc=$?
    [ "$rc" = 0 ] || die "下载失败（curl 退出码 $rc，22 表示对方返回了错误，例如 504）。过一会儿再点更新；一直失败就在安装面板里重新安装，面板会从你的电脑下载再传上来"
    echo "$SHA256  $D/$DEB" | sha256sum -c - >/dev/null || die "SHA256 校验失败，不用它"
    chmod 0644 "$D/$DEB"
    mv -f -- "$D/$DEB" "$LOCAL"
    say "已下载并核对：$LOCAL"
    exit 0
fi

if [ "$have" = "$VERSION" ]; then
    say "已经安装 $VERSION，不重新下载"
elif [ -n "$have" ] && dpkg --compare-versions "$have" gt "$VERSION"; then
    say "现在装的是 $have，比要装的 $VERSION 新，保留不降级，只收紧权限并检查"
else
    [ -z "$have" ] || say "现在装的是 $have，将换成 $VERSION"
    # 不覆盖不属于这个包的同名命令
    if { [ -e "$LINK" ] || [ -L "$LINK" ]; } && [ -z "$have" ]; then
        case "$(readlink -- "$LINK" 2>/dev/null || true)" in
            /opt/Orca/*|/opt/orca-ide/*|/opt/orca/*) ;;
            *) die "$LINK 已存在且不是 Orca 安装的，不覆盖" ;;
        esac
    fi
    free=$(df -Pm /var/tmp | awk 'NR==2 {print $4}')
    [ "${free:-0}" -ge "$MIN_FREE_MB" ] || die "/var/tmp 可用空间不足 ${MIN_FREE_MB} MB（现在 ${free:-0} MB）"

    if [ "$MODE" = dry-run ]; then
        if [ -f "$LOCAL" ]; then say "[dry-run] 发现 $LOCAL，将校验 SHA256，对得上就不联网下载"
        else say "[dry-run] 将下载 $URL"; fi
        say "[dry-run] 将校验 SHA256 $SHA256"
        say "[dry-run] 将执行 apt-get install（会一并装依赖库，约需 1 GB 磁盘）"
    else
        # 下载文件只放进全新的空目录，不在里面运行任何东西
        D=$(mktemp -d /var/tmp/orca-runtime.XXXXXX)
        HB=
        trap '[ -z "$HB" ] || kill "$HB" 2>/dev/null; rm -rf "$D"' EXIT
        chmod 0755 "$D"
        if [ -f "$LOCAL" ] && echo "$SHA256  $LOCAL" | sha256sum -c - >/dev/null 2>&1; then
            say "使用本机已有的 $LOCAL（SHA256 校验通过），不联网下载"
            cp -- "$LOCAL" "$D/$DEB"
        else
            [ ! -e "$LOCAL" ] || say "$LOCAL 已存在但 SHA256 对不上，不用它，改为联网下载"
            say "下载 $DEB（约 200 MB）"
            rc=0
            curl -fsSL --proto '=https' --tlsv1.2 --connect-timeout 20 --retry 3 --retry-delay 5 --retry-all-errors \
                -o "$D/$DEB" "$URL" || rc=$?
            [ "$rc" = 0 ] || die "下载失败（curl 退出码 $rc，22 表示对方返回了错误，例如 504）。可以直接重新开始；一直失败就在你的电脑上下载 $URL ，上传到服务器的 $LOCAL ，再重新开始（脚本会校验 SHA256，对不上就不用）"
        fi
        echo "$SHA256  $D/$DEB" | sha256sum -c - >/dev/null || die "SHA256 校验失败，不安装"
        say "SHA256 校验通过"
        chmod 0644 "$D/$DEB"
        say "安装 orca-ide 和它依赖的库：新服务器要先从软件源下载几十到几百 MB，再解包约 1 GB，一般要 2 到 10 分钟"
        # 这几分钟里 apt 只有不带前缀的输出，面板上一行新内容都没有，看着像卡住（2026-11-23 新服务器上就被当成卡住了）。
        # 所以：关键进度由 apt_progress 换成面板能显示的行，另外每分钟报一次「还在装」。
        # 系统自动更新（unattended-upgrades）占着 apt 时最多等 10 分钟，等不到再失败。
        ( m=0; while sleep 60; do m=$((m + 1)); say "还在安装 orca-ide 和依赖库（已 $m 分钟）"; done ) &
        HB=$!
        rc=0
        DEBIAN_FRONTEND=noninteractive LC_ALL=C apt-get install -y "$D/$DEB" -o DPkg::Lock::Timeout=600 2>&1 | apt_progress || rc=$?
        kill "$HB" 2>/dev/null || true
        HB=
        [ "$rc" = 0 ] || die "apt-get 安装失败（退出码 $rc），原因见上面「apt 报错」那几行，apt 的完整输出在服务器上这次安装的日志里。如果是 apt 被系统自动更新占着，等它结束后直接重新开始"
    fi
fi

# 包里有一批文件是对所有人可写的，这里收紧。
# 注意：chown 会清掉文件的 setuid 位（Linux 对 root 也一样），所以 chrome-sandbox 的 4755 必须在 chown 之后重新设置。
# 第一次真机安装时发现：没有这一行，安装后检查会报"chrome-sandbox 权限不是 4755 root（现在：755 root）"。
if [ "$MODE" = dry-run ] || [ -d "$APP" ]; then
    run chown -R root:root "$APP"
    run chmod -R go-w "$APP"
    if [ "$MODE" = dry-run ] || [ -f "$APP/chrome-sandbox" ]; then run chmod 4755 "$APP/chrome-sandbox"; fi
    [ "$MODE" = dry-run ] || say "已收紧 $APP 的权限。以后升级这个包，要重新执行本脚本"
fi

if [ "$MODE" = dry-run ]; then
    say "[dry-run] 最后会做一次与 --check 相同的检查"
    exit 0
fi
check || die "安装后检查没有通过，见上面的提示"
# 面板传上来的、以前放的别的版本的安装包（每个 200 MB 左右）：只删 root 的普通文件，正在用的这一版留着
find /var/tmp -maxdepth 1 -type f -user root -name 'orca-ide_*_amd64.deb' ! -name "$DEB" -delete 2>/dev/null || true
say "完成：orca-ide $(installed_version) 可用"
