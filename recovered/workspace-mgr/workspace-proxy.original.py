#!/usr/bin/python3 -I
# managed-by: workspace-mgr
"""把本机回环上的一个端口转到另一个 IPv4 地址。

--listen 只接受 127.0.0.1 或 127.0.0.2。别的地址直接退出，避免误配成对外监听。
127.0.0.2 仍是回环（127.0.0.0/8），只给命名空间里的 xrdp 用：xrdp 0.9 见到
字符串 127.0.0.1 会先连 ::1，非阻塞时这一步不成功就不再试 IPv4。
"""

import socket
import sys
import threading

sys.dont_write_bytecode = True


def _port(text):
    if not text.isdigit() or not (1 <= int(text) <= 65535) or str(int(text)) != text:
        raise ValueError(text)
    return int(text)


def _ipv4(text):
    parts = text.split(".")
    if len(parts) != 4:
        raise ValueError(text)
    for part in parts:
        if not part.isdigit() or str(int(part)) != part or not (0 <= int(part) <= 255):
            raise ValueError(text)
    return text


# 127.0.0.2：命名空间内 xrdp → Xvnc 的那一跳。不能写成 127.0.0.1，原因见模块说明。
_LISTEN_HOSTS = ("127.0.0.1", "127.0.0.2")


def parse_listen(text):
    host, sep, port = text.rpartition(":")
    if sep != ":" or host not in _LISTEN_HOSTS:
        raise ValueError(text)
    return host, _port(port)


def parse_target(text):
    host, sep, port = text.rpartition(":")
    if sep != ":":
        raise ValueError(text)
    return _ipv4(host), _port(port)


def parse_args(argv):
    if len(argv) != 4 or argv[0] != "--listen" or argv[2] != "--target":
        raise ValueError(argv)
    return parse_listen(argv[1]), parse_target(argv[3])


def _tune(sock):
    """自己写出的小包不等 Nagle。对端那只套接字关不了，见 _quickack。"""
    try:
        sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
    except OSError:
        pass
    _quickack(sock)


def _quickack(sock):
    """马上确认，不把确认推迟大约 40 毫秒。

    这个开关不粘：内核发过一次确认就清掉，所以每次读之前都要再开一次。
    xrdp 0.9 的 libvnc 连出去时不关 Nagle。画面从另一头回来之后连接进入 pingpong，
    确认被推迟，鼠标那种 6 字节的包就要等这一次确认才发得出去。我们改不了 xrdp
    自己的套接字，但确认是我们发的：这里马上确认，对端的 Nagle 就不用等。
    """
    try:
        sock.setsockopt(socket.IPPROTO_TCP, socket.TCP_QUICKACK, 1)
    except OSError:
        pass


def _pipe(left, right):
    try:
        while True:
            _quickack(left)
            data = left.recv(65536)
            if not data:
                break
            right.sendall(data)
    except OSError:
        pass
    finally:
        for sock in (left, right):
            try:
                sock.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass


def _handle(client, target):
    try:
        remote = socket.create_connection(target, timeout=10)
    except OSError:
        client.close()
        return
    # timeout=10 只该管「连上」。不取消的话，这个套接字之后每次读都带 10 秒超时，
    # 连接空闲 10 秒（远程桌面画面不动时 xrdp 就不发数据）就会被当成错误切断。
    # 对端真的没了由 TCP 保活发现，不靠读超时。
    remote.settimeout(None)
    for sock in (client, remote):
        _tune(sock)
        try:
            sock.setsockopt(socket.SOL_SOCKET, socket.SO_KEEPALIVE, 1)
        except OSError:
            pass
    threading.Thread(target=_pipe, args=(client, remote), daemon=True).start()
    _pipe(remote, client)
    client.close()
    remote.close()


def serve(listen, target):
    server = socket.socket()
    try:
        server.setsockopt(socket.SOL_SOCKET, socket.SO_REUSEADDR, 1)
        server.bind(listen)
        server.listen(50)
        while True:
            client, _addr = server.accept()
            threading.Thread(target=_handle, args=(client, target), daemon=True).start()
    finally:
        server.close()


def main(argv):
    try:
        listen, target = parse_args(argv)
    except ValueError:
        return 2
    try:
        serve(listen, target)
    except OSError:
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
