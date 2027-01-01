#!/bin/bash
# managed-by: workspace-mgr
# 桌面。由 wsNN-desktop.service 以 wsNN 身份运行，沙箱和网络命名空间与 wsNN.service 一样。
#   Xvnc   只监听命名空间内这一套自己的 IP（单元给的 WS_VNC_ADDR，10.200.N.2）:5901，用 ~/.vnc/passwd 里的口令；不收发剪贴板，不让客户端改分辨率
#          主机上的 xrdp、noVNC（websockify）、将来的 VNC 直连都经这个地址连上来；没给地址就不起，不退回到监听所有地址
#   Xfce   跑在 Xvnc 上；没有系统总线（loginctl 仍然连不上），会话总线是 dbus-run-session 自己起的私有的
#   Fcitx 5  中文输入法（拼音），和 Xfce 在同一条私有会话总线里；主机上没装就跳过
# xrdp 不在这里：它会收到 RDP 客户端的电脑名，拆到不以 wsNN 运行的 wsNN-xrdp.service，经 VNC 连上面的 Xvnc；
# RDP 登录框里输入的口令就是 VNC 口令（设计 10 第五节 b）。
# 两个进程里任何一个退出，整个脚本就退出，systemd 重新拉起（在桌面里选「注销」也是这样，得到一个干净的新会话）。
# 口令由 ws-setup.sh 创建；缺了就退出，不在这里补。

set -u
umask 077

log() { printf '[desktop] %s\n' "$*" >&2; }

# 关掉 Xfce 的窗口合成器（xfwm4 的 use_compositing），只做一次。
# Xvnc 没有显卡，合成在 CPU 上做：每一次窗口重绘都要多合成一遍，「点到的东西」要等它画完才发给你。
# 在开发机的 Xvnc 上量：鼠标移进一个窗口、窗口变色，到画面更新回来，合成器开着中位数 26.8 毫秒，关掉 9.5 毫秒（设计 22 第十一节）。
# Xfce 第一次启动就把完整的 xfwm4.xml 写进了这一套自己的家目录，里面明写着 use_compositing=true，
# 所以只加一层系统默认值对已经建好的工作区没有用，得改这一套自己的文件。
# 标记文件在，就是改过了：以后用户自己在「窗口管理器微调」里勾回来，不会再被改掉。
# 只处理三种情况：没有文件（写一份最小的）、有这一项（改成 false）、有 general 段但没有这一项（补上）。别的结构不猜，不碰。
xfwm4_compositing_off() {
    local xml="$HOME/.config/xfce4/xfconf/xfce-perchannel-xml/xfwm4.xml"
    local mark="$HOME/.config/workspace-mgr/xfwm4-compositing-off"
    [ -e "$mark" ] && return 0
    mkdir -p "$(dirname "$xml")" "$(dirname "$mark")" || return 1
    if [ ! -e "$xml" ] && [ ! -L "$xml" ]; then
        printf '%s\n' '<?xml version="1.0" encoding="UTF-8"?>' '' \
            '<channel name="xfwm4" version="1.0">' \
            '  <property name="general" type="empty">' \
            '    <property name="use_compositing" type="bool" value="false"/>' \
            '  </property>' '</channel>' > "$xml" || return 1
    elif [ -L "$xml" ]; then
        return 0
    elif grep -q 'name="use_compositing"' "$xml"; then
        sed -i 's|\(name="use_compositing"[^>]*value=\)"true"|\1"false"|' "$xml" || return 1
    elif grep -q '<property name="general" type="empty">' "$xml"; then
        sed -i 's|<property name="general" type="empty">|&\n    <property name="use_compositing" type="bool" value="false"/>|' "$xml" || return 1
    fi
    : > "$mark"
}

# 文本文件的默认打开方式（2026-12-06 现场：双击 txt 报 Failed to execute child … Permission denied）。
# 桌面里没有图形编辑器时，Thunar 弹「打开方式」，选「Terminal Emulator」会变成 xfce4-terminal -e <文件>：终端把 txt 当程序执行，
# 没有执行权限就报错；Thunar 还把这次选择记进这一套的 ~/.config/mimeapps.list，以后每次双击都这样。
# 整机装了 mousepad（HOST_PACKAGES）才做，没装就跳过，桌面照常。做两件事：
#   ① 删掉 text/plain 上指向终端类程序（terminal、byobu、tilix）的关联；一行里别的程序留着，用户自己选的别的编辑器不动；
#   ② [Default Applications] 里没有 text/plain 时，设成 mousepad（不设的话 vim 和 mousepad 谁排前面不确定）。
# 每次启动都跑，内容已经对了就不写；只改这一套自己的文件。这个文件是链接就不碰。
text_editor_default() {
    local app=org.xfce.mousepad.desktop
    local list="$HOME/.config/mimeapps.list" tmp
    [ -e "/usr/share/applications/$app" ] || return 0
    [ -L "$list" ] && return 0
    mkdir -p "$HOME/.config" || return 1
    [ -e "$list" ] || : > "$list" || return 1
    tmp=$(mktemp "$list.XXXXXX") || return 1
    if awk -v app="$app" '
        # 空行先攒着：默认项要放在这一段最后一行之后、空行之前
        function flush() { while (blank > 0) { print ""; blank-- } }
        BEGIN { sec = ""; seen = 0; have = 0; blank = 0 }
        /^[ \t]*$/ { blank++; next }
        /^\[/ {
            if (sec == "Default Applications" && !have) { print "text/plain=" app ";"; have = 1 }
            flush()
            sec = $0; sub(/^\[/, "", sec); sub(/\].*$/, "", sec)
            if (sec == "Default Applications") seen = 1
            print; next
        }
        /^text\/plain=/ {
            n = split(substr($0, 12), parts, ";"); out = ""
            for (i = 1; i <= n; i++)
                if (parts[i] != "" && tolower(parts[i]) !~ /terminal|byobu|tilix/) out = out parts[i] ";"
            if (out == "") next
            flush(); print "text/plain=" out
            if (sec == "Default Applications") have = 1
            next
        }
        { flush(); print }
        END {
            endblank = blank
            if (sec == "Default Applications" && !have) print "text/plain=" app ";"
            flush()
            if (!seen) { if (NR > 0 && !endblank) print ""; print "[Default Applications]"; print "text/plain=" app ";" }
        }' "$list" > "$tmp" && ! cmp -s "$list" "$tmp"; then
        mv -f "$tmp" "$list" || { rm -f "$tmp"; return 1; }
    else
        rm -f "$tmp"
    fi
}

[ "$(id -u)" != "0" ] || { log "不能以 root 运行"; exit 1; }
# 监听地址必须是 10.200.<n>.2（这一套命名空间里的 IP）。缺了或格式不对就退出：不能退回到 0.0.0.0（所有地址）。
if ! [[ "${WS_VNC_ADDR:-}" =~ ^10\.200\.[0-9]{1,3}\.2$ ]]; then
    log "WS_VNC_ADDR 缺失或格式不对（需要这一套的 10.200.N.2），先让 workspace-ctl 刷新单元：停止再启动这一套"
    exit 1
fi
[ -s "$HOME/.vnc/passwd" ] || { log "缺少 $HOME/.vnc/passwd，先执行 setup"; exit 1; }
# 老版本把 xrdp 的证书、私钥、配置、日志放在家目录里，现在都在 root 专用目录。旧的这里删掉（以 wsNN 自己的身份，root 不碰家目录）。
rm -rf -- "$HOME/.xrdp"

# 这个单元的 /tmp 是这一套私有的（PrivateTmp），会话用的目录也放在里面。
export XDG_RUNTIME_DIR=/tmp/xdg-runtime
mkdir -p "$XDG_RUNTIME_DIR" && chmod 700 "$XDG_RUNTIME_DIR" || { log "无法创建运行目录"; exit 1; }
export DISPLAY=:1
export PATH="$HOME/.local/bin:$HOME/.npm-global/bin:$PATH"
# systemd 启动的进程本来就没有这些；写在这里是明确这条底线（NFR-01 的 a 项）。
unset SSH_CLIENT SSH_CONNECTION SSH_TTY SSH_AUTH_SOCK

# 中文输入法（设计 10 第五节 c）。远程桌面送进来的是按键，Windows 的输入法拼好的字过不来，剪贴板也关了，
# 所以输入法要在桌面里面。主机上没装（还没执行 workspace-ctl host-packages）就跳过，桌面照常。
# 默认设置只在不存在时写：英文键盘在前、拼音在后，按 Ctrl+空格 切换（Fcitx 5 默认的切换键）；用户改过的不动。
ime=""
if command -v fcitx5 >/dev/null 2>&1; then
    ime=1
    export GTK_IM_MODULE=fcitx QT_IM_MODULE=fcitx XMODIFIERS=@im=fcitx
    profile="$HOME/.config/fcitx5/profile"
    if [ ! -e "$profile" ] && [ ! -L "$profile" ]; then
        { mkdir -p "${profile%/*}" && cat > "$profile"; } <<'PROFILE' || log "无法写输入法的默认设置"
[Groups/0]
Name=Default
Default Layout=us
DefaultIM=pinyin

[Groups/0/Items/0]
Name=keyboard-us
Layout=

[Groups/0/Items/1]
Name=pinyin
Layout=

[GroupOrder]
0=Default
PROFILE
    fi
fi

pids=()
cleanup() {
    trap - EXIT TERM INT
    kill "${pids[@]}" 2>/dev/null
    wait 2>/dev/null
}
trap cleanup EXIT
trap 'exit 143' TERM INT

# 分辨率由单元的 EnvironmentFile 给（WS_SCREEN，每套自己的）。先校验再用：格式和范围不对就用默认的 1600x900。
screen=1600x900
if [[ "${WS_SCREEN:-}" =~ ^([1-9][0-9]{2,3})x([1-9][0-9]{2,3})$ ]]; then
    w=${BASH_REMATCH[1]}; h=${BASH_REMATCH[2]}
    if [ "$w" -ge 800 ] && [ "$w" -le 3840 ] && [ "$h" -ge 600 ] && [ "$h" -le 2160 ]; then
        screen=$WS_SCREEN
    else
        log "WS_SCREEN 超出范围，用默认的 $screen"
    fi
elif [ -n "${WS_SCREEN:-}" ]; then
    log "WS_SCREEN 格式不对，用默认的 $screen"
fi

# -AcceptCutText=0 -SendCutText=0：剪贴板的第二道（第一道在 xrdp，cliprdr=false）。
# -AcceptSetDesktopSize=0：分辨率保持这一套自己的 WS_SCREEN，不让 RDP 客户端改成你屏幕的大小。
Xvnc :1 -rfbport 5901 -interface "$WS_VNC_ADDR" -rfbauth "$HOME/.vnc/passwd" -SecurityTypes VncAuth \
    -AcceptCutText=0 -SendCutText=0 -AcceptSetDesktopSize=0 \
    -geometry "$screen" -depth 24 -desktop workspace -nolisten tcp &
pids+=($!)

for _ in $(seq 1 100); do
    [ -S /tmp/.X11-unix/X1 ] && break
    kill -0 "${pids[0]}" 2>/dev/null || { log "Xvnc 退出了"; exit 1; }
    sleep 0.2
done
[ -S /tmp/.X11-unix/X1 ] || { log "Xvnc 没有起来"; exit 1; }

xfwm4_compositing_off || log "没能关掉 Xfce 的窗口合成器，照常启动"
text_editor_default || log "没能设置文本文件的默认打开方式，照常启动"

if [ -n "$ime" ]; then
    # Ubuntu 的 fcitx5 包没有自动启动项，在这里起：和应用同一条会话总线，Xfce 之前。
    # 云拼音会把正在打的字发到外部服务器取候选词：它只是推荐包，没装；这里再显式关掉。
    dbus-run-session -- sh -c 'fcitx5 -d -r --disable=cloudpinyin; exec startxfce4' &
else
    dbus-run-session -- startxfce4 &
fi
pids+=($!)

log "桌面已启动"
wait -n
code=$?
log "有进程退出了（$code），整体退出让 systemd 重启"
[ "$code" -ne 0 ] || code=1
exit "$code"
