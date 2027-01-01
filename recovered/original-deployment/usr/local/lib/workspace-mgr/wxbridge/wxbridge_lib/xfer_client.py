"""通讯区这一侧的文件通道客户端（设计 26 第六节）：经 ssh 在目标工作区跑受限的 xfer-server。

钥匙、钉住的主机公钥、目标地址是 workspace-ctl filelink key 经一次性单元放进 ~/.ssh 的三个文件：
    xfer_ed25519      私钥
    xfer_known_hosts  钉住的目标主机公钥（不信任第一次连接）
    xfer_target       wsNNf@10.200.N.2
这把钥匙在目标那边只能跑 xfer-server，所以这里能做的事就是下面四个：ls、put、get、sweep。

名字做百分号编码再放进命令（xfer-server 的命令行里只有 A-Za-z0-9._~%- 和单个空格），不经任何 shell 去解释。
错误只归成固定的几种；日志和报错里**不带名字、不带内容**。
"""
import hashlib
import json
import os
import subprocess
from urllib.parse import quote

PORT = 2222
KEY, KNOWN_HOSTS, TARGET = "xfer_ed25519", "xfer_known_hosts", "xfer_target"

# xfer-server 回的固定词 + 这一侧的两种：unreachable（连不上、钥匙被撤销、ssh 自己出错）、timeout、bad-reply（回的不是约定的样子）
SERVER_ERRORS = {"bad-request", "bad-name", "bad-size", "bad-hash", "too-big", "full", "not-found", "exists-different",
                 "busy", "unavailable", "timeout"}
LOCAL_ERRORS = {"unreachable", "bad-reply", "not-configured"}


class XferError(Exception):
    """code 是固定词，进日志也没关系。"""

    def __init__(self, code):
        super().__init__(code)
        self.code = code


def encode_name(name):
    return quote(name, safe="")


def sha256(data):
    return hashlib.sha256(data).hexdigest()


class XferClient:
    def __init__(self, ssh_dir=None, run=subprocess.run, port=PORT, connect_timeout=10, ssh="ssh", strict_target=True):
        self.ssh_dir = ssh_dir or os.path.join(os.path.expanduser("~"), ".ssh")
        self.run, self.port, self.connect_timeout, self.ssh = run, port, connect_timeout, ssh
        self.strict_target = strict_target  # 只有测试会关：真实环境里目标永远是 wsNNf@10.200.N.2

    def _path(self, name):
        return os.path.join(self.ssh_dir, name)

    def configured(self):
        """三个文件都在、都是普通文件（不是符号链接）：钥匙已经交过来了。"""
        return all(os.path.isfile(self._path(n)) and not os.path.islink(self._path(n)) for n in (KEY, KNOWN_HOSTS, TARGET))

    def _target(self):
        try:
            with open(self._path(TARGET), encoding="ascii") as f:
                target = f.read().strip()
        except (OSError, UnicodeError):
            raise XferError("not-configured")
        user, _, host = target.partition("@")
        if " " in target or not user or not host or target.startswith("-"):
            raise XferError("not-configured")
        if self.strict_target and not (user.startswith("ws0") and user.endswith("f") and host.startswith("10.200.")):
            raise XferError("not-configured")
        return target

    def argv(self, request):
        """要执行的 ssh 命令（参数数组）。request 是一整条请求文字，作为 ssh 的一个远程命令参数。"""
        return [self.ssh, "-T", "-i", self._path(KEY), "-p", str(self.port),
                "-o", "IdentitiesOnly=yes", "-o", "BatchMode=yes", "-o", "StrictHostKeyChecking=yes",
                "-o", "UserKnownHostsFile=" + self._path(KNOWN_HOSTS), "-o", "ConnectTimeout=%d" % self.connect_timeout,
                "-o", "ServerAliveInterval=10", "-o", "ServerAliveCountMax=3", "-o", "ClearAllForwardings=yes",
                "-o", "ForwardAgent=no", "-o", "ForwardX11=no", "-o", "LogLevel=ERROR",
                self._target(), request]

    def call(self, words, data=b"", timeout=120):
        """发一条请求，返回 (头 JSON, 头后面的字节)。服务器回 ok:false 就抛 XferError(它给的固定词)。"""
        if not self.configured():
            raise XferError("not-configured")
        argv = self.argv(" ".join(words))
        try:
            proc = self.run(argv, input=data, stdout=subprocess.PIPE, stderr=subprocess.DEVNULL, timeout=timeout)
        except subprocess.TimeoutExpired:
            raise XferError("timeout")
        except OSError:
            raise XferError("unreachable")
        head, _, rest = (proc.stdout or b"").partition(b"\n")
        try:
            reply = json.loads(head.decode("utf-8"))
        except (ValueError, UnicodeError):
            # 不是 JSON：ssh 自己没连上（255）、钥匙被撤销、主机公钥对不上……都归 unreachable
            raise XferError("unreachable")
        if not isinstance(reply, dict) or type(reply.get("ok")) is not bool:
            raise XferError("bad-reply")
        if not reply["ok"]:
            code = reply.get("err")
            raise XferError(code if code in SERVER_ERRORS else "bad-reply")
        return reply, rest

    # ---- 四个动作 ----

    def ls(self, which):
        """[{name, size, mtime_ns}]。which 是 in 或 out。"""
        if which not in ("in", "out"):
            raise ValueError("which")
        reply, _ = self.call(["ls", which])
        items = reply.get("items")
        if not isinstance(items, list):
            raise XferError("bad-reply")
        out = []
        for item in items:
            if (isinstance(item, dict) and isinstance(item.get("name"), str) and type(item.get("size")) is int
                    and type(item.get("mtime_ns")) is int):
                out.append({"name": item["name"], "size": item["size"], "mtime_ns": item["mtime_ns"]})
        return out

    def put(self, name, data):
        """存进目标的 in/。返回 "stored" 或 "exists-same"。同名不同内容抛 XferError("exists-different")。"""
        reply, _ = self.call(["put", encode_name(name), str(len(data)), sha256(data)], data=data)
        result = reply.get("result")
        if result not in ("stored", "exists-same"):
            raise XferError("bad-reply")
        return result

    def get(self, name):
        """取目标 out/ 里的文件，核对大小和 sha256，返回字节。"""
        reply, rest = self.call(["get", encode_name(name)])
        size, digest = reply.get("size"), reply.get("sha256")
        if type(size) is not int or not isinstance(digest, str) or len(rest) != size or sha256(rest) != digest:
            raise XferError("bad-reply")
        return rest

    def sweep(self, days):
        """清 in/ 里超过 days 天的普通文件，返回删了几个。"""
        reply, _ = self.call(["sweep", str(int(days))])
        removed = reply.get("removed")
        if type(removed) is not int:
            raise XferError("bad-reply")
        return removed
