"""判定与清洗层：图片和文件的检查（设计 26 第五节）。纯函数（图片重编码用 Pillow）。

收（微信 → 目标工作区）：按文件头魔数判真实类型、不信扩展名；白名单；大小；文件名清洗；图片重新编码去掉 EXIF 等元数据。
发（目标工作区 → 微信）：同样的类型和大小；文件名黑名单；文本内容过第十节的 Redact；看不到里面的类型（压缩包、Office）要 /确认。

文件**永不执行、永不解压**（zip 只读文件名列表判类型，不解开任何一项）。
回的原因都是固定的英文词，进日志也没关系；日志里不带名字、不带内容。
"""
import io
import re
import unicodedata
import zipfile

from . import redact

IMAGE_EXTS = ("png", "jpg", "gif", "webp")
TEXT_EXTS = ("txt", "md", "json", "csv", "log")
MAX_IMAGE = 10 * 1024 * 1024
MAX_FILE = 20 * 1024 * 1024
MAX_PIXELS = 50_000_000
MAX_NAME_BYTES = 120
CONFIRM_DEFAULT = ("zip", "docx", "xlsx", "pptx")  # 发回微信前要 /确认：里面看不到
_ALIASES = {"jpeg": "jpg", "jpe": "jpg"}
_WECHAT_WORDS = re.compile(r"微信|wechat|weixin|xwechat|wx_", re.I)
_BAD = re.compile(r"[^\w一-鿿().\-]+")  # 字母、数字、汉字、下划线、括号、点、连字符以外的都换成下划线（包括空格、引号、$、分号）
# 发回微信时整个不发的文件名（宁可多拦）
_NAME_ENDS = (".pem", ".key", ".p12", ".pfx", ".kdbx", ".env")
_NAME_STARTS = ("id_", ".env", ".netrc", ".npmrc", ".pgpass")
_NAME_WORDS = ("secret", "token", "password", "passwd", "credential")


# ---------------------------------------------------------------- 类型

def detect(data):
    """按文件头判真实类型：png jpg gif webp pdf docx xlsx pptx zip text，认不出返回 None。不解压 zip。"""
    if data[:8] == b"\x89PNG\r\n\x1a\n":
        return "png"
    if data[:3] == b"\xff\xd8\xff":
        return "jpg"
    if data[:6] in (b"GIF87a", b"GIF89a"):
        return "gif"
    if data[:4] == b"RIFF" and data[8:12] == b"WEBP":
        return "webp"
    if data[:5] == b"%PDF-":
        return "pdf"
    if data[:4] == b"PK\x03\x04":
        try:
            with zipfile.ZipFile(io.BytesIO(data)) as z:
                names = z.namelist()[:20000]
        except (zipfile.BadZipFile, ValueError, OSError):
            return None
        if "[Content_Types].xml" in names:
            for prefix, kind in (("word/", "docx"), ("xl/", "xlsx"), ("ppt/", "pptx")):
                if any(n.startswith(prefix) for n in names):
                    return kind
        return "zip"
    if b"\x00" not in data and data:
        for enc in ("utf-8", "gb18030"):
            try:
                data.decode(enc)
                return "text"
            except UnicodeError:
                continue
    return None


def allowed_exts(kind):
    return TEXT_EXTS if kind == "text" else (kind,)


def is_image(kind):
    return kind in IMAGE_EXTS


def _split_ext(name):
    stem, dot, ext = name.rpartition(".")
    if not dot or not stem:
        return name, ""
    ext = ext.lower()
    return stem, _ALIASES.get(ext, ext)


def _limit(kind):
    return MAX_IMAGE if is_image(kind) else MAX_FILE


def _text_of(data):
    for enc in ("utf-8", "gb18030"):
        try:
            return data.decode(enc)
        except UnicodeError:
            continue
    return data.decode("utf-8", errors="replace")


# ---------------------------------------------------------------- 文件名（收）

def clean_stem(stem):
    """设计 26 第 5.2 节：规范化、去控制字符和路径分隔符、微信字样换成下划线、非白名单字符换成下划线、去前导点、限长。"""
    stem = unicodedata.normalize("NFC", stem)
    stem = "".join(ch for ch in stem if unicodedata.category(ch)[0] != "C")
    stem = _WECHAT_WORDS.sub("_", stem)
    stem = _BAD.sub("_", stem)
    stem = re.sub(r"_{2,}", "_", stem).strip("._- ")
    return stem or "file"


def _fit(stem, ext):
    """整个名字不超过 120 字节：从主干尾部截（按字符，不切坏汉字）。"""
    room = MAX_NAME_BYTES - len(("." + ext).encode("utf-8"))
    while len(stem.encode("utf-8")) > room and stem:
        stem = stem[:-1]
    return (stem or "file") + "." + ext


def image_name(now, seq, ext):
    """图片没有名字：img-日期-时间-序号.扩展名。now 是 time.struct_time。"""
    return "img-%04d%02d%02d-%02d%02d%02d-%d.%s" % (now.tm_year, now.tm_mon, now.tm_mday, now.tm_hour, now.tm_min, now.tm_sec,
                                                  seq, ext)


# ---------------------------------------------------------------- 收

def check_inbound(original_name, data, now, seq):
    """收到的东西能不能上传。返回
    {"ok": True, "name": 清洗后的名字, "kind": "image"|"file", "ext": 扩展名, "type": detect 的结果}
    或 {"ok": False, "reason": empty | too-big | type | name-ext-mismatch}。
    original_name 是 None 表示图片（没有名字）。"""
    if not data:
        return {"ok": False, "reason": "empty"}
    kind = detect(data)
    if kind is None:
        return {"ok": False, "reason": "type"}
    if kind == "text" and original_name is None:
        return {"ok": False, "reason": "type"}
    if len(data) > _limit(kind):
        return {"ok": False, "reason": "too-big"}
    if original_name is None:
        if not is_image(kind):
            return {"ok": False, "reason": "type"}
        return {"ok": True, "name": image_name(now, seq, kind), "kind": "image", "ext": kind, "type": kind}
    stem, ext = _split_ext(original_name)
    if ext not in allowed_exts(kind):
        return {"ok": False, "reason": "name-ext-mismatch"}
    return {"ok": True, "name": _fit(clean_stem(stem), ext), "kind": "image" if is_image(kind) else "file", "ext": ext, "type": kind}


def prepare_image(data, ext):
    """图片重新编码，去掉 EXIF、定位、颜色配置和文字块；限制像素数防解压炸弹。
    返回 (字节, 有没有改)；认不出或太大返回 None。gif 和动图原样（重编码会丢动画）。jpg 保留原来的量化表，不再有损。"""
    if ext == "gif":
        return data, False
    try:
        from PIL import Image
        with Image.open(io.BytesIO(data)) as im:
            if im.width * im.height > MAX_PIXELS:
                return None
            if getattr(im, "is_animated", False):
                return data, False
            im.load()
            out = io.BytesIO()
            if ext == "jpg":
                im.save(out, "JPEG", quality="keep", subsampling="keep")
            elif ext == "png":
                im.save(out, "PNG")
            elif ext == "webp":
                im.save(out, "WEBP", quality=95, method=4)
            else:
                return None
            return out.getvalue(), True
    except Exception:
        return None


# ---------------------------------------------------------------- 发

def name_blocked(name):
    low = name.lower()
    return (low.endswith(_NAME_ENDS) or low.startswith(_NAME_STARTS) or any(w in low for w in _NAME_WORDS))


def check_outbound(name, data, confirm=CONFIRM_DEFAULT):
    """发回微信前的检查。返回
    {"ok": True, "kind", "ext", "type", "needs_confirm": 是不是要 /确认}
    或 {"ok": False, "reason": empty | too-big | type | name-ext-mismatch | name | secret, "findings": [命中的种类]（只有 secret 有）}。
    名字是黑名单就整个不发；文本类内容命中密钥特征也整个不发（不打码）。"""
    if name_blocked(name):
        return {"ok": False, "reason": "name"}
    if not data:
        return {"ok": False, "reason": "empty"}
    kind = detect(data)
    if kind is None:
        return {"ok": False, "reason": "type"}
    if len(data) > _limit(kind):
        return {"ok": False, "reason": "too-big"}
    _stem, ext = _split_ext(name)
    if ext not in allowed_exts(kind):
        return {"ok": False, "reason": "name-ext-mismatch"}
    if kind == "text":
        hits = redact.findings(_text_of(data))
        if hits:
            return {"ok": False, "reason": "secret", "findings": hits}
    return {"ok": True, "kind": "image" if is_image(kind) else "file", "ext": ext, "type": kind,
            "needs_confirm": kind in confirm}
