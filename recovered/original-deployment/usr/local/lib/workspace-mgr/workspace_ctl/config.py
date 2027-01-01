"""安装路径和固定参数。程序不从环境变量或命令行读取这些值。"""

import re

LIB_DIR = "/usr/local/lib/workspace-mgr"
ETC_DIR = "/etc/workspace-mgr"
STATE_DIR = "/var/lib/workspace-ctl"
STATE_FILE = STATE_DIR + "/state.json"
ALLOC_LOCK = STATE_DIR + "/alloc.lock"
RUN_DIR = "/run/workspace-ctl"
LOG_FILE = "/var/log/workspace-ctl.log"

FIREWALL_FILE = ETC_DIR + "/ws-firewall.nft"
RESOLV_FILE = ETC_DIR + "/resolv.conf"
LIMITS_FILE = ETC_DIR + "/limits.conf"

# 每套工作区的资源：创建时可以指定，没指定用这两个默认值（就是原来写死在单元模板里的数）。
DEFAULT_CPUS = 2
DEFAULT_MEMORY_MB = 3072
# 一套工作区空闲时 Orca 自己就要约 0.5 GB，再小跑不起来。
MIN_MEMORY_MB = 1024
# 整机留给系统和管理服务的内存（管理服务本身限 512 MB），可在 limits.conf 里用 HOST_RESERVE_MB 调。
HOST_RESERVE_MB = 768
SYSTEMD_DIR = "/etc/systemd/system"
SCRIPT_DIRS = ("/usr/local/sbin", "/usr/local/bin")

# 桌面和 RDP：xrdp 在命名空间内监听 999，主机上每套一个固定的回环端口（按编号算，不需要分配）。
# 999 在 1024 以下：xrdp 的单元（DynamicUser）只有 CAP_NET_BIND_SERVICE 这一项能力，wsNN 没有，
# 所以 xrdp 停下时工作区也抢不到这个端口来冒充它（隔离收紧 3，设计 10 第五节 b）。
# 本机端口不用 3389：Windows 自己的远程桌面服务可能占着它。
RDP_NS_PORT = 999
# xrdp 的证书、私钥、配置：root 专用目录 RDP_DIR/wsNN（0700），经 LoadCredential 只读交给 wsNN-xrdp.service。
RDP_DIR_NAME = "rdp"
RDP_PORT_BASE = 33890
# 浏览器里的远程桌面（noVNC，设计 17）：Xvnc 在命名空间内听 10.200.N.2:5901；主机上每套一个回环端口，
# 由 websockify 同时提供网页和 websocket 转发。端口按编号算（35890 + 编号 - 1），和 6768–6775、33890–33897 都不重叠。
VNC_NS_PORT = 5901
# xrdp 的 libvnc 不直接连上面的 5901。它连命名空间回环上的 xrdp-front，再由 workspace-proxy 转过去。
# 590 在 1024 以下，和 RDP 的 999 一样，只有带着 CAP_NET_BIND_SERVICE 的 xrdp 单元绑得了。
# 地址用 127.0.0.2 而不是 127.0.0.1：xrdp 0.9 见到字符串 127.0.0.1 会先连 ::1，非阻塞时不再试 IPv4。
VNC_FRONT_HOST = "127.0.0.2"
VNC_FRONT_PORT = 590
NOVNC_PORT_BASE = 35890
# noVNC 的转发程序和网页（系统软件包 websockify、novnc 提供）。两个都在才起 noVNC：升级前装好的服务器还没有这两个包，
# 这时桌面和 RDP 照常启动，只是没有浏览器桌面（装包：workspace-ctl host-packages），不能因为一个附加功能让整个桌面起不来。
NOVNC_BIN = "/usr/bin/websockify"
NOVNC_WEB = "/usr/share/novnc"
NOVNC_PAGE = NOVNC_WEB + "/vnc.html"
# 浏览器桌面的界面语言：noVNC 1.0.0（Ubuntu 22.04 的软件包）只有一份叫 zh 的翻译，而且是繁体，浏览器是简体中文也只会得到繁体。
# 所以 noVNC 单元只在自己的挂载空间里，用安装包带的简体翻译盖住这一个文件（systemd 的 BindReadOnlyPaths），系统软件包的文件原样不动。
# 新版 noVNC（1.2 起）自带 zh_CN，那时不盖。
NOVNC_LOCALE_SRC = LIB_DIR + "/novnc/zh_CN.json"
NOVNC_LOCALE_ZH = NOVNC_WEB + "/app/locale/zh.json"
NOVNC_LOCALE_ZH_CN = NOVNC_WEB + "/app/locale/zh_CN.json"
# 浏览器桌面的光标：noVNC 1.0.0 只要浏览器报告「带触摸」（navigator.maxTouchPoints > 0，带触摸屏的 Windows 电脑常见）就不请求光标编码，
# 本地光标也在连上时先被关掉（rfb.js 的 disableLocalCursor）。光标于是成了 Xvnc 画进画面里的，要等一个来回才动：手一动、光标慢半拍，拖动特别「重」。
# mstsc 的光标是 Windows 本地画的，所以轻。noVNC 1.3 起已经没有这个判断（_sendEncodings 里只剩 fbDepth == 24）。
# 所以按软件包当前的 core/rfb.js 生成一份去掉这个判断的，只在 noVNC 单元自己的挂载空间里盖上去，系统软件包的文件不动。
# 不认识的版本（写法变了、已经没有这个判断）就不盖。设计 22 第十二节。
NOVNC_RFB = NOVNC_WEB + "/core/rfb.js"
NOVNC_PATCH_DIR = ETC_DIR + "/novnc"
NOVNC_RFB_PATCHED = NOVNC_PATCH_DIR + "/rfb.js"

# 一套工作区里的「环境」（data 目录、桌面配置、私有 Chrome、智能体）装好的版本。
# 模板、setup 目录里的脚本或 agents.conf 变了就加一；记录里的版本低于它的套，需要重新 setup。
SETUP_VERSION = 1
SETUP_DIR = LIB_DIR + "/setup"
# setup 脚本用退出码把「哪些智能体没装上」告诉 ctl：SETUP_PARTIAL_BASE + 位掩码。
# root 只看进程退出码，不读家目录里任何文件（NFR-06）。
SETUP_PARTIAL_BASE = 100
# 位掩码按顺序是 1 2 4 8 16。deepseek（8）保留不用；antigravity（16，谷歌 Antigravity CLI，命令 agy）2026-12-07 加，
# 不是 npm 包，ws-setup.sh 按谷歌的发布清单下载、核对 SHA-512 后放进 ~/.local/bin。只能往后加，不能改顺序。
AGENT_IDS = ("codex", "claude", "grok", "deepseek", "antigravity")
# 保留不用的（deepseek=8）：ws-setup.sh 不会报它。退出码里带着它的位就是出错，不是「没装上」——
# 加了 antigravity 以后退出码能到 131，bash 碰到没设的变量退出 127（= 100 + 27，带着 8），不能当成部分装好。
AGENT_RESERVED = ("deepseek",)

# 整机共享的桌面软件（apt）。版本就是 Ubuntu 22.04 仓库里的：Xfce 4.16、xrdp 0.9.17、TigerVNC 1.12。
# 不装推荐包（会带上显示管理器等不需要的东西），所以桌面要用的几个小件列在这里。
HOST_PACKAGES = (
    "xfce4", "xfce4-terminal", "dbus-x11", "xrdp", "tigervnc-standalone-server",
    "tigervnc-tools", "xfonts-base", "fonts-noto-cjk", "xdg-utils",
    # setfacl：文件通道的 ACL（wsNN 和 wsNNf 都能读写同步目录，见 14-文件同步设计.md 第十一节）
    "acl",
    # 浏览器里的远程桌面（noVNC 网页和 websocket 转发，设计 17）。网页文件来自系统软件包，不是工作区给的。
    "novnc", "websockify",
    # 远程桌面里的中文输入法（拼音，见 10-桌面与智能体设计.md 第五节 c）。云拼音 fcitx5-module-cloudpinyin 只是推荐包，
    # 不装推荐包就不会装上：它会把正在打的字发到外部服务器。
    "fcitx5", "fcitx5-pinyin", "fcitx5-frontend-gtk3", "fcitx5-frontend-qt5", "fcitx5-config-qt",
    # pip3：通讯区的 setup 用它把缓存里的 OCR wheel 离线装进自己的家目录（--no-index --no-deps --target，设计 24 D1）。
    # 只是一个本地安装工具，不会联网；不装推荐包，所以不会带上编译工具链。
    "python3-pip",
    # 图形文本编辑器。桌面里没有任何能打开 txt 的程序时，Thunar 弹「打开方式」，选了终端类的项会把文件当程序执行
    # （xfce4-terminal -e 文件），报「Failed to execute child … Permission denied」，还会被记成默认（2026-12-06 现场）。
    # Xfce 自己的编辑器，340 KB 加几个小库；不装推荐包。默认关联由 ws-desktop.sh 设。
    "mousepad",
    # Mihomo 代理出口（设计 33）读 Clash 格式的订阅和文件（YAML）。Ubuntu 一般已经装着（netplan 用它）；没有就补上
    "python3-yaml",
)
# 版本前缀：装完后核对（只报告，不拦着）。按系统版本分：22.04 是我们一直在真机上用的；24.04 的数字来自 24.04 的软件包索引
# （xfce4 4.18、xrdp 0.9.24、tigervnc 1.13.1），2026-11-09 查的，还没在 24.04 真机上跑过。
HOST_PACKAGE_VERSIONS_BY_OS = {
    "22.04": {"xfce4": "4.16", "xrdp": "0.9.17", "tigervnc-standalone-server": "1.12."},
    "24.04": {"xfce4": "4.18", "xrdp": "0.9.24", "tigervnc-standalone-server": "1.13."},
    # 26.04 的数字来自 26.04 的软件包索引，2026-12-25 查的，并在 26.04 虚拟机里装过
    "26.04": {"xfce4": "4.20", "xrdp": "0.10.", "tigervnc-standalone-server": "1.15."},
}
HOST_PACKAGE_VERSIONS = HOST_PACKAGE_VERSIONS_BY_OS["22.04"]   # 基线（没读到系统版本时用）
# Chrome 的运行库（取自 google-chrome-stable 157 的 Depends，Ubuntu 22.04 上的名字）。
# 24.04 做了 64 位 time_t 的库改名：下面 CHROME_T64_RENAMED 里的 8 个在 24.04 里只是虚拟包（真实的包名多了 t64 后缀，
# 2026-11-09 对照 24.04 的软件包索引查实）。按 22.04 的名字检查，dpkg-query 永远报「没装」，所以按系统版本换名字（osinfo.py）。
# Chrome 本体不装进系统：每套工作区有自己私有的一份，解包在自己的家目录里。
CHROME_RUNTIME_PACKAGES = (
    "ca-certificates", "fonts-liberation", "libasound2", "libatk-bridge2.0-0", "libatk1.0-0",
    "libatspi2.0-0", "libcairo2", "libcups2", "libcurl4", "libdbus-1-3", "libexpat1", "libgbm1",
    "libglib2.0-0", "libgtk-3-0", "libnspr4", "libnss3", "libpango-1.0-0", "libudev1", "libvulkan1",
    "libx11-6", "libxcb1", "libxcomposite1", "libxdamage1", "libxext6", "libxfixes3",
    "libxkbcommon0", "libxrandr2", "wget", "xdg-utils",
)
# 主机自带的 xrdp 服务不能开着：它会在主机上监听 0.0.0.0:3389，与「不暴露」相反。
HOST_XRDP_UNITS = ("xrdp.service", "xrdp-sesman.service")
# ctl 自己的 apt 目录：Chrome 的源、密钥、列表、下载缓存都在这里，不碰主机的 /etc/apt（主机装过 Chrome 时
# 它已经有一个同名的源，再加一份会让主机的 apt update 报 Signed-By 冲突）。
CHROME_APT_DIR = "/var/cache/workspace-mgr/chrome-apt"
CHROME_APT_URL = "https://dl.google.com/linux/chrome-stable/deb/"
CHROME_PACKAGE = "google-chrome-stable"
APT_LOCK_TIMEOUT = 600

RUNTIME = "/usr/bin/orca-ide"
OS_RELEASE = "/etc/os-release"
PAM_SSHD = "/etc/pam.d/sshd"
PAM_MODULE_PATHS = (
    "/lib/x86_64-linux-gnu/security/pam_clear_rhost.so",
    "/usr/lib/x86_64-linux-gnu/security/pam_clear_rhost.so",
)
PASSWD_FILE = "/etc/passwd"
MEMINFO = "/proc/meminfo"
SYSCTL_IP_FORWARD = "/proc/sys/net/ipv4/ip_forward"
SYSCTL_ROUTE_LOCALNET = (
    "/proc/sys/net/ipv4/conf/all/route_localnet",
    "/proc/sys/net/ipv4/conf/default/route_localnet",
)

SUPPORTED_OS_ID = "ubuntu"
SUPPORTED_OS_VERSION = "22.04"                  # 基线：原来唯一支持的版本，真机上一直在用
SUPPORTED_OS_VERSIONS = ("22.04", "24.04", "26.04")
EXPERIMENTAL_OS_VERSIONS = ("24.04", "26.04")  # 实验性：放行，但没有在真机上完整验证过（24.04 设计 16；26.04 设计 35）
COMM_OS_VERSIONS = ("22.04",)                   # 能建通讯区的版本：OCR 的离线包只有 Python 3.10 的（osinfo.comm_supported）
SUPPORTED_MACHINE = "x86_64"
# 24.04、26.04 上改了名的 8 个（两个版本的软件包索引都查过，26.04 是 2026-12-25 查的，名单一样）
CHROME_T64_RENAMED = (
    "libasound2", "libatk-bridge2.0-0", "libatk1.0-0", "libatspi2.0-0", "libcups2", "libcurl4", "libglib2.0-0", "libgtk-3-0",
)
# 24.04、26.04 默认限制普通用户创建用户命名空间（AppArmor）。工作区里 Chrome 的沙箱靠它（没用 setuid），所以安装时把它改回 22.04 的默认。
USERNS_RESTRICT = "/proc/sys/kernel/apparmor_restrict_unprivileged_userns"

# 工作区专用 DNS 文件（RESOLV_FILE）的内容由 dns.py 维护：服务器自己在用的公网 DNS（最多 DNS_MAX_HOST 个）在前，
# DNS_FALLBACK 兜底，一共不超过 DNS_MAX_SERVERS 个（glibc 只认前 3 个 nameserver）。templates/resolv.conf 是只有兜底的初始内容。
DNS_FALLBACK = ("1.1.1.1", "8.8.8.8")
DNS_MAX_HOST = 2
DNS_MAX_SERVERS = 3
# 服务器自己的解析配置：/etc/resolv.conf 在前（服务器上的程序实际读它）；它指向 systemd-resolved 的本机桩 127.0.0.53 时，
# 真正的上游在 /run/systemd/resolve/resolv.conf
HOST_RESOLV_FILES = ("/etc/resolv.conf", "/run/systemd/resolve/resolv.conf")
# 服务器上的全局代理设置写在这些地方（host-status 只读，提示管理员；隔离区里由 profile.d 里的脚本去掉，见 templates/ws-noproxy.sh）
HOST_PROXY_FILES = ("/etc/environment", "/etc/bash.bashrc", "/etc/profile")
HOST_PROFILE_DIR = "/etc/profile.d"
NOPROXY_PROFILE = HOST_PROFILE_DIR + "/zz-workspace-mgr-noproxy.sh"

NFT_FAMILY = "inet"
NFT_TABLE = "wsiso"
# host-status 用这几段文字确认表里的关键规则还在，而不只是表名在。
NFT_REQUIRED = (
    "chain input {",
    "chain forward {",
    'iifname "veth-ws*" drop',
    'iifname "veth-ws*" oifname "veth-ws*" drop',
)

IDS = tuple("ws0%d" % i for i in range(1, 9))
# 自己指定的用户名（2026-11-20，管理员：创建时可以自己指定用户名称，不指定就用编号）。只换 Linux 用户和家目录
# （/home/<用户名>），编号 wsNN 仍用于单元、网络、端口、页面。规则：小写字母开头，后面小写字母、数字、- _，共 2～16 个字符
# （useradd 默认的写法收窄一些，也不会和 systemd 单元名、路径里的分隔符混淆）。像编号的名字（ws 加数字，或再加 f）
# 只能是这一套自己的编号：否则会和以后的某一套、或者某一套的文件通道用户撞名。已有的系统用户或组一律不收（不能接管别人的账号）。
USER_NAME_RE = re.compile(r"[a-z][a-z0-9_-]{1,15}", re.ASCII)
USER_LIKE_ID_RE = re.compile(r"ws[0-9]+f?", re.ASCII)
# 不管系统里现在有没有，这些名字都不收：系统账号、发行版的默认账号、本系统自己的账号。记录里写成这些也当作损坏
RESERVED_USERS = frozenset((
    "root", "daemon", "bin", "sys", "sync", "games", "man", "lp", "mail", "news", "uucp", "proxy", "www-data", "backup",
    "list", "irc", "gnats", "nobody", "nogroup", "admin", "sudo", "adm", "wheel", "staff", "users", "ubuntu", "debian",
    "sshd", "syslog", "messagebus", "polkitd", "lxd", "pollinate", "tss", "uuidd", "tcpdump", "landscape", "fwupd-refresh",
    "usbmux", "dnsmasq", "avahi", "colord", "geoclue", "pulse", "rtkit", "kernoops", "saned", "whoopsie", "xrdp",
    "wsmgr", "wsegress", "workspace", "orca",
))
# 本系统建的用户在 passwd 的注释（GECOS）一栏写这个；自己指定的用户名，删、锁之前都要核对它（不是本系统建的不碰）
USER_MARK = "workspace-mgr %s"

# 端口组（设计 18）：管理员电脑上，一台服务器的管理页面和工作区只能用本机的同一个端口（访问链接、管理服务的 Host 检查都认端口），
# 同时连两台服务器就会抢端口。安装时可以给服务器选一组端口，每组整体差 1000：
#   0 组（默认）：工作区 6768 到 6775，管理页面 6779
#   1 组：7768 到 7775，7779；2 组：8768 到 8775，8779；3 组：9768 到 9775，9779
# 远程桌面（33890 起）和浏览器桌面（35890 起）不分组。
# 组号记在管理服务的配置文件 MGR_CONFIG_FILE 的 portGroup 里（没有这一项就是 0 组），每次运行时由 cli 读出来，
# 再调用 use_port_group 改下面三个值；程序里其他地方一律读 config.PORT_MIN 这几个名字，不要 from config import。
MGR_CONFIG_FILE = "/opt/workspace-mgr/config.json"
PORT_GROUPS = (0, 1, 2, 3)
PORT_GROUP_STEP = 1000
_BASE_PORT_MIN = 6768
_BASE_PORT_MAX = 6775
_BASE_MGMT_PORT = 6779


def group_ports(group):
    """某一组的 (工作区最小端口, 工作区最大端口, 管理端口)。"""
    if group not in PORT_GROUPS:
        raise ValueError("端口组只能是 0 到 3")
    offset = group * PORT_GROUP_STEP
    return _BASE_PORT_MIN + offset, _BASE_PORT_MAX + offset, _BASE_MGMT_PORT + offset


def group_of_port(port):
    """工作区端口属于哪一组；不是任何一组的工作区端口返回 None。"""
    if type(port) is not int:
        return None
    for group in PORT_GROUPS:
        low, high, _ = group_ports(group)
        if low <= port <= high:
            return group
    return None


def use_port_group(group):
    global PORT_GROUP, PORT_MIN, PORT_MAX, MGMT_PORT
    PORT_MIN, PORT_MAX, MGMT_PORT = group_ports(group)
    PORT_GROUP = group


PORT_GROUP = 0
PORT_MIN, PORT_MAX, MGMT_PORT = group_ports(0)
SUBNET_PREFIX = "10.200."

MANAGED_MARKER = "# managed-by: workspace-mgr"

# 所有子进程都只拿到这两个变量，不继承调用者的环境（避免 SSH_* 变量传下去，并固定输出语言）。
CHILD_ENV = {"PATH": "/usr/sbin:/usr/bin:/sbin:/bin", "LC_ALL": "C"}

TEMPLATE_DIR = LIB_DIR + "/templates"
PROXY_BIN = LIB_DIR + "/workspace-proxy"
XFER_BIN = LIB_DIR + "/xfer-server"  # 文件通道的受限强制命令（设计 26），通讯区钥匙的 command= 指向它

# 代理出口：每套一个上游代理，这一套的联网流量在它自己的命名空间里被强制转给它。设计见 docs/02-设计/11-代理出口设计.md。
# 配置（含账号口令）放在 root 专用的目录里，文件名是 wsNN.conf；账号口令不进 state.json、日志和命令行参数。
EGRESS_DIR = ETC_DIR + "/egress"
EGRESS_BIN = LIB_DIR + "/workspace-egress"
EGRESS_NFT = "egress.nft"  # 在 TEMPLATE_DIR 里，所有套相同
EGRESS_TCP_PORT = 15001  # 命名空间内 127.0.0.1 上的转发端口，各套互不相干（各在各的命名空间里）
EGRESS_DNS_PORT = 15053
# 转发程序以这一套专用的系统用户 wsNNe 运行（2026-12-11 起，每套一个；以前所有套共用 uid 64800）。
# passwd 的注释一栏写 EGRESS_USER_MARK：只认、只删本系统建的
EGRESS_USER_SUFFIX = "e"
EGRESS_USER_MARK = "workspace-mgr %s egress"
EGRESS_USER_HOME = "/nonexistent"
EGRESS_USER_SHELL = "/usr/sbin/nologin"
# egress.nft 里那条 drop 的 comment：规则在不在、是不是这一版、和现在的配置对不对得上，看它。
# 每套生成的文件里是「wsegress-v4 编号 摘要」（v4：转发程序搬出了命名空间，命名空间里不再给它留直连的路）
EGRESS_RULES_MARK = "wsegress-v4"
EGRESS_TABLE = "wsegress"
EGRESS_LEGACY_TABLE = "wsegress_pin"  # 只在 5.1.4 用过，现在合进了 wsegress
# 服务器这边钉死各套转发程序（按 uid）只能连自己那一套的代理的表。所有配了代理的套合成一份，整张表原子替换
EGRESS_HOST_TABLE = "wsegress_host"
EGRESS_HOST_RULES = EGRESS_DIR + "/host.nft"
EGRESS_HOST_MARK = "wsegress-host-v1"
EGRESS_TYPES = ("socks5", "http")
# Mihomo 代理出口（设计 33，2026-12-12）：配了的套，转发程序的上游是服务器本机这一套自己的 Mihomo（127.0.0.1 上的一个入口），
# 由它连订阅、手动添加或 Clash 文件里选的节点。记录里 egressType 是 "mihomo"，再记跟随方式和选的出口。
EGRESS_MIHOMO = "mihomo"
# follow：跟随服务器默认出口（持续生效，换默认时跟着换）；pinned：单独指定；blocked：已纳管但停用（断网，不回到直连）
EGRESS_MODES = ("follow", "pinned", "blocked")
MIHOMO_DIR = ETC_DIR + "/mihomo"               # 来源、节点、默认出口：root 专用（0700）
MIHOMO_SOURCES = MIHOMO_DIR + "/sources.json"  # 来源（含订阅链接、手动节点的账号口令）和默认出口（0600）
MIHOMO_NODES_DIR = MIHOMO_DIR + "/nodes"       # 订阅、Clash 文件最近一次有效的节点和代理组（0600，每个来源一份）
MIHOMO_BIN = LIB_DIR + "/mihomo"
MIHOMO_VERSION_FILE = LIB_DIR + "/mihomo.version"  # 「v1.19.34 <sha256>」：随服务器包装，单元末尾带上它，换了版本就重启
MIHOMO_PORT_BASE = 17880                       # wsNN 的 Mihomo 入口：127.0.0.1:(17880 + 编号)，只有这一套的转发程序连得上
MIHOMO_USER_SUFFIX = "m"
MIHOMO_USER_MARK = "workspace-mgr %s mihomo"
MIHOMO_LISTENER_USER = "ws"                    # 入口的账号；口令每套随机，只在 wsNN.conf 和这一套的 Mihomo 配置里
MIHOMO_MAX_REQUEST_BYTES = 12 * 1024 * 1024    # 导入 Clash 文件时整份内容经标准输入进来（文件本身最多 8 MiB）
MIHOMO_MAX_CONTENT_BYTES = 8 * 1024 * 1024     # 订阅内容、Clash 文件
MIHOMO_MAX_FILE_BYTES = 16 * 1024 * 1024       # 解析后的节点、配置可能大于导入原文，禁止截断
MIHOMO_MAX_CREDENTIAL_BYTES = 1024 * 1024     # systemd 249 每个单元凭据总量，按单套实际选择展开后的配置计算
MIHOMO_MAX_PINS = 4096                         # 每套地址和端口范围的组合，限制规则表大小
MIHOMO_MAX_PREVIEW_BYTES = 1536 * 1024         # 增改时最多两份公开摘要，接口的输出预算 4 MiB
MIHOMO_MAX_CATALOG_BYTES = 12 * 1024 * 1024    # 列表总输出留出足够余量
MIHOMO_MAX_SOURCES = 32
MIHOMO_MAX_PROXIES = 2000                      # 一个来源最多这么多节点
MIHOMO_MAX_GROUPS = 256
MIHOMO_MAX_INSTANCE_PROXIES = 512              # 一套的 Mihomo 里最多这么多节点（选的组展开后）
MIHOMO_FETCH_TIMEOUT = 20
MIHOMO_FETCH_UA = "clash.meta"                 # 订阅按客户端标识给格式：以 Mihomo 的身份去取，拿到的多是 Clash 格式
MIHOMO_RESOLVE_EVERY = 600                     # 节点的域名每 10 分钟重新解析一次（地址变了，钉死表和配置跟着变）
MIHOMO_TEST_TIMEOUT = 20
EGRESS_MAX_REQUEST_BYTES = 1024

# 每套自己的环境特征（machine-id、时区、语言、屏幕分辨率）。目录 0700 root：工作区能读 /etc，别人读得到就白做了。
# 设计见 docs/02-设计/12-环境特征设计.md。
IDENTITY_DIR = ETC_DIR + "/identity"
IDENTITY_MAX_REQUEST_BYTES = 512
IDENTITY_DEFAULTS = {"timezone": "America/Los_Angeles", "locale": "C.UTF-8", "screen": "1600x900"}
ZONEINFO_DIR = "/usr/share/zoneinfo"

# 文件通道：每套一个以专用用户 wsNNf 身份运行的 sshd（在这一套自己的命名空间里，只监听 10.200.N.2:2222），给本机的 Mutagen、
# sftp、rsync 用；它只看得见 /home/wsNN/data，两边都能读写靠 ACL。管理员经 root 的 ssh 用 ProxyJump 到它，服务器上没有新的对外监听。
# 配置、主机密钥、授权公钥放在 root 专用目录 SSH_DIR/wsNN（单元里只读绑定到 /run/ws-files）。设计见 docs/02-设计/14-文件同步设计.md。
# wsNNf 的家目录在 FILES_HOME_DIR/wsNN（Mutagen 的代理程序装在这里），以 wsNN 运行的单元都看不到这个目录。
SSH_DIR = ETC_DIR + "/ssh"
FILES_HOME_DIR = "/var/lib/workspace-files"
# 每一套的家目录在这里（/home/wsNN）。只有 homefile.py 以 root 读里面的两个小文件：远程桌面口令、微信桥状态
HOMES_ROOT = "/home"
# 拆除不留东西（residue.py）：主机上和一个用户名、uid 有关、可能留下来的地方。只有测试会换
PROC_DIR = "/proc"
NETNS_DIR = "/run/netns"
LINGER_DIR = "/var/lib/systemd/linger"
CRONTAB_DIR = "/var/spool/cron/crontabs"
RUN_USER_DIR = "/run/user"
MAIL_DIRS = ("/var/mail", "/var/spool/mail")
HOST_TMP_DIRS = ("/tmp", "/var/tmp", "/dev/shm")
FILES_USER_SUFFIX = "f"
RDP_DIR = ETC_DIR + "/" + RDP_DIR_NAME
FILES_NS_PORT = 2222
FILES_MAX_KEYS = 5
FILES_MAX_REQUEST_BYTES = 2048
FILES_DEFAULT_DIR = "data"  # 默认同步的目录：/home/wsNN/data（每套创建时就有，只有这套的用户能进）

# ---- 两种类型：工作区（work，原来的）和通讯区（comm，只放微信和微信桥，设计 24）----
ROLE_WORK = "work"
ROLE_COMM = "comm"
ROLES = (ROLE_WORK, ROLE_COMM)
DEFAULT_CONTACT = "主控"          # 通讯区里小号给大号设的备注名，默认值
CONTACT_MAX_CHARS = 32
# 通讯区里微信桥认的微信号（设计 24 D5）：每个号一行，备注名 + 默认智能体；最多 5 个，每个号各开各的会话
# （管理员 2026-11-19：以前是「微信号 + 群合计最多 4 个」，改成微信号最多 5 个、群另外最多 5 个，各算各的）
CONTACTS_MAX = 5
CONTACT_AGENTS = ("claude", "codex")
# 每个号的智能体可以指定模型和推理强度（管理员 2026-11-18）。模型名只许字母、数字、点、下划线、连字符（会拼进启动命令，
# 由 Orca 敲进终端的 shell，所以不能有任何要 shell 解释的字符）；强度按智能体分：claude --effort、codex 的 model_reasoning_effort
CONTACT_MODEL_RE = r"[A-Za-z0-9][A-Za-z0-9._-]{0,63}"
# Codex 的 max、ultra：codex-cli 0.167.1 认，gpt-6.2-astra 等模型支持（2026-11-18）
CONTACT_EFFORTS = {"claude": ("low", "medium", "high", "xhigh", "max"),
                   "codex": ("minimal", "low", "medium", "high", "xhigh", "max", "ultra")}
CONTACTS_FILE = "contacts.json"     # 控制目录里给微信桥读的名单（root 写，微信桥只读）
# 微信群（设计 27 D6-2）：最多 GROUPS_MAX 个（和微信号分开算）；每个群的成员白名单 1 到 GROUP_MEMBERS_MAX 个名字。
# 群名、成员名、小号在群里的名字、新保存的微信号名字都不许有括号：群的标题是「群名(人数)」，带括号的名字会和人数搅在一起
# （D6-1：标题末尾带「(数字)」的一律不当私聊）
GROUPS_MAX = 5
GROUP_MEMBERS_MAX = 10
NAME_BRACKETS = "()（）[]【】"
# 通讯区是共享型：不计入独占内存额度；CPU 忙时让着工作区；整机内存真不够时先被回收（设计 23 第 12.2 节）
COMM_CPU_WEIGHT = 20
COMM_OOM_SCORE_ADJ = 800
COMM_HEADROOM_MB = 512           # 启动通讯区时，整机可用内存至少要比它的软上限多这么多
# 通讯区单独计数同时运行的套数，不占工作区的 MAX_RUNNING 名额（设计 23 第 12.2 节）。limits.conf 没写 MAX_SHARED 时用这个
DEFAULT_MAX_SHARED = 1
MAX_SHARED_LIMIT = 8
COMM_DROPIN = "50-workspace-comm.conf"
# 通讯区用的软件（微信 .deb、OCR wheel）：版本和 SHA256 写死在 COMM_SPEC_FILE，缓存在 COMM_CACHE_DIR（root 所有、工作区只读）
COMM_SPEC_FILE = LIB_DIR + "/comm/comm-packages.json"
COMM_CACHE_DIR = "/var/cache/workspace-mgr/comm"
COMM_UPLOAD_DIR = "/var/tmp/workspace-mgr-comm"   # 安装面板代为上传时放这里，核对 SHA256 后才移进缓存
COMM_DOWNLOAD_TIMEOUT = 1500
WXBRIDGE_DIR = LIB_DIR + "/wxbridge"
# 组件开关里的「微信桥」（设计 19、24）：微信桥是桌面里 Xfce 自启动拉起的进程，root 不读写通讯区的家目录，也不能只杀其中一个进程。
# 所以和 machine-id 一样：root 专用目录里每套一个子目录（父目录 0700，别的套进不去），经桌面单元的 BindReadOnlyPaths
# 只绑进这一套，成为 WXBRIDGE_CTL_MOUNT。关掉 = 在里面放一个 WXBRIDGE_OFF_FILE，打开 = 删掉。微信桥入口启动时先看它，运行中的微信桥也轮询它。
# 挂载点放在桌面单元自己的私有 /tmp 里（PrivateTmp=yes，每次启动都是新的）：systemd 要先建挂载点再绑，放在 /run 下时
# 建在各套共用的主机 /run 上，别的套（包括智能体所在的工作区）都能看到这个名字（D1 真机验收 D1-5）。
WXBRIDGE_CTL_DIR = ETC_DIR + "/wxbridge"
WXBRIDGE_CTL_MOUNT = "/tmp/.wxbridge-control"
# 4.6.0-comm 用过的挂载点：主机 /run 上留下的空目录，没有通讯区桌面在运行时由 start 删掉
WXBRIDGE_LEGACY_MOUNT = "/run/wxbridge-control"
WXBRIDGE_OFF_FILE = "off"
# 管理页面上的「人工模式 / 自动模式」开关（wxbridge-mode）：控制目录里 {"mode": "manual"|"auto", "seq": 毫秒数}。
# 微信桥发现 seq 比自己上次处理的新，就建（manual）或删（auto）自己家目录里的 pause 文件；之后桌面图标、/暂停、/继续照旧能拨，谁后动听谁的。
WXBRIDGE_MODE_FILE = "mode.json"
# 目标工作区的家目录（一行，比如 /home/alice）：2026-11-20 起用户名可以自己指定，微信桥默认在目标的家目录里开终端，
# 不能再按 /home/<编号> 算。root 写，微信桥只读（run.target_home）
WXBRIDGE_TARGET_HOME_FILE = "target-home"

# ---- Orca 通道 orcalink（设计 25）：通讯区 → 它的目标工作区的 Orca 端口，单向、一个端口 ----
# 规则运行时插进 wsiso 表的 forward 链最前面，注释带这个前缀（对账只认它）：<前缀>-<通讯区>-<目标>-<目标端口>-new|est-out|est-back
# （分隔符是连字符：nft 命令行里不加引号的字符串不许有冒号）
ORCALINK_RULE_PREFIX = "workspace-mgr-orcalink"
ORCALINK_NFT_FAMILY = "inet"
ORCALINK_NFT_CHAIN = "forward"
# 通讯区命名空间里的本机转发（wsNN-orcalink.service，workspace-proxy）和配对的一次性单元（wsNN-orcapair.service）
ORCALINK_UNIT_TEMPLATE = "wsNN-orcalink.service"
ORCAPAIR_UNIT_TEMPLATE = "wsNN-orcapair.service"
ORCAPAIR_SCRIPT = LIB_DIR + "/setup/ws-orcapair.sh"
# 配对链接只在这个 root 专用的临时文件里（0600），用完即删；经 LoadCredential 交给一次性单元
ORCAPAIR_FILE_PREFIX = RUN_DIR + "/pair-"
ORCAPAIR_TIMEOUT = 120
# 现做 Orca 配对码（设计 25 第十四节）：管理页面「复制 Orca 配对链接」用。一次性单元 wsNN-orcaoffer.service 在这一套的沙箱里
# 执行 orca pair，结果（一行配对链接）由 systemd 写进这个 root 专用的文件，读完即删
ORCAOFFER_UNIT_TEMPLATE = "wsNN-orcaoffer.service"
ORCAOFFER_SCRIPT = LIB_DIR + "/setup/ws-orcaoffer.sh"
ORCAOFFER_FILE_PREFIX = RUN_DIR + "/offer-"
ORCAOFFER_TIMEOUT = 60

# ---- 文件互传通道 filelink（设计 26）：通讯区 → 目标工作区文件通道的 2222，钥匙只能跑 xfer-server，只碰 data/transfer ----
# 规则和 Orca 通道同一套对账（orcalink.reconcile）：注释前缀不同，端口是 FILES_NS_PORT
FILELINK_RULE_PREFIX = "workspace-mgr-filelink"
XFER_DIR = "transfer"  # 目标的 data 目录下的交换目录，里面只有 in/ 和 out/
# 钥匙交给通讯区的一次性单元（wsNN-xferkey.service）：私钥和钉住的主机公钥经 LoadCredential，用完即删
XFERKEY_UNIT_TEMPLATE = "wsNN-xferkey.service"
XFERKEY_SCRIPT = LIB_DIR + "/setup/ws-xferkey.sh"
XFERKEY_FILE_PREFIX = RUN_DIR + "/xferkey-"
XFERHOST_FILE_PREFIX = RUN_DIR + "/xferhost-"
XFERKEY_TIMEOUT = 60

# ---- 本地算力站（设计 29）：每套一个专用账号 wsNNc，只能经 sshd 的 Match 配置跑网关 compute-gate ----
COMPUTE_STATE_DIR = "/var/lib/workspace-compute"   # <套>/policy.json、pair.json；root 的，账号只读
COMPUTE_KEYS_DIR = "/etc/workspace-compute/keys"   # 账号名 → authorized_keys（root 的，账号改不了；sshd 的 AuthorizedKeysFile 指向这里）
COMPUTE_RUN_DIR = "/run/workspace-compute"         # <套>/gate.sock：网关在线时才有
COMPUTE_GATE_BIN = "/usr/local/sbin/compute-gate"
COMPUTE_SHELL = "/bin/sh"                          # sshd 经用户的 shell 运行强制命令，nologin 不行；钥匙带 restrict，强制命令只能是网关
COMPUTE_MAX_REQUEST_BYTES = 4096
COMPUTE_PAIR_DAYS = (0, 30)                        # 配对文件有效期（天）的范围；0 是长期有效（管理员 2026-11-28 要）
COMPUTE_PAIR_DEFAULT_DAYS = 7
# 长期有效的配对文件写这个到期时间：电脑上的算力站、面板、管理页面都按普通日期处理，不用改格式；
# 一次性钥匙那一行不写 expiry-time。仍然只能用一次，生成新的或「作废它」时失效
COMPUTE_PAIR_FOREVER = "9999-12-31T23:59:59Z"
COMPUTE_STATION_COMMENT = "compute-station"        # 长期钥匙的注释（配对成功后登记）
COMPUTE_PAIR_COMMENT = "compute-pair-"             # 一次性钥匙的注释前缀，后面是配对编号
COMPUTE_STATION_DAYS = (0, 3650)                   # 每台算力站的有效期（天，从配对成功算起）；0 是长期（设计 29 十六）
COMPUTE_LABEL_MAX = 16                             # 编号旁的备注（管理员写的）最多几个字
COMPUTE_MODES = ("single", "multi")                # 单算力站（默认）/ 多算力站
# 配对登记（设计 29 第十节）：网关（wsNNc）把电脑交上来的长期公钥写进 /run/workspace-compute/<套>/pair-request.json，
# 这个 path 单元看到文件就以 root 运行 workspace-ctl compute register-key <套>，结果写回 pair-result.json。
COMPUTE_REGISTER_UNIT = "workspace-compute-register@%s.path"

BIN = {
    "nft": "/usr/sbin/nft",
    "ip": "/usr/sbin/ip",
    "ss": "/usr/bin/ss",
    "sshd": "/usr/sbin/sshd",
    "ssh-keygen": "/usr/bin/ssh-keygen",
    "openssl": "/usr/bin/openssl",
    "chown": "/usr/bin/chown",
    "systemctl": "/usr/bin/systemctl",
    "iptables": "/usr/sbin/iptables",
    "useradd": "/usr/sbin/useradd",
    "userdel": "/usr/sbin/userdel",
    "pkill": "/usr/bin/pkill",
    "passwd": "/usr/bin/passwd",
    "getent": "/usr/bin/getent",
    "id": "/usr/bin/id",
    "sudo": "/usr/bin/sudo",
    "python3": "/usr/bin/python3",
    "journalctl": "/usr/bin/journalctl",
    "apt-get": "/usr/bin/apt-get",
    "dpkg-query": "/usr/bin/dpkg-query",
    "env": "/usr/bin/env",
    "locale": "/usr/bin/locale",
    "curl": "/usr/bin/curl",
    "sha256sum": "/usr/bin/sha256sum",
    "mv": "/usr/bin/mv",
    "chmod": "/usr/bin/chmod",
    "rm": "/usr/bin/rm",
    "snap": "/usr/bin/snap",
}

# 白名单端口（设计 34）：管理员给某一套设的端口，主机 127.0.0.1:P 转到这一套的 nsIp:P，经隧道在专用浏览器里打开。
# 每套最多 4 个、整台服务器最多 16 个；一个端口在一台服务器上只能属于一套。
OPEN_PORTS_PER_WS = 4
OPEN_PORTS_PER_HOST = 16
OPEN_PORT_MIN = 1024
OPEN_UNIT_TEMPLATE = "wsNN-open.service"
# 请求里可以带每个端口的别名（最多 16 个字，汉字转义后 6 字节一个）：4 × 约 110 字节加端口，1024 够用
OPEN_REQUEST_BYTES = 1024
# 别名：卡片按钮上显示的短名字，按不可信文字处理（显示时转义，不拼进命令、链接、单元文件）。
# 只许 ASCII 字母数字、常用汉字和中间的空格 - _ .，首尾必须是字母数字或汉字；和 test-vectors/open-ports.json 的样例一致
OPEN_PORT_NAME_MAX = 16
# 系统自己的端口（区间，含两端）：四组都算（管理员电脑上可能同时连着别的组的服务器），和 test-vectors/open-ports.json 一致。
OPEN_PORT_RESERVED = (
    (2222, 2222, "文件通道"),
    (5901, 5901, "桌面（Xvnc）"),
    (6768, 6779, "工作区和管理页面"),
    (6788, 6807, "安装面板和桥接"),
    (7768, 7779, "工作区和管理页面（1 组）"),
    (8768, 8779, "工作区和管理页面（2 组）"),
    (9768, 9779, "工作区和管理页面（3 组）"),
    (10800, 10899, "连接脚本的 SOCKS"),
    (15001, 15001, "代理出口"),
    (15053, 15053, "代理出口"),
    (17880, 17899, "Mihomo 入口"),
    (26768, 26775, "Orca 客户端隧道"),
    (27768, 27775, "Orca 客户端隧道（1 组）"),
    (28768, 28775, "Orca 客户端隧道（2 组）"),
    (29768, 29775, "Orca 客户端隧道（3 组）"),
    (33890, 33999, "远程桌面"),
    (35890, 35999, "浏览器桌面"),
)
# Chromium net/base/port_util.cc 的 kRestrictedPorts 里 1024 以上的：浏览器本来就不让打开（ERR_UNSAFE_PORT）
CHROME_UNSAFE_PORTS = (1719, 1720, 1723, 2049, 3659, 4045, 4190, 5060, 5061, 6000, 6566,
                       6665, 6666, 6667, 6668, 6669, 6679, 6697, 10080)
