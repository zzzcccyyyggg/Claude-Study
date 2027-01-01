"""在桌面会话总线上占用 org.freedesktop.Notifications，接住微信发的通知。会话里本来没有通知服务。"""
import json
import time

from .common import Fail, out_path, say

NAME = "org.freedesktop.Notifications"
PATH = "/org/freedesktop/Notifications"


def serve(seconds, on_notify=None, until=None):
    """接管通知服务 seconds 秒；until() 返回真（例如已收到够数）再多等 3 秒就提前结束。"""
    try:
        import dbus
        import dbus.service
        from dbus.mainloop.glib import DBusGMainLoop
        from gi.repository import GLib
    except ImportError as exc:
        raise Fail("缺少 dbus-python 或 gi：%s" % exc)
    DBusGMainLoop(set_as_default=True)
    try:
        bus = dbus.SessionBus()
    except dbus.exceptions.DBusException as exc:
        raise Fail("连不上桌面会话总线：%s" % exc)
    got = bus.request_name(NAME, dbus.bus.NAME_FLAG_DO_NOT_QUEUE)
    if got not in (dbus.bus.REQUEST_NAME_REPLY_PRIMARY_OWNER, dbus.bus.REQUEST_NAME_REPLY_ALREADY_OWNER):
        raise Fail("通知服务的名字已经被别的程序占用（桌面里装了通知守护进程？）")
    log_path = out_path("notify.jsonl")
    received = []

    class Server(dbus.service.Object):
        counter = 0

        @dbus.service.method(NAME, in_signature="susssasa{sv}i", out_signature="u")
        def Notify(self, app, replaces, icon, summary, body, actions, hints, timeout):
            Server.counter += 1
            item = {"t": time.time(), "app": str(app), "summary": str(summary), "body": str(body)}
            received.append(item)
            with open(log_path, "a", encoding="utf-8") as f:
                f.write(json.dumps(item, ensure_ascii=False) + "\n")
            if on_notify:
                on_notify(item)
            return dbus.UInt32(replaces or Server.counter)

        @dbus.service.method(NAME, in_signature="", out_signature="as")
        def GetCapabilities(self):
            return ["body"]

        @dbus.service.method(NAME, in_signature="", out_signature="ssss")
        def GetServerInformation(self):
            return ("wxbridge-diag", "wxbridge", "0.1", "1.2")

        @dbus.service.method(NAME, in_signature="u", out_signature="")
        def CloseNotification(self, nid):
            pass

    server = Server(bus, PATH)
    loop = GLib.MainLoop()
    GLib.timeout_add_seconds(int(seconds), loop.quit)
    if until:
        state = {"done_at": None}

        def check():
            if until():
                state["done_at"] = state["done_at"] or time.time()
                if time.time() - state["done_at"] >= 3:
                    loop.quit()
                    return False
            return True

        GLib.timeout_add(500, check)
    say("通知服务已就位，最多接收 %d 秒" % seconds)
    try:
        loop.run()
    except KeyboardInterrupt:
        pass
    finally:
        # 一定要注销：同一个进程里诊断会接管两次（前台、后台），D-Bus 不允许同一条连接上两次注册同一个路径
        # （2026-11-16 真机第二次接管时 KeyError，后台那一轮「出错」）
        server.remove_from_connection()
        bus.release_name(NAME)
    return received
