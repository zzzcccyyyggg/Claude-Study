#!/usr/bin/python3 -I
# managed-by: workspace-mgr
"""浏览器桌面（noVNC）的 websockify：和 /usr/bin/websockify 完全一样，只是每个回应多一个 Cache-Control: no-cache。

为什么（2026-11-20，设计 22 第十五节）：websockify 0.10 发 noVNC 的网页只带 Last-Modified、不带 Cache-Control。
软件包里的文件是几年前的，浏览器按「最后修改时间的十分之一」自己算新鲜期，能把旧的 core/rfb.js 当成新鲜的用上几个月，
根本不问服务器。专用浏览器的用户目录按工作区端口命名，拆掉重建同一个编号（端口一样）还是那个用户目录，
光标补丁（第十二节）就一直到不了浏览器，拖动照样「很重」。no-cache：浏览器每次都问一句，文件没变服务器回 304，
不多传数据；变了（补丁、软件包升级）马上拿到新的。

只换回应头：参数、监听、目标、网页目录都由命令行给，和原来的 websockify 一样；websocket 转发不受影响。
"""

import sys

sys.dont_write_bytecode = True

from websockify import websocketproxy  # noqa: E402


class NoCacheHandler(websocketproxy.ProxyRequestHandler):
    def end_headers(self):
        self.send_header("Cache-Control", "no-cache")
        super().end_headers()


class NoCacheProxy(websocketproxy.WebSocketProxy):
    def __init__(self, *args, **kwargs):
        kwargs["RequestHandlerClass"] = NoCacheHandler
        super().__init__(*args, **kwargs)


if __name__ == "__main__":
    # websockify_init 按名字找 WebSocketProxy（调用时才找），换成我们的就行；--libserver 用的 LibProxyServer 也接 RequestHandlerClass
    websocketproxy.WebSocketProxy = NoCacheProxy
    _lib = websocketproxy.LibProxyServer

    class NoCacheLibServer(_lib):
        def __init__(self, RequestHandlerClass=NoCacheHandler, **kwargs):
            super().__init__(RequestHandlerClass=RequestHandlerClass, **kwargs)

    websocketproxy.LibProxyServer = NoCacheLibServer
    sys.exit(websocketproxy.websockify_init())
