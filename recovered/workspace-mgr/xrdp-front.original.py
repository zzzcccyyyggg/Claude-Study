#!/usr/bin/python3 -I
# managed-by: workspace-mgr
"""先在命名空间回环上听 127.0.0.2:590，再换成 xrdp 自己。

xrdp 0.9 的 libvnc 连 Xvnc 时不关 Nagle。ini 里的 tcp_nodelay 只作用在 RDP
的监听套接字上，改不到这一跳。鼠标是 6 字节，对端一旦推迟确认（双向传数据之后
大约 40 毫秒），下一个鼠标包就被攒住。workspace-proxy 每次读之前打开 TCP_QUICKACK，
确认马上发回去。转到 Xvnc 的那一端关 Nagle。

127.0.0.2 不是 127.0.0.1：xrdp 见到 127.0.0.1 会先连 ::1。它仍是这一套命名空间
自己的回环，别的机器连不到。590 在 1024 以下，本单元有 CAP_NET_BIND_SERVICE，
工作区抢不走。Xvnc 还是只听 10.200.N.2:5901。浏览器桌面不经过这里。

参数两个，由单元写死：工作区地址（10.200.N.2）、xrdp 配置的绝对路径。
不读环境变量，不起 shell。监听起来之后 exec xrdp，systemd 的主进程仍是 xrdp。
转发程序是子进程，停单元时和 xrdp 一起被收掉。
"""

import os
import subprocess
import sys
import time

sys.dont_write_bytecode = True

PROXY = "/usr/local/lib/workspace-mgr/workspace-proxy"
XRDP = "/usr/sbin/xrdp"
# 等转发程序开始监听最多这么久。以前是 2 秒：开机时几套桌面一起启动、服务器又小的话不够，而单元 5 分钟里失败 5 次
# 就不再重试，远程桌面要等人手动启动（设计 35）。转发程序自己退出时马上失败，不会等满。要小于 lifecycle 等端口的 30 秒。
LISTEN_WAIT_SECONDS = 20
LISTEN_HOST = "127.0.0.2"
LISTEN_PORT = 590
TARGET_PORT = 5901


def _valid_ip(text):
    """只接受这一套工作区在命名空间里的地址：10.200.0.2 到 10.200.7.2。"""
    parts = text.split(".")
    if len(parts) != 4:
        return False
    nums = []
    for part in parts:
        if not part.isdigit() or str(int(part)) != part:
            return False
        nums.append(int(part))
    return nums[0] == 10 and nums[1] == 200 and 0 <= nums[2] <= 7 and nums[3] == 2


def _valid_config(text):
    """只接受这一套单元的 LoadCredential 路径，不接受别的文件。"""
    prefix = "/run/credentials/ws0"
    suffix = "-xrdp.service/xrdp.ini"
    if not text.startswith(prefix) or not text.endswith(suffix):
        return False
    number = text[len(prefix):-len(suffix)]
    return len(number) == 1 and number in "12345678"


def _proc_token(host, port):
    octets = [int(part) for part in host.split(".")]
    return "%02X%02X%02X%02X:%04X" % (octets[3], octets[2], octets[1], octets[0], port)


def _listening(host, port):
    token = _proc_token(host, port)
    try:
        handle = open("/proc/net/tcp", encoding="ascii")
    except OSError:
        return False
    with handle:
        for line in handle:
            parts = line.split()
            if len(parts) >= 4 and parts[1].upper() == token and parts[3] == "0A":
                return True
    return False


def main(argv):
    if len(argv) != 2 or not _valid_ip(argv[0]) or not _valid_config(argv[1]):
        return 2
    try:
        proc = subprocess.Popen(
            [PROXY, "--listen", "%s:%d" % (LISTEN_HOST, LISTEN_PORT),
             "--target", "%s:%d" % (argv[0], TARGET_PORT)],
            stdin=subprocess.DEVNULL,
            stdout=subprocess.DEVNULL,
            stderr=subprocess.DEVNULL,
            close_fds=True,
        )
    except OSError:
        return 1
    deadline = time.monotonic() + LISTEN_WAIT_SECONDS
    while time.monotonic() < deadline:
        if _listening(LISTEN_HOST, LISTEN_PORT):
            break
        if proc.poll() is not None:
            return 1
        time.sleep(0.02)
    else:
        try:
            proc.kill()
        except OSError:
            pass
        return 1
    try:
        os.execv(XRDP, [XRDP, "--nodaemon", "--config", argv[1]])
    except OSError:
        try:
            proc.kill()
        except OSError:
            pass
        return 1
    return 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
