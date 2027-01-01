#!/bin/bash
# managed-by: workspace-mgr
# 在一套工作区里安装环境。由 wsNN-setup.service 以 wsNN 身份运行，沙箱、网络命名空间和 wsNN.service 完全一样：
# 只能写自己的家目录，没有 sudo，只能联网到公网。root 不替它写任何文件（NFR-06）。
#
# 做的事（每一步都可以重复执行，已经做好的会跳过）：
#   1. 家目录里建 data、Desktop 等目录。data 只有这个用户能进（0700）。删掉旧版本文件通道留下的 ~/.mutagen。
#   2. 远程桌面的口令（存在 ~/.config/workspace/rdp-password，管理员在这一套的终端里查看）。
#   3. （原来是 xrdp 的证书和配置。xrdp 已经拆到不以 wsNN 运行的 wsNN-xrdp.service，证书和配置由 workspace-ctl
#      放在 root 专用目录里，这里不再生成，见设计 10 第五节 b。）
#   工作区（没设 WS_ROLE，或 WS_ROLE=work。老的单元没有这个变量）：
#   4. 私有的 Chrome：把 root 下载好的 .deb 解包到 ~/.local/opt/google-chrome，桌面上放快捷方式。
#   5. PATH 和 npm 的全局目录。
#   6. 智能体：按 agents.conf 里固定的版本装进 ~/.npm-global；不走 npm 的（谷歌 Antigravity CLI）按官方发布清单装进 ~/.local/bin。
#   通讯区（WS_ROLE=comm，由通讯区的 drop-in 设上，设计 24）：不装 Chrome、不装智能体。
#   核对缓存里写死的微信 .deb 和 OCR wheel（SHA256），解包微信，离线装 OCR，写启动脚本、桌面图标和自启动。
#
# 退出码（wsNN-setup.service 的 SuccessExitStatus 是 100 到 107、116 到 123，workspace-ctl 只看这个数字）：
#   0                全部装好（通讯区是微信和 OCR 装好，没有智能体这一项）
#   100 + 位掩码     只有这些智能体没装上（codex=1 claude=2 grok=4 deepseek=8 antigravity=16），其余都装好了。通讯区不会用这个码
#   1                失败（目录、口令、Chrome，或通讯区的微信 / OCR 没做成）
#   75               只修智能体、单个智能体的安装更新卸载：这个账号里别的 npm 正在装全局包（多半是智能体自己在升级），
#                    等了 5 分钟还没完，没有动手
# 输出只进 journal（root 才能看），workspace-ctl 不转发。

set -u
umask 077

: "${WS_LIB:=/usr/local/lib/workspace-mgr/setup}"
: "${WS_CHROME_DEBS:=/var/cache/workspace-mgr/chrome-apt/cache/archives}"
AGENTS_CONF="$WS_LIB/agents.conf"
PARTIAL_BASE=100
NPM_PREFIX="$HOME/.npm-global"
CHROME_DIR="$HOME/.local/opt/google-chrome"
CHROME_BIN="$CHROME_DIR/opt/google/chrome"

log() { printf '[setup] %s\n' "$*" >&2; }
die() { log "失败：$*"; exit 1; }

# 家目录里的 PATH 和时区。工作区和通讯区都要。npm 的全局目录只有工作区用，不在这里。
ensure_shell_env() {
    if ! grep -qs 'workspace-mgr: PATH' "$HOME/.bashrc"; then
        {
            echo ''
            echo '# workspace-mgr: PATH（setup 加的，可以删）'
            echo 'export PATH="$HOME/.local/bin:$HOME/.npm-global/bin:$PATH"'
        } >> "$HOME/.bashrc"
    fi
    # 时区：每一套自己的，不改主机。单元里已经带了 TZ（环境特征可以改），这里只在 TZ 没设时兜底，不能覆盖单元给的值。
    if ! grep -qs 'workspace-mgr: TZ' "$HOME/.bashrc"; then
        {
            echo ''
            echo '# workspace-mgr: TZ（setup 加的，可以删）'
            echo '[ -n "${TZ:-}" ] || export TZ=America/Los_Angeles'
        } >> "$HOME/.bashrc"
    fi
}

# 绝对路径，字符有限，拒绝 .. 和结尾的斜杠。这些路径来自单元环境或本脚本的默认值。
safe_abs() {
    case "$1" in
        /[A-Za-z0-9/_.-]*) ;;
        *) return 1 ;;
    esac
    case "$1" in
        *..*|*/) return 1 ;;
    esac
    return 0
}

sha_of() {
    local out
    out=$(sha256sum -- "$1") || return 1
    printf '%s' "${out%% *}"
}

write_desktop() {
    local path=$1 name=$2 exec_line=$3 icon=$4
    {
        echo '[Desktop Entry]'
        echo 'Version=1.0'
        echo 'Type=Application'
        echo "Name=$name"
        echo "Exec=$exec_line"
        echo 'Terminal=false'
        if [ -n "$icon" ]; then echo "Icon=$icon"; fi
        echo 'StartupNotify=true'
    } > "$path" || return 1
    chmod 755 "$path"
}

# 通讯区（设计 24）：核对 root 放好的微信 .deb 和 OCR wheel，解包、离线安装，写启动脚本和自启动。
# 不装 Chrome，不装智能体。清单和缓存都是 root 的，这里只读；家目录里的文件由这一套自己写。
setup_comm() {
    : "${WS_COMM_CACHE:=/var/cache/workspace-mgr/comm}"
    : "${WS_COMM_SPEC:=/usr/local/lib/workspace-mgr/comm/comm-packages.json}"
    : "${WS_WXBRIDGE:=/usr/local/lib/workspace-mgr/wxbridge}"
    safe_abs "$WS_COMM_CACHE" || die "通讯区缓存路径不对"
    safe_abs "$WS_COMM_SPEC" || die "通讯区软件清单路径不对"
    safe_abs "$WS_WXBRIDGE" || die "微信桥路径不对"
    [ -x "$WS_WXBRIDGE/wxbridge" ] || die "没有装微信桥"
    [ -f "$WS_COMM_SPEC" ] && [ ! -L "$WS_COMM_SPEC" ] || die "没有通讯区软件清单"

    ensure_shell_env
    export PATH="$HOME/.local/bin:$PATH"

    local spec_text status
    spec_text=$(python3 - "$WS_COMM_SPEC" <<'PY'
import json, os, re, sys
name_re = re.compile(r"[A-Za-z0-9][A-Za-z0-9._+-]{0,200}\Z")
sha_re = re.compile(r"[0-9a-f]{64}\Z")
ver_re = re.compile(r"[0-9]+(\.[0-9]+){1,3}\Z")
try:
    path = sys.argv[1]
    if len(path) > 400 or os.path.islink(path) or os.path.getsize(path) > 1048576:
        sys.exit(2)
    raw = json.load(open(path, encoding="utf-8"))
    wechat = raw["wechat"]
    wheels = raw["wheels"]
    if not isinstance(wechat, dict) or not isinstance(wheels, list) or not wheels:
        sys.exit(2)
    seen = set()
    rows = [("WECHAT", wechat)] + [("WHEEL", item) for item in wheels]
    for kind, item in rows:
        if not isinstance(item, dict):
            sys.exit(2)
        name, sha = item.get("file"), item.get("sha256")
        if not isinstance(name, str) or name_re.fullmatch(name) is None:
            sys.exit(2)
        if not isinstance(sha, str) or sha_re.fullmatch(sha) is None or name in seen:
            sys.exit(2)
        seen.add(name)
        if kind == "WECHAT":
            ver = item.get("version")
            if not isinstance(ver, str) or ver_re.fullmatch(ver) is None or not name.endswith(".deb"):
                sys.exit(2)
            sys.stdout.write("WECHAT %s %s %s\n" % (name, sha, ver))
        else:
            if not name.endswith(".whl"):
                sys.exit(2)
            sys.stdout.write("WHEEL %s %s\n" % (name, sha))
except Exception:
    sys.exit(2)
PY
)
    status=$?
    [ "$status" -eq 0 ] && [ -n "$spec_text" ] || die "通讯区软件清单不对"

    local wechat_file="" wechat_sha="" wechat_ver=""
    local -a wheel_files=() wheel_shas=()
    local kind a b c
    while read -r kind a b c; do
        [ -n "${kind:-}" ] || continue
        case "$kind" in
            WECHAT)
                [ -z "$wechat_file" ] || die "通讯区软件清单不对"
                wechat_file=$a
                wechat_sha=$b
                wechat_ver=$c
                ;;
            WHEEL)
                [ -n "$a" ] && [ -n "$b" ] && [ -z "${c:-}" ] || die "通讯区软件清单不对"
                wheel_files+=("$a")
                wheel_shas+=("$b")
                ;;
            *) die "通讯区软件清单不对" ;;
        esac
    done <<< "$spec_text"
    [ -n "$wechat_file" ] && [ "${#wheel_files[@]}" -ge 1 ] || die "通讯区软件清单不对"

    local name_re='^[A-Za-z0-9][A-Za-z0-9._+-]{0,200}$'
    local sha_re='^[0-9a-f]{64}$'
    [[ "$wechat_file" =~ $name_re && "$wechat_sha" =~ $sha_re && "$wechat_ver" =~ ^[0-9]+(\.[0-9]+){1,3}$ ]] \
        || die "通讯区软件清单不对"
    local i
    for i in "${!wheel_files[@]}"; do
        [[ "${wheel_files[$i]}" =~ $name_re && "${wheel_shas[$i]}" =~ $sha_re && "${wheel_files[$i]}" == *.whl ]] \
            || die "通讯区软件清单不对"
    done

    local deb="$WS_COMM_CACHE/$wechat_file"
    [ -f "$deb" ] && [ ! -L "$deb" ] || die "缓存里没有微信安装包"
    local got
    got=$(sha_of "$deb") || die "核对微信安装包失败"
    [ "$got" = "$wechat_sha" ] || die "微信安装包和写死的版本不一致"

    local WECHAT_DIR="$HOME/.local/opt/wechat"
    local WECHAT_BIN="$WECHAT_DIR/opt/wechat/wechat"
    if [ "$(cat "$WECHAT_DIR/.deb-sha256" 2>/dev/null)" != "$wechat_sha" ] || [ ! -x "$WECHAT_BIN" ]; then
        local new="$HOME/.local/opt/.wechat-new.$$"
        rm -rf "$new"
        mkdir -p "$new" || die "无法创建微信目录"
        dpkg-deb -x "$deb" "$new" || { rm -rf "$new"; die "微信解包失败"; }
        [ -x "$new/opt/wechat/wechat" ] && [ ! -L "$new/opt/wechat/wechat" ] || { rm -rf "$new"; die "解包后找不到微信"; }
        rm -rf "$new/etc" "$new/usr/share/man" "$new/usr/share/doc" "$new/usr/bin"
        printf '%s' "$wechat_ver" > "$new/.deb-version"
        printf '%s' "$wechat_sha" > "$new/.deb-sha256"
        rm -rf "$WECHAT_DIR.old"
        if [ -e "$WECHAT_DIR" ]; then mv "$WECHAT_DIR" "$WECHAT_DIR.old" || die "无法替换旧的微信"; fi
        mv "$new" "$WECHAT_DIR" || die "无法放置微信"
        rm -rf "$WECHAT_DIR.old"
        log "微信 $wechat_ver 已解包到自己的家目录"
    fi

    local -a wheel_paths=()
    local w
    for i in "${!wheel_files[@]}"; do
        w="$WS_COMM_CACHE/${wheel_files[$i]}"
        [ -f "$w" ] && [ ! -L "$w" ] || die "缓存里没有 OCR 离线包"
        got=$(sha_of "$w") || die "核对 OCR 离线包失败"
        [ "$got" = "${wheel_shas[$i]}" ] || die "OCR 离线包和写死的版本不一致"
        wheel_paths+=("$w")
    done

    local PYLIB="$HOME/.local/share/wxbridge/pylib"
    local stamp="$PYLIB/.wheels-stamp"
    local want_stamp
    want_stamp=$(printf '%s\n' "${wheel_shas[@]}" | sort | sha256sum | awk '{print $1}')
    mkdir -p "$PYLIB" "$HOME/.wxbridge" || die "无法创建微信桥目录"
    chmod 700 "$HOME/.wxbridge" || die "无法设置目录权限"
    if [ "$(cat "$stamp" 2>/dev/null)" = "$want_stamp" ] && compgen -G "$PYLIB/*.dist-info" >/dev/null; then
        log "OCR 已装好"
    else
        command -v pip3 >/dev/null 2>&1 || die "没有 pip3（先在主机上安装 python3-pip）"
        pip3 install --no-index --no-deps --no-cache-dir --disable-pip-version-check \
            --target "$PYLIB" -- "${wheel_paths[@]}" >&2 || die "OCR 安装失败"
        compgen -G "$PYLIB/*.dist-info" >/dev/null || die "OCR 安装失败"
        printf '%s' "$want_stamp" > "$stamp" || die "无法记录 OCR 版本"
        log "OCR 已安装"
    fi

    cat > "$HOME/.local/bin/wechat-start" <<'EOF' || die "无法写入微信启动脚本"
#!/bin/sh
export DISPLAY="${DISPLAY:-:1}"
export XDG_RUNTIME_DIR="${XDG_RUNTIME_DIR:-$HOME/.cache/xdg-run}"
mkdir -p "$XDG_RUNTIME_DIR" || exit 1
chmod 700 "$XDG_RUNTIME_DIR" || exit 1
if [ -z "${DBUS_SESSION_BUS_ADDRESS:-}" ]; then
    sp=$(pgrep -u "$(id -u)" -x xfce4-session | head -1)
    if [ -n "$sp" ]; then
        addr=$(tr '\0' '\n' < "/proc/$sp/environ" | sed -n 's/^DBUS_SESSION_BUS_ADDRESS=//p' | head -1)
        [ -n "$addr" ] && export DBUS_SESSION_BUS_ADDRESS="$addr"
    fi
fi
cd "$HOME/.local/opt/wechat/opt/wechat" || exit 1
mkdir -p "$HOME/.wxbridge" || exit 1
exec ./wechat >> "$HOME/.wxbridge/wechat-start.log" 2>&1
EOF
    chmod 755 "$HOME/.local/bin/wechat-start"

    # 微信的图标：.deb 自带的 hicolor 图标里，文件名正是 wechat.png 的取最大的一张（路径里的 16x16、256x256、512x512 按版本号排，
    # 最后一个最大）。4.6.1-comm 不看文件名，512x512 那一档只有 wechat-browser.png（微信内置浏览器的图标），取错了（D1-6）。
    # 没有 wechat.png 再退回别的 hicolor 图标，再退回 opt/wechat 下随便一张 png；都没有就用图标主题里的通用聊天图标，
    # 不让桌面上显示成普通文件（D1-4）。两个微信桥图标用图标主题里的标准名字。
    local icon=""
    icon=$(find "$WECHAT_DIR" -type f -path '*/icons/hicolor/*/apps/wechat.png' 2>/dev/null | sort -V | tail -n 1)
    [ -n "$icon" ] || icon=$(find "$WECHAT_DIR" -type f -path '*/icons/hicolor/*/apps/*.png' 2>/dev/null | sort -V | tail -n 1)
    [ -n "$icon" ] || icon=$(find "$WECHAT_DIR/opt/wechat" -type f -name '*.png' 2>/dev/null | sort | head -1)
    case "$icon" in
        "$WECHAT_DIR"/*) [ -f "$icon" ] && [ ! -L "$icon" ] || icon="" ;;
        *) icon="" ;;
    esac
    [ -n "$icon" ] || icon=internet-chat

    local bridge="$WS_WXBRIDGE/wxbridge"
    write_desktop "$HOME/Desktop/wechat.desktop" "微信" "\"$HOME/.local/bin/wechat-start\"" "$icon" \
        || die "无法写入桌面快捷方式"
    cp "$HOME/Desktop/wechat.desktop" "$HOME/.local/share/applications/wechat.desktop" || die "无法写入桌面快捷方式"
    write_desktop "$HOME/Desktop/wxbridge-calibrate.desktop" "校准微信桥" "\"$bridge\" calibrate" "preferences-system" \
        || die "无法写入桌面快捷方式"
    write_desktop "$HOME/Desktop/wxbridge-pause.desktop" "暂停/恢复微信桥" "\"$bridge\" pause" "media-playback-pause" \
        || die "无法写入桌面快捷方式"
    # 微信桥诊断（设计 24 D0）：在微信窗口旁边开一个终端窗口，按提示一步步做。窗口标题和 wxbridge_lib/x11.py 里的 TERMINAL_TITLE 一致
    # （诊断靠它把键盘焦点还给这个窗口）；窗口放在屏幕右边 1030 像素处、52 列宽，不压住左边的微信窗口（1600x900 的桌面）；
    # --hold：出错退出时窗口也留着，看得到原因。
    write_desktop "$HOME/Desktop/wxbridge-diag.desktop" "微信桥诊断" \
        "xfce4-terminal --title=微信桥诊断 --geometry=52x44+1030+0 --hide-menubar --hold -x \"$bridge\" diag run" \
        "utilities-terminal" || die "无法写入桌面快捷方式"
    cp "$HOME/Desktop/wxbridge-diag.desktop" "$HOME/.local/share/applications/wxbridge-diag.desktop" \
        || die "无法写入桌面快捷方式"
    cp "$HOME/Desktop/wxbridge-calibrate.desktop" "$HOME/.local/share/applications/wxbridge-calibrate.desktop" \
        || die "无法写入桌面快捷方式"
    cp "$HOME/Desktop/wxbridge-pause.desktop" "$HOME/.local/share/applications/wxbridge-pause.desktop" \
        || die "无法写入桌面快捷方式"

    # 自启动是配置，不是拿来双击的，不用可执行位。Xfce 登录时会拉起微信和微信桥。
    # 微信桥这一行不带参数：入口自己当看守脚本（D3-5）。组件开关关着时不拉起主循环，打开后才跑。
    cat > "$HOME/.config/autostart/wechat.desktop" <<EOF || die "无法写入自启动"
[Desktop Entry]
Version=1.0
Type=Application
Name=微信
Exec=$HOME/.local/bin/wechat-start
Terminal=false
X-GNOME-Autostart-enabled=true
EOF
    cat > "$HOME/.config/autostart/wxbridge.desktop" <<EOF || die "无法写入自启动"
[Desktop Entry]
Version=1.0
Type=Application
Name=微信桥
Exec=$bridge
Terminal=false
X-GNOME-Autostart-enabled=true
EOF
    chmod 644 "$HOME/.config/autostart/wechat.desktop" "$HOME/.config/autostart/wxbridge.desktop"
    log "完成"
    exit 0
}

# ---------------------------------------------------------------- 智能体（第 5、6 步，也是「只修智能体」模式）
# PATH、时区和 npm 的全局目录
prepare_npm() {
    ensure_shell_env
    grep -qs '^prefix=' "$HOME/.npmrc" || echo "prefix=$NPM_PREFIX" >> "$HOME/.npmrc"
    mkdir -p "$NPM_PREFIX" || die "无法创建 npm 全局目录"
    export PATH="$HOME/.local/bin:$NPM_PREFIX/bin:$PATH"
}

# 返回 0 = 这个智能体可用
install_agent() {
    local id=$1 pkg=$2 ver=$3 bin=$4 check=$5 want out
    if is_native "$id"; then
        [ "$pkg" = "native:$id" ] && { [ "$check" = - ] || [ -z "$check" ]; } || { log "$id：agents.conf 里这一行不对，不安装"; return 1; }
        install_native "$id" "$ver" "$bin"
        return
    fi
    # 已经装过也照样装一遍（覆盖成 agents.conf 里写的版本，现在是 latest）：这一套自己的东西，管理员要求直接覆盖，不跳过。
    case "$check" in
        -|'') ;;
        maintainer:*)
            want=${check#maintainer:}
            out=$(timeout 90 npm view "$pkg@$ver" maintainers --json 2>/dev/null) || { log "$id：查不到 $pkg@$ver"; return 1; }
            case "$out" in
                *"$want"*) ;;
                *) log "$id：包的维护者对不上，来源没有核实，不安装"; return 1 ;;
            esac
            ;;
        *) log "$id：不认识的核对方式，不安装"; return 1 ;;
    esac
    timeout 900 npm install -g --prefix "$NPM_PREFIX" --no-fund --no-audit --loglevel=error "$pkg@$ver" >&2 \
        || { log "$id：npm 安装失败"; return 1; }
    agent_usable "$id" "$bin" || { log "$id：装好了但命令文件不对"; return 1; }
    # 再真的跑一次。内存吃紧时可能很久才回来：超时只记一句，文件检查已经过了，按装好算
    timeout 180 "$NPM_PREFIX/bin/$bin" --version >/dev/null 2>&1
    case $? in
        0) ;;
        124) log "$id：版本检查 3 分钟没回来（内存吃紧时常见），命令文件检查通过，按装好算" ;;
        *) log "$id：装好了但运行不起来"; return 1 ;;
    esac
    log "$id $ver 已安装"
    return 0
}

# 命令能不能用：和 workspace-ctl 状态里的判断同一个标准，只看文件、不运行。2026-12-03 客户机：内存吃紧时
# `codex --version` 60 秒没回来，好好的 Codex 被当成坏的去重装。~/.npm-global/bin/<命令> 跟着链接走到底，
# 要落在 ~/.npm-global 里、是普通文件、可执行、属主是自己；Claude Code 还要不小于 4096 字节（小于是安装前的占位文件）。
# file_ok 路径 必须在其下的目录 id
file_ok() {
    local f size min=1
    [ "$3" = claude ] && min=4096
    f=$(readlink -f -- "$1" 2>/dev/null) || return 1
    case "$f" in "$2"/*) ;; *) return 1 ;; esac
    [ -f "$f" ] && [ -x "$f" ] && [ -O "$f" ] || return 1
    size=$(stat -c %s -- "$f" 2>/dev/null) || return 1
    [ "$size" -ge "$min" ]
}

agent_usable() {
    local root
    if is_native "$1"; then native_ok "$2"; return; fi
    root=$(readlink -f -- "$NPM_PREFIX" 2>/dev/null) || return 1
    file_ok "$NPM_PREFIX/bin/$2" "$root" "$1"
}

# ---------------------------------------------------------------- 不走 npm 的智能体
# agents.conf 里包名写 native:<id>、版本写 latest、核对写 -。现在只有谷歌 Antigravity CLI（id antigravity，命令 agy）：
# 管理员 2026-12-07 要加「谷歌的反重力」。它不是 npm 包，官方的装法是 curl https://antigravity.google/cli/install.sh | bash。
# 这里照那个脚本的步骤自己做一遍，不把下载来的脚本交给 shell：读发布清单（版本、下载地址、SHA-512）→ 下载压缩包 →
# 核对 SHA-512 → 只取出 antigravity 这一个文件 → 换进 ~/.local/bin/agy（同一个文件系统里改名，正在跑的 agy 不受影响）。
# 清单和压缩包都只走 HTTPS，下载地址只认谷歌的这个前缀。装好以后 agy 每次运行会在后台自己更新这个文件，
# 页面上的「更新」就是再照清单装一遍当时的最新版。登录信息在 ~/.gemini，卸载不删。
AGY_MANIFEST_BASE=https://antigravity-cli-auto-updater-974169037036.us-central1.run.app/manifests
AGY_URL_PREFIX=https://storage.googleapis.com/antigravity-public/antigravity-cli/
NATIVE_BIN_DIR="$HOME/.local/bin"
NATIVE_MIN_SIZE=1048576

is_native() { [ "$1" = antigravity ]; }

# 和 workspace-ctl 状态里的判断同一个标准：~/.local 和 ~/.local/bin 不是链接，命令是普通文件（不是链接）、可执行、
# 属主是自己、不小于 1 MiB（下载到一半的、被截断的不算）
native_ok() {
    local f="$NATIVE_BIN_DIR/$1" size
    [ -d "$HOME/.local" ] && [ ! -L "$HOME/.local" ] && [ -d "$NATIVE_BIN_DIR" ] && [ ! -L "$NATIVE_BIN_DIR" ] || return 1
    [ -f "$f" ] && [ ! -L "$f" ] && [ -x "$f" ] && [ -O "$f" ] || return 1
    size=$(stat -c %s -- "$f" 2>/dev/null) || return 1
    [ "$size" -ge "$NATIVE_MIN_SIZE" ]
}

# 上次没做完留下的下载目录、换文件用的临时文件（1 小时以前的，正在进行的另一次还要用）
clean_native() {
    local bin=$1
    [ -d "$HOME/.cache" ] && [ ! -L "$HOME/.cache" ] && \
        find "$HOME/.cache" -mindepth 1 -maxdepth 1 -mmin +60 -name 'ws-agy.??????' -exec rm -rf -- {} + 2>/dev/null
    [ -d "$NATIVE_BIN_DIR" ] && [ ! -L "$NATIVE_BIN_DIR" ] && \
        find "$NATIVE_BIN_DIR" -mindepth 1 -maxdepth 1 -mmin +60 -name ".$bin.new.*" -exec rm -f -- {} + 2>/dev/null
    return 0
}

# 发布清单（一小段 JSON）→ 「版本 下载地址 SHA-512」一行。字段不像样、地址不是谷歌那个前缀的，返回 1。
parse_agy_manifest() {
    python3 -I -c '
import json, re, sys
try:
    data = json.loads(sys.stdin.read(65536))
except ValueError:
    sys.exit(1)
if not isinstance(data, dict):
    sys.exit(1)
v, u, h = data.get("version"), data.get("url"), data.get("sha512")
if not (isinstance(v, str) and re.fullmatch(r"[0-9]{1,6}(\.[0-9]{1,6}){1,3}[0-9A-Za-z.+-]{0,40}", v)):
    sys.exit(1)
if not (isinstance(u, str) and u.startswith(sys.argv[1]) and ".." not in u
        and re.fullmatch(r"https://[A-Za-z0-9./_+-]{1,400}\.tar\.gz", u)):
    sys.exit(1)
if not (isinstance(h, str) and re.fullmatch(r"[0-9a-f]{128}", h)):
    sys.exit(1)
print(v, u, h)
' "$AGY_URL_PREFIX"
}

# 谷歌的发布清单里当时的最新版：输出「版本 下载地址 SHA-512」一行。读不到返回 1，看不懂返回 2（各记一句）。
agy_release() {
    local id=$1 platform manifest
    case "$(uname -m)" in
        x86_64|amd64) platform=linux_amd64 ;;
        aarch64|arm64) platform=linux_arm64 ;;
        *) log "$id：不支持这种处理器"; return 1 ;;
    esac
    manifest=$(timeout 120 curl -fsSL --proto '=https' --tlsv1.2 --connect-timeout 20 --max-time 60 --retry 2 \
        "$AGY_MANIFEST_BASE/$platform.json" 2>/dev/null) || { log "$id：连不上谷歌的发布服务器，读不到最新版本"; return 1; }
    printf '%s' "$manifest" | parse_agy_manifest || { log "$id：谷歌的发布清单看不懂"; return 2; }
}

# 返回 0 = 装好了、能用
install_native() {
    local id=$1 ver=$2 bin=$3 parsed version url sha512 stage actual rc size
    [ "$id" = antigravity ] || { log "$id：不认识的安装方式"; return 1; }
    [ "$ver" = latest ] || { log "$id：只能装最新版（agents.conf 里版本要写 latest）"; return 1; }
    parsed=$(agy_release "$id") || { log "$id：没有拿到发布清单，不安装"; return 1; }
    read -r version url sha512 <<< "$parsed"
    mkdir -p "$NATIVE_BIN_DIR" "$HOME/.cache" || { log "$id：建不了 ~/.local/bin"; return 1; }
    [ ! -L "$HOME/.local" ] && [ ! -L "$NATIVE_BIN_DIR" ] && [ ! -L "$HOME/.cache" ] || { log "$id：~/.local/bin 或 ~/.cache 是链接，不安装"; return 1; }
    clean_native "$bin"
    stage=$(mktemp -d "$HOME/.cache/ws-agy.XXXXXX") || { log "$id：建不了下载目录"; return 1; }
    log "$id：下载 $version（约 100 MB）"
    rc=0
    timeout 900 curl -fsSL --proto '=https' --tlsv1.2 --connect-timeout 20 --retry 2 -o "$stage/agy.tar.gz" "$url" 2>/dev/null || rc=$?
    if [ "$rc" != 0 ]; then rm -rf -- "$stage"; log "$id：下载失败（curl 退出码 $rc）"; return 1; fi
    actual=$(sha512sum -- "$stage/agy.tar.gz" 2>/dev/null) || actual=
    if [ "${actual%% *}" != "$sha512" ]; then rm -rf -- "$stage"; log "$id：下载来的文件 SHA-512 对不上，不安装"; return 1; fi
    if ! tar -xzf "$stage/agy.tar.gz" -C "$stage" --no-same-owner --no-same-permissions antigravity 2>/dev/null \
            || [ ! -f "$stage/antigravity" ] || [ -L "$stage/antigravity" ]; then
        rm -rf -- "$stage"; log "$id：压缩包里没有 antigravity 这个程序"; return 1
    fi
    size=$(stat -c %s -- "$stage/antigravity" 2>/dev/null) || size=0
    if [ "$size" -lt "$NATIVE_MIN_SIZE" ] || ! chmod 0700 "$stage/antigravity"; then
        rm -rf -- "$stage"; log "$id：压缩包里的程序不对，不安装"; return 1
    fi
    # 先在下载目录里真的跑一次（和 npm 的一样，这一次不让它顺手去查更新），跑不起来就不换掉现在那个
    AGY_CLI_DISABLE_AUTO_UPDATE=1 timeout 180 "$stage/antigravity" --version >/dev/null 2>&1
    case $? in
        0) ;;
        124) log "$id：版本检查 3 分钟没回来（内存吃紧时常见），文件检查通过，按装好算" ;;
        *) rm -rf -- "$stage"; log "$id：下载来的程序运行不起来，没有换掉原来的"; return 1 ;;
    esac
    mv -f -- "$stage/antigravity" "$NATIVE_BIN_DIR/.$bin.new.$$" \
        && mv -fT -- "$NATIVE_BIN_DIR/.$bin.new.$$" "$NATIVE_BIN_DIR/$bin" || rc=1
    rm -rf -- "$stage"
    rm -f -- "$NATIVE_BIN_DIR/.$bin.new.$$"
    [ "$rc" = 0 ] || { log "$id：放不进 ~/.local/bin"; return 1; }
    native_ok "$bin" || { log "$id：装好了但命令文件不对"; return 1; }
    log "$id $version 已安装"
    return 0
}

uninstall_native() {
    local id=$1 bin=$2
    rm -f -- "$NATIVE_BIN_DIR/$bin" || return 1
    [ -d "$HOME/.cache" ] && [ ! -L "$HOME/.cache" ] && \
        find "$HOME/.cache" -mindepth 1 -maxdepth 1 -name 'ws-agy.??????' -exec rm -rf -- {} + 2>/dev/null
    [ -d "$NATIVE_BIN_DIR" ] && [ ! -L "$NATIVE_BIN_DIR" ] && \
        find "$NATIVE_BIN_DIR" -mindepth 1 -maxdepth 1 -name ".$bin.new.*" -exec rm -f -- {} + 2>/dev/null
    return 0
}

# 这个账号里有没有别的 npm 正在装、删智能体或全局包（Claude Code 自己升级就是后台跑一个 npm install -g）。有就输出进程号。
# 只看自己的进程（单元的 ProtectProc=invisible 也只让看到这些）。npm 启动后把进程标题改成「npm install <包>」，
# -g、--prefix 这些选项就看不到了（2026-12-04 在 ws01 上看真的 npm 核对过），所以把参数连成一行来比：
# 安装类的 npm 命令，并且带着 -g / --global / 这一套的 prefix，或者提到 agents.conf 里的某个智能体包。
# 项目里普通的 npm install（不带这些）不算，免得别人在编项目时「重装智能体」白等。
# 只认命令行开头就是 npm 的进程（标题「npm …」、npm 本身，或 node 跑 npm / npm-cli.js）：别的进程的参数里
# 恰好写着这些字（比如 bash -c '…npm install -g…' 的外壳）不算。
npm_busy() {
    local p line pkg hit a0 a1
    local -a pkgs=()
    if [ -r "$AGENTS_CONF" ]; then
        while IFS='|' read -r _ pkg _ _ _; do
            case "$pkg" in ''|'#'*|*[!A-Za-z0-9@/._-]*) ;; *) pkgs+=("$pkg") ;; esac
        done < "$AGENTS_CONF"
    fi
    for p in /proc/[0-9]*; do
        [ "${p#/proc/}" != "$$" ] && [ -O "$p" ] || continue
        line=" $(tr '\0' ' ' < "$p/cmdline" 2>/dev/null) " || continue
        read -r a0 a1 _ <<< "$line"
        case "${a0##*/}" in
            npm|npm-cli.js) ;;
            node|nodejs) case "${a1##*/}" in npm|npm-cli.js) ;; *) continue ;; esac ;;
            *) continue ;;
        esac
        case "$line" in
            *" install "*|*" i "*|*" add "*|*" update "*|*" up "*|*" upgrade "*|*" uninstall "*|*" un "*|*" remove "*|*" rm "*) ;;
            *) continue ;;
        esac
        hit=0
        case "$line" in
            *" -g "*|*" --global "*|*" --global=true "*|*" --location=global "*|*" --location global "*|*" --prefix $NPM_PREFIX "*|*" --prefix=$NPM_PREFIX "*) hit=1 ;;
        esac
        for pkg in ${pkgs[@]+"${pkgs[@]}"}; do
            case "$line" in *" $pkg "*|*" $pkg@"*) hit=1 ;; esac
        done
        if [ "$hit" = 1 ]; then
            printf '%s\n' "${p#/proc/}"
            return 0
        fi
    done
    return 1
}

# 别的 npm 在装全局包时不动手，等它结束：最多 WS_NPM_WAIT 秒（默认 5 分钟），到时还在就返回 1。
# 2026-12-03 客户机：Claude Code 自己的升级在内存吃紧时卡了 70 分钟，期间「重装智能体」又跑了一个 npm，
# 把前一个挪开的旧版（当时唯一能用的）删掉了。
NPM_BUSY_EXIT=75
wait_npm_idle() {
    local limit=${WS_NPM_WAIT:-300} poll=${WS_NPM_POLL:-10} waited=0 pid secs
    case "$limit" in ''|*[!0-9]*) limit=300 ;; esac
    case "$poll" in ''|0|*[!0-9]*) poll=10 ;; esac
    while pid=$(npm_busy); do
        if [ "$waited" -ge "$limit" ]; then
            secs=$(ps -o etimes= -p "$pid" 2>/dev/null | tr -dc 0-9)
            log "另一个 npm 还在装全局包（进程 $pid，已运行 $(( ${secs:-0} / 60 )) 分钟），多半是智能体自己在升级。没有动它"
            return 1
        fi
        [ "$waited" != 0 ] || log "另一个 npm 正在装全局包（进程 $pid），等它结束，最多 $((limit / 60)) 分钟"
        sleep "$poll"
        waited=$((waited + poll))
    done
    return 0
}

# 包目录里 package.json 的 bin 写的这个命令的相对路径（不能是绝对路径、不能带 ..）
pkg_bin() {
    [ -f "$1/package.json" ] && [ ! -L "$1/package.json" ] || return 1
    python3 -I -c '
import json, sys
try:
    with open(sys.argv[1], encoding="utf-8") as f:
        data = json.load(f)
except (OSError, ValueError):
    sys.exit(1)
b = data.get("bin") if isinstance(data, dict) else None
rel = None
if isinstance(b, dict):
    rel = b.get(sys.argv[2])
elif isinstance(b, str) and str(data.get("name", "")).split("/")[-1] == sys.argv[2]:
    rel = b
if not isinstance(rel, str) or not rel or rel.startswith("/") or ".." in rel.split("/") or any(c in rel for c in "\n\r\0"):
    sys.exit(1)
print(rel[2:] if rel.startswith("./") else rel)
' "$1/package.json" "$2"
}

# npm 升级到一半断了：包目录被挪成 .<名字>-XXXXXXXX（旧版，多半能用），命令链接被挪开或指向占位文件。
# 先把能用的接回来，不再跑 npm：再跑一次 npm 会把同名的挪开目录直接删掉（名字是按路径算的，每次一样）。
# 包目录本身是好的就只接回命令链接；否则用挪开的旧版里最新的、能用的那一份换掉坏的包目录。接好返回 0。
restore_agent() {
    local id=$1 pkg=$2 bin=$3 parent name dest cand best= rel real
    is_native "$id" && return 1
    case "$pkg" in
        @*/*) parent="$NPM_PREFIX/lib/node_modules/${pkg%%/*}"; name=${pkg#*/} ;;
        *) parent="$NPM_PREFIX/lib/node_modules"; name=$pkg ;;
    esac
    dest="$parent/$name"
    [ -d "$parent" ] && [ ! -L "$parent" ] && [ -d "$NPM_PREFIX/bin" ] && [ ! -L "$NPM_PREFIX/bin" ] || return 1
    [ ! -d "$NPM_PREFIX/bin/$bin" ] || [ -L "$NPM_PREFIX/bin/$bin" ] || return 1
    if [ -d "$dest" ] && [ ! -L "$dest" ] && rel=$(pkg_bin "$dest" "$bin") && real=$(readlink -f -- "$dest") \
            && file_ok "$dest/$rel" "$real" "$id"; then
        ln -sfn -- "../lib/node_modules/$pkg/$rel" "$NPM_PREFIX/bin/$bin" && agent_usable "$id" "$bin" || return 1
        log "$id 的命令链接不见了，已经接回去"
        return 0
    fi
    for cand in "$parent/.$name-"????????; do
        [ -d "$cand" ] && [ ! -L "$cand" ] || continue
        rel=$(pkg_bin "$cand" "$bin") && real=$(readlink -f -- "$cand") && file_ok "$cand/$rel" "$real" "$id" || continue
        [ -z "$best" ] || [ "$cand" -nt "$best" ] && best=$cand
    done
    [ -n "$best" ] || return 1
    rel=$(pkg_bin "$best" "$bin") || return 1
    if [ -e "$dest" ] || [ -L "$dest" ]; then rm -rf -- "$dest" || return 1; fi
    mv -T -- "$best" "$dest" || return 1
    ln -sfn -- "../lib/node_modules/$pkg/$rel" "$NPM_PREFIX/bin/$bin" && agent_usable "$id" "$bin" || return 1
    log "$id 上次升级没做完，换回了挪开的旧版"
    return 0
}

# npm 升级全局包时先把旧的挪成「. + 名字 + - + 8 位」（包目录和命令链接各一个），装完再删；
# 中途被打断就留在那里（Claude Code 一份 300 多 MB，2026-11-22 测试机 ws01）。只在这个智能体刚装好、能运行之后清，
# 只清它自己的、10 分钟以前留下的（正在进行的另一次升级还要用它回退）。
clean_retired() {
    local pkg=$1 bin=$2 scope dir name
    case "$pkg" in native:*) clean_native "$bin"; return 0 ;; esac
    case "$pkg" in
        @*/*) scope=${pkg%%/*}; name=${pkg#*/}; dir="$NPM_PREFIX/lib/node_modules/$scope" ;;
        *) name=$pkg; dir="$NPM_PREFIX/lib/node_modules" ;;
    esac
    [ -d "$dir" ] && [ ! -L "$dir" ] && \
        find "$dir" -mindepth 1 -maxdepth 1 -mmin +10 -name ".$name-????????" -exec rm -rf -- {} + 2>/dev/null
    [ -d "$NPM_PREFIX/bin" ] && [ ! -L "$NPM_PREFIX/bin" ] && \
        find "$NPM_PREFIX/bin" -mindepth 1 -maxdepth 1 -mmin +10 -name ".$bin-????????" -exec rm -f -- {} + 2>/dev/null
    return 0
}

# 命令和包目录都不在：这个智能体没装（没装过或卸载了），不是坏了。
# 但 npm 挪开的旧版（.<包名>-XXXXXXXX）还在时算装着、坏了：升级时旧版刚挪开、新版还没放进来就断了，「重装智能体」把旧版接回来
agent_absent() {
    local pkg=$1 bin=$2 parent name cand
    case "$pkg" in
        native:*) [ ! -e "$NATIVE_BIN_DIR/$bin" ] && [ ! -L "$NATIVE_BIN_DIR/$bin" ]; return ;;
    esac
    [ -e "$NPM_PREFIX/bin/$bin" ] || [ -L "$NPM_PREFIX/bin/$bin" ] && return 1
    [ -e "$NPM_PREFIX/lib/node_modules/$pkg" ] || [ -L "$NPM_PREFIX/lib/node_modules/$pkg" ] && return 1
    case "$pkg" in
        @*/*) parent="$NPM_PREFIX/lib/node_modules/${pkg%%/*}"; name=${pkg#*/} ;;
        *) parent="$NPM_PREFIX/lib/node_modules"; name=$pkg ;;
    esac
    for cand in "$parent/.$name-"????????; do
        [ -d "$cand" ] && [ ! -L "$cand" ] && return 1
    done
    return 0
}

# ---------------------------------------------------------------- 版本检查（详情里「是不是最新版」）
# 管理员 2026-12-07：「在每个智能体后面加版本号，写清楚是不是最新版本」「这些智能体都放在隔离区目录里，不要给 root 目录放」。
# 所以版本在隔离区里、以这一套的用户查（和安装、更新同一个单元、同一条网络，代理出口也一样），结果写在这一套自己的家目录：
# ~/.config/workspace/agent-versions.json。workspace-ctl 只按固定规矩读这个小文件（不执行、不联网，root 那边什么都不存）。
# - latest：现在点「更新」会装的版本。npm 的问 npm view <包>@<agents.conf 里的版本> version；反重力读谷歌的发布清单。
# - native：不走 npm 的智能体（agy）的版本只有程序自己知道：跑一次 --version（不让它顺手更新），连同当时程序文件的
#   大小和修改时间一起记下。它在后台自己更新、换了文件，ctl 看大小或时间对不上，就不用这个记下的版本。
# 查不到的项不写。返回 0 = 文件写好了（哪怕一项也没查到）。
VERSIONS_DIR="$HOME/.config/workspace"
VERSIONS_FILE="$VERSIONS_DIR/agent-versions.json"

first_version() {
    grep -m1 -oE '[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}[0-9A-Za-z.+-]{0,40}' | head -n 1
}

check_versions() {
    local id pkg ver bin check v parsed st after
    local -a lines=()
    [ -r "$AGENTS_CONF" ] || { log "读不到 $AGENTS_CONF，没有查版本"; return 1; }
    while IFS='|' read -r id pkg ver bin check; do
        case "$id" in codex|claude|grok|antigravity) ;; *) continue ;; esac
        if is_native "$id"; then
            [ "$pkg" = "native:$id" ] || continue
            if parsed=$(agy_release "$id"); then
                lines+=("latest $id ${parsed%% *}")
            fi
            native_ok "$bin" || continue
            st=$(stat -c '%s %Y' -- "$NATIVE_BIN_DIR/$bin" 2>/dev/null) || continue
            v=$(AGY_CLI_DISABLE_AUTO_UPDATE=1 timeout 120 "$NATIVE_BIN_DIR/$bin" --version 2>/dev/null | head -c 400 | first_version) || v=
            after=$(stat -c '%s %Y' -- "$NATIVE_BIN_DIR/$bin" 2>/dev/null) || after=
            # 跑的时候文件被换了（它自己的后台更新）：这个版本号对不上现在的文件，不记
            [ -n "$v" ] && [ "$st" = "$after" ] && lines+=("native $id $v $st")
        else
            v=$(timeout 90 npm view "$pkg@$ver" version 2>/dev/null | tail -n 1 | first_version) || v=
            if [ -n "$v" ]; then lines+=("latest $id $v"); else log "$id：查不到 $pkg@$ver 的版本"; fi
        fi
    done < "$AGENTS_CONF"
    mkdir -p "$VERSIONS_DIR" 2>/dev/null
    [ -d "$HOME/.config" ] && [ ! -L "$HOME/.config" ] && [ -d "$VERSIONS_DIR" ] && [ ! -L "$VERSIONS_DIR" ] \
        || { log "~/.config/workspace 不能用，版本没有记下来"; return 1; }
    printf '%s\n' ${lines[@]+"${lines[@]}"} | python3 -I -c '
import json, os, re, sys, tempfile, time
ver = re.compile(r"[0-9]{1,6}\.[0-9]{1,6}\.[0-9]{1,6}[0-9A-Za-z.+-]{0,40}")
ids = ("codex", "claude", "grok", "antigravity")
out = {"checkedAt": int(time.time()), "latest": {}, "native": {}}
for line in sys.stdin.read(65536).splitlines():
    f = line.split()
    if len(f) == 3 and f[0] == "latest" and f[1] in ids and ver.fullmatch(f[2]):
        out["latest"][f[1]] = f[2]
    elif len(f) == 5 and f[0] == "native" and f[1] in ids and ver.fullmatch(f[2]) and f[3].isdigit() and f[4].isdigit():
        out["native"][f[1]] = {"version": f[2], "size": int(f[3]), "mtime": int(f[4])}
fd, tmp = tempfile.mkstemp(prefix=".agent-versions.", dir=sys.argv[1])
try:
    with os.fdopen(fd, "w", encoding="utf-8") as fh:
        json.dump(out, fh, sort_keys=True)
    os.chmod(tmp, 0o600)
    os.replace(tmp, os.path.join(sys.argv[1], "agent-versions.json"))
except BaseException:
    os.unlink(tmp)
    raise
' "$VERSIONS_DIR" || { log "版本没有记下来"; return 1; }
    log "已查过各智能体的版本"
    return 0
}

# 单个智能体的安装、更新、卸载（页面上每个智能体的按钮，wsNN-agent@<动作>-<id>.service 设 WS_AGENT_JOB=<动作>-<id>）。
# 动作和 id 都只认固定的词；包名、命令名只从 agents.conf 来。退出码 0 = 做成了，1 = 没做成。
run_agent_job() {
    local job=${WS_AGENT_JOB:-} action want id pkg ver bin check found=0
    action=${job%%-*}
    want=${job#*-}
    # 只查版本（详情里的「检查新版本」）：不装、不删，不用等别的 npm
    if [ "$job" = check-all ]; then
        prepare_npm
        check_versions || die "版本没有记下来"
        exit 0
    fi
    case "$action" in install|update|uninstall) ;; *) die "不认识的智能体操作" ;; esac
    case "$want" in codex|claude|grok|antigravity) ;; *) die "不认识的智能体" ;; esac
    prepare_npm
    [ -r "$AGENTS_CONF" ] || die "读不到 $AGENTS_CONF"
    while IFS='|' read -r id pkg ver bin check; do
        [ "$id" = "$want" ] || continue
        found=1
        break
    done < "$AGENTS_CONF"
    [ "$found" = 1 ] || die "agents.conf 里没有 $want"
    if is_native "$id"; then
        case "$action" in
            install|update)
                # 更新就是照谷歌的发布清单装一遍当时的最新版，覆盖已装的
                install_native "$id" "$ver" "$bin" || die "$id 没装上"
                clean_native "$bin"
                ;;
            uninstall)
                # 只删程序；登录信息和对话记录（~/.gemini）不动
                uninstall_native "$id" "$bin" || die "$id 卸载失败"
                agent_absent "$pkg" "$bin" || die "$id 卸载后还有残留"
                log "$id 已卸载"
                ;;
        esac
        # 顺手把版本查一遍，详情里马上看得到新的版本号；查不成不算这次没做成
        check_versions || true
        exit 0
    fi
    wait_npm_idle || exit "$NPM_BUSY_EXIT"
    case "$action" in
        install|update)
            # 上次升级断在半路时先把挪开的旧版接回来：这次 npm 要是也失败，至少还有能用的
            agent_usable "$id" "$bin" || restore_agent "$id" "$pkg" "$bin" || true
            # 更新就是装 agents.conf 里写的版本（latest = 当时的最新版），覆盖已装的
            install_agent "$id" "$pkg" "$ver" "$bin" "$check" || die "$id 没装上"
            clean_retired "$pkg" "$bin"
            ;;
        uninstall)
            timeout 300 npm uninstall -g --prefix "$NPM_PREFIX" --no-fund --no-audit --loglevel=error "$pkg" >&2 \
                || die "$id 卸载失败"
            # npm 中断留下的旧副本和挪开的命令一起清掉（不看时间：这个智能体已经不要了）；配置（~/.claude 这类）不动
            local scope name dir
            case "$pkg" in
                @*/*) scope=${pkg%%/*}; name=${pkg#*/}; dir="$NPM_PREFIX/lib/node_modules/$scope" ;;
                *) name=$pkg; dir="$NPM_PREFIX/lib/node_modules" ;;
            esac
            [ -d "$dir" ] && [ ! -L "$dir" ] && \
                find "$dir" -mindepth 1 -maxdepth 1 -name ".$name-????????" -exec rm -rf -- {} + 2>/dev/null
            [ -d "$NPM_PREFIX/bin" ] && [ ! -L "$NPM_PREFIX/bin" ] && \
                find "$NPM_PREFIX/bin" -mindepth 1 -maxdepth 1 -name ".$bin-????????" -exec rm -f -- {} + 2>/dev/null
            agent_absent "$pkg" "$bin" || die "$id 卸载后还有残留"
            log "$id 已卸载"
            ;;
    esac
    check_versions || true
    exit 0
}

# 逐行读 agents.conf 装智能体。WS_SETUP_MODE=agents（wsNN-agents.service，只修智能体）时：
# 命令文件好好的跳过，没装的不装；坏了的先试着接回 npm 挪开的旧版，接不回来才重装，装好后清掉 npm 中断留下的旧副本。
# 别的 npm 正在装全局包时先等；等不到：只修智能体退出 75（页面说「另一个 npm 正在安装」），整套安装把还不能用的记成没装上。
# 退出码和整套安装一样：0 或 100 + 位掩码。
run_agents() {
    local only_broken=0 mask=0 busy=0 npm_todo=0 id pkg ver bin check bit line
    local -a todo=()
    [ "${WS_SETUP_MODE:-}" = agents ] && only_broken=1
    prepare_npm
    [ -r "$AGENTS_CONF" ] || die "读不到 $AGENTS_CONF"
    while IFS='|' read -r id pkg ver bin check; do
        case "$id" in ''|'#'*) continue ;; esac
        case "$id" in
            codex|claude|grok|deepseek|antigravity) ;;
            *) log "未知的智能体 id：$id，跳过"; continue ;;
        esac
        if [ "$only_broken" = 1 ] && agent_usable "$id" "$bin"; then
            log "$id 能用，不重装"
            continue
        fi
        # 命令和包目录都没有：没装过，或者管理员卸载了（页面上的「卸载」）。只修坏了的，不替管理员装回来
        if [ "$only_broken" = 1 ] && agent_absent "$pkg" "$bin"; then
            log "$id 没有安装，不装"
            continue
        fi
        todo+=("$id|$pkg|$ver|$bin|$check")
        is_native "$id" || npm_todo=1
    done < "$AGENTS_CONF"
    # 只等 npm：不走 npm 的智能体（agy）和别的 npm 不相干，照装
    if [ "$npm_todo" = 1 ] && ! wait_npm_idle; then
        [ "$only_broken" = 1 ] && exit "$NPM_BUSY_EXIT"
        busy=1
    fi
    for line in ${todo[@]+"${todo[@]}"}; do
        IFS='|' read -r id pkg ver bin check <<< "$line"
        case "$id" in
            codex) bit=1 ;;
            claude) bit=2 ;;
            grok) bit=4 ;;
            deepseek) bit=8 ;;
            antigravity) bit=16 ;;
        esac
        if [ "$busy" = 1 ] && ! is_native "$id"; then
            log "$id：别的 npm 还在装，这次不动它"
            agent_usable "$id" "$bin" || mask=$((mask | bit))
            continue
        fi
        if [ "$only_broken" = 1 ] && agent_usable "$id" "$bin"; then
            log "$id 在等的时候已经好了，不重装"
            continue
        fi
        if ! agent_usable "$id" "$bin" && restore_agent "$id" "$pkg" "$bin"; then
            clean_retired "$pkg" "$bin"
            # 只修智能体：接回来能用就够了，版本旧一点由管理员在详情里点「更新」
            [ "$only_broken" = 1 ] && continue
        fi
        if install_agent "$id" "$pkg" "$ver" "$bin" "$check"; then
            [ "$only_broken" = 1 ] && clean_retired "$pkg" "$bin"
        else
            mask=$((mask | bit))
        fi
    done
    check_versions || true
    if [ "$mask" -ne 0 ]; then
        log "完成，但有智能体没装上（掩码 $mask）"
        exit $((PARTIAL_BASE + mask))
    fi
    log "完成"
    exit 0
}

[ "$(id -u)" != "0" ] || die "不能以 root 运行"
[ -n "${HOME:-}" ] && [ -d "$HOME" ] || die "HOME 不可用"

# 只修智能体（wsNN-agents.service 设 WS_SETUP_MODE=agents）、单个智能体的安装更新卸载（wsNN-agent@.service 设 WS_SETUP_MODE=agent）：
# 不碰目录、口令、Chrome，通讯区没有智能体，不做
if [ "${WS_SETUP_MODE:-}" = agents ] || [ "${WS_SETUP_MODE:-}" = agent ]; then
    [ "${WS_ROLE:-work}" = work ] || die "通讯区没有智能体"
    [ "${WS_SETUP_MODE}" = agent ] && run_agent_job
    run_agents
fi

# ---------------------------------------------------------------- 1. 目录
for d in data Desktop .local/bin .local/opt .local/share/applications .config/workspace .config/autostart .vnc; do
    mkdir -p "$HOME/$d" || die "无法创建 $d"
done
chmod 700 "$HOME/data" "$HOME/.config/workspace" "$HOME/.vnc" || die "无法设置目录权限"
log "data 目录就绪"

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

# ---------------------------------------------------------------- 2. 口令
if [ ! -s "$HOME/.vnc/passwd" ] || [ ! -s "$HOME/.config/workspace/rdp-password" ]; then
    # VNC 口令最多 8 个字符。用户可以之后自己用 ws-rdp-password --new 换。
    pw=$(LC_ALL=C tr -dc 'A-Za-z0-9' </dev/urandom | head -c 8)
    [ "${#pw}" -eq 8 ] || die "无法生成口令"
    printf '%s' "$pw" | vncpasswd -f > "$HOME/.vnc/passwd" || die "无法写入 VNC 口令"
    printf '%s\n' "$pw" > "$HOME/.config/workspace/rdp-password"
    chmod 600 "$HOME/.vnc/passwd" "$HOME/.config/workspace/rdp-password"
    pw=
    log "已生成远程桌面口令（在这一套的终端里执行 ws-rdp-password 查看）"
fi
ln -sfn "$WS_LIB/ws-rdp-password" "$HOME/.local/bin/ws-rdp-password"

# 没设就是工作区：已经在跑的单元没有这个变量，装出来的东西和以前一样。
: "${WS_ROLE:=work}"
case "$WS_ROLE" in
    work) ;;
    comm) setup_comm ;;
    *) die "不认识的类型" ;;
esac

# ---------------------------------------------------------------- 4. 私有 Chrome
deb=$(ls -1 "$WS_CHROME_DEBS"/google-chrome-stable_*_amd64.deb 2>/dev/null | sort -V | tail -n 1)
[ -n "$deb" ] || die "缓存里没有 Chrome 的 .deb（先在主机上执行 workspace-ctl host-packages）"
chrome_ver=$(dpkg-deb -f "$deb" Version 2>/dev/null)
[ -n "$chrome_ver" ] || die "读不到 Chrome 的版本"

if [ "$(cat "$CHROME_DIR/.deb-version" 2>/dev/null)" != "$chrome_ver" ] || [ ! -x "$CHROME_BIN/chrome" ]; then
    new="$HOME/.local/opt/.google-chrome-new.$$"
    rm -rf "$new"
    mkdir -p "$new" || die "无法创建 Chrome 目录"
    dpkg-deb -x "$deb" "$new" || { rm -rf "$new"; die "Chrome 解包失败"; }
    [ -x "$new/opt/google/chrome/chrome" ] || { rm -rf "$new"; die "解包后找不到 Chrome"; }
    # 系统里的定时更新、man、文档对私有副本没有用
    rm -rf "$new/etc" "$new/usr/share/man" "$new/usr/share/doc" "$new/usr/bin"
    printf '%s' "$chrome_ver" > "$new/.deb-version"
    rm -rf "$CHROME_DIR.old"
    if [ -e "$CHROME_DIR" ]; then mv "$CHROME_DIR" "$CHROME_DIR.old" || die "无法替换旧的 Chrome"; fi
    mv "$new" "$CHROME_DIR" || die "无法放置 Chrome"
    rm -rf "$CHROME_DIR.old"
    log "Chrome $chrome_ver 已解包到自己的家目录"
fi
ln -sfn "$CHROME_BIN/google-chrome" "$HOME/.local/bin/google-chrome"

# 桌面快捷方式。--password-store=basic：这里没有 gnome-keyring，不然 Chrome 每次都弹密钥环的窗口。
cat > "$HOME/Desktop/google-chrome.desktop" <<EOF || die "无法写入桌面快捷方式"
[Desktop Entry]
Version=1.0
Type=Application
Name=Google Chrome
Comment=浏览器（这一套自己的 Chrome）
Exec=$CHROME_BIN/google-chrome --password-store=basic %U
Icon=$CHROME_BIN/product_logo_256.png
Terminal=false
Categories=Network;WebBrowser;
StartupNotify=true
EOF
chmod 755 "$HOME/Desktop/google-chrome.desktop"
cp "$HOME/Desktop/google-chrome.desktop" "$HOME/.local/share/applications/google-chrome.desktop"

# ---------------------------------------------------------------- 5、6. npm 全局目录和智能体
run_agents
