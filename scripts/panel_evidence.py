"""Check a fixed pair of saved panel bundles as data. No JavaScript is run."""

import hashlib
from pathlib import Path
import re
import stat

# The route digest is independent of order and line numbers. HTTP method is
# part of the key. The 7 local extensions never count as original routes.
ROUTE_DIGEST = "02085ad4f12ab8912506a8394134f6d76e85b1db63a76ffa7cf8bdd309202dc5"
EXTRA = frozenset(
    {("GET", "/api/mihomo")} |
    {("POST", "/api/mihomo/" + key) for key in ("add", "update", "refresh", "remove", "default", "test")}
)
API = ("api/server.js", 1789552, "5b370f1a44ede97d0e1a4d3a29480c7780b12d40686e1d92e981daa8284eeff8")
WEB = ("web/assets/index-BdvXlkuA.js", 343028, "57ce377f9e5c0bb957a0d4d68f0a369c2bf50545ab1614d02ab840d40d3e9ff7")
DECLARATION = re.compile(r'^\s*app\.(get|post|put|delete|patch|options|head)\("(/api/[^"]+)"')

# These locations only confirm the cited fields are present. Interactions
# are tested in Go and Node against our embedded panel, not the saved page.
API_LINES = (
    (40148, 40185, "state failedStep failed running"),
    (42490, 42517, "safeHostCleanScan dataDisks homes items big partial"),
    (42551, 42614, "workload running effective station"),
    (43090, 43123, "record state failedStep derivedState identity"),
    (43870, 43880, "configured screen machineIdSet"),
)
# WEB_RANGES uses half-open Unicode code point offsets after UTF-8 decoding.
# The capacity and roster slices already contain the single-target rule and
# the save handler. Check those fields in place to avoid counting them twice.
WEB_RANGES = (
    (95050, 95288, "1024 GB MB"),
    (105238, 106018, "cpuCores memAllocatableMB memCommittedMB remainingMB memAvailableMB "
                     "defaultCpus defaultMemoryMB target lost length===1 includes 请选择 重新选择"),
    (106021, 106350, "memAvailableMB minMemoryMB 512 Math.floor Math.min"),
    (108581, 110126, "defaultCpus defaultMemoryMB remainingMB Math.min Math.max"),
    (141252, 143184, "sharedRunning maxShared maxRunning memAvailableMB 可用内存 可分配"),
    (287233, 288593, "remainingMB 默认 用满整机"),
    (106604, 108735, "members split trim 群名 小号"),
    (122287, 124035, "timezone locale screen"),
    (150215, 155999, "server station effective running cancelling maxJobs"),
    (192450, 194738, "station effective running cancelling"),
    (227840, 228930, "members agent model effort private group contacts groups Array.isArray set-contacts"),
    (202300, 206963, "时区 locale screen 语言环境"),
    (251050, 251705, "时区 machineIdSet"),
    # Host channels, roster controls, target changes, submission and form hints.
    (127025, 127316, "features comm private group 只开私聊 只开群聊 没装通讯区"),
    (252250, 254400, "private group contact-add 微信号 微信群 只开了群聊"),
    (281501, 282034, "filter comm destroyed destroying target lost map"),
    (282618, 283337, "includes target private contact orcalink /api/workspaces"),
    (284008, 285834, "comm-target-select ws-target-hint 请选择 comm-target-problem private ws-contact 群聊"),
)


def saved_text(directory, spec):
    """Read only pinned regular files. Never echo private contents or paths."""
    name, size, sha = spec
    try:
        f = Path(directory)
        for segment in ("", *Path(name).parts):
            f = f / segment
            info = f.lstat()
            if stat.S_ISLNK(info.st_mode) or (
                getattr(info, "st_file_attributes", 0) & stat.FILE_ATTRIBUTE_REPARSE_POINT
            ):
                raise ValueError("部署样本不能是链接或重解析点")
        if not stat.S_ISREG(info.st_mode) or info.st_size != size:
            raise ValueError("样本类型或文件长度与记录不符")
        with f.open("rb") as stream:
            data = stream.read(size + 1)
    except OSError:
        raise ValueError("未能读取指定部署目录中的 " + name) from None
    if len(data) != size or hashlib.sha256(data).hexdigest() != sha:
        raise ValueError("部署样本摘要与记录不符")
    return data.decode("utf-8")


def check_fields(text, words, start):
    if any(word not in text for word in words.split()):
        raise ValueError(f"证据位置 {start} 不包含预期字段")


def saved_routes(directory):
    api = saved_text(directory, API).splitlines()
    web = saved_text(directory, WEB)
    rows = [(m[1].upper(), m[2]) for line in api if (m := DECLARATION.match(line))]
    if len(rows) != len(set(rows)):
        raise ValueError("原始服务包含重复路由")
    for lo, hi, words in API_LINES:
        check_fields("\n".join(api[lo-1:hi]), words, lo)
    for lo, hi, words in WEB_RANGES:
        check_fields(web[lo:hi], words, lo)
    return set(rows)


def check_manifest(keys, directory=None):
    routes = set(keys)
    if len(keys) != len(routes) or not EXTRA.issubset(routes):
        raise ValueError("面板路由重复或缺少扩展示例")
    original = routes - EXTRA
    canonical = "".join(f"{method} {path}\n" for method, path in sorted(original))
    if len(original) != 40 or hashlib.sha256(canonical.encode("utf-8")).hexdigest() != ROUTE_DIGEST:
        raise ValueError("原版路由清单与面板示例不符，请核对方法与路径")
    result = {
        "original": len(original),
        "get": sum(m == "GET" for m, _ in original),
        "post": sum(m == "POST" for m, _ in original),
        "extensions": len(EXTRA),
        "route_sha256": ROUTE_DIGEST,
        "saved_bundles_checked": False,
    }
    if directory is not None:
        if saved_routes(directory) != original:
            raise ValueError("当前示例与已核验的部署路由不同")
        result.update(saved_bundles_checked=True, api_sections=len(API_LINES), web_sections=len(WEB_RANGES))
    return result
