"""对话层的动作：确认/切到主控对话、发一条并确认、对一个气泡右键复制。"""
import time
from urllib.parse import quote, unquote, urlparse

from . import bubbles, ocr, x11
from .common import Fail, _label, best_name, group_title_matches, run, say, squash, title_matches

COPY_WORDS = ("复制", "copy")


def title_text(lay):
    """对话标题。标题框左右各 260 像素，左边会盖到会话列表上面的搜索框（D0 真机认出过「主控 QSearch ?」）：
    整段都在会话列表和聊天区分界线左边的（搜索框、加号）不要。按「结束在哪」判断，不按「从哪开始」：
    校准时指的消息区左上角可能比标题的字还靠右一点。几段之间用换行隔开，common.title_matches 一段一段比
    （4.11.7 用空格接起来、整个比，标题右边图标认成的「?」让谁都对不上，微信桥什么也不处理）。"""
    box = lay.title_bbox()
    lines, _ = ocr.read(x11.grab(box), offset=box[:2])
    divider = lay.abs("msg_tl")[0] - 8
    keep = [l for l in sorted(lines, key=lambda l: l["x0"]) if l.get("x1", l["x0"]) > divider]
    return "\n".join(l["text"] for l in keep)


def ensure_chat(lay, contact, names=None, is_target=None):
    """标题是这个号就算对；不是就用搜索切过去，再看一次。names：所有认的号（几个号时用 best_name 认，
    免得「主控」被当成也在「主控2」的对话上）。is_target(标题)：换一种认法（群的标题带人数，用 group_title_matches）。"""
    names = list(names or [contact])
    right = is_target or (lambda title: best_name(names, title) == contact)
    if right(title_text(lay)):
        return
    say("当前不是「%s」的对话，用搜索切过去" % contact)
    x11.click(*lay.abs("search"))
    time.sleep(0.4)
    x11.key("ctrl+a")
    x11.clip_set(contact)
    x11.key("ctrl+v")
    time.sleep(1.5)
    x11.key("Return")
    time.sleep(1.5)
    got = title_text(lay)
    if not right(got):
        x11.key("Escape")
        raise Fail("切不到「%s」的对话（标题识别为「%s」）。请在微信里手动点开这个对话后重试" % (contact, got))


def msg_snapshot(lay):
    return x11.tiny(x11.grab(lay.msg_bbox()))


def wait_change(lay, before, timeout=5.0):
    """等消息区变化并稳定下来。返回是否变化。"""
    end = time.time() + timeout
    while time.time() < end:
        time.sleep(0.3)
        now = msg_snapshot(lay)
        if x11.differs(before, now):
            time.sleep(0.5)  # 等动画、滚动结束
            return True
    return False


def read_bubbles(lay, group=False):
    """气泡：按 OCR 行切，再按像素找的块合并、补上没有字的图片（bubbles.with_blocks）。
    group：群（设计 27 D6-2）：再分出每条上方的发话人名字（split_senders），按名字下面那一块重新判断是不是图片
    （relabel_media：名字和气泡被头像连成一块，不然每条文字都被当成图片）。"""
    box = lay.msg_bbox()
    img = x11.grab(box)
    lines, secs = ocr.read(img, offset=box[:2])
    return group_view(lines, img, box) if group else plain_view(lines, img, box), secs


def plain_view(lines, img, box):
    found = bubbles.segment(lines, box, side_of=bubbles.side_by_colour(img, box[:2]))
    return bubbles.with_blocks(found, bubbles.find_blocks(img, box[:2]))


def group_view(lines, img, box):
    """群里的气泡（纯函数：OCR 行 + 截图 → 气泡），测试用真机的 OCR 行和照截图量的像素直接测。"""
    found = bubbles.split_senders(plain_view(lines, img, box))
    return bubbles.relabel_media(img, found, box[:2])


def send_text(lay, text):
    """粘贴发送一条，返回 (是否看到新的右侧气泡, 最后一个右侧气泡的 OCR 文字)。"""
    before = msg_snapshot(lay)
    x11.click(*lay.abs("input"))
    x11.key("ctrl+a")
    x11.key("BackSpace")
    x11.clip_set(text)
    x11.key("ctrl+v")
    time.sleep(0.4)
    x11.key("Return")
    changed = wait_change(lay, before)
    found, _ = read_bubbles(lay)
    rights = [b for b in found if b["side"] == "R"]
    return changed, (rights[-1]["text"] if rights else "")


def file_uri(path):
    return "file://" + quote(path)


def clip_put(target, data):
    """剪贴板里放一种格式的字节（D4-0 真机：图片放 image/png、文件放 text/uri-list，Ctrl+V 进输入框，6 个都发出去了）。"""
    code, _ = run(["xclip", "-selection", "clipboard", "-t", target, "-i"], data=data, timeout=10, capture=False)
    if code != 0:
        raise Fail("写剪贴板失败（xclip，%s）" % target)


def png_bytes(path):
    """图片转成 PNG 再放剪贴板（剪贴板的格式写的是 image/png，jpg、webp 的字节放进去微信不一定认）。转不了返回 None。"""
    try:
        from PIL import Image
        import io
        with Image.open(path) as im:
            im.load()
            out = io.BytesIO()
            (im if im.mode in ("RGB", "RGBA", "L", "LA", "P") else im.convert("RGBA")).save(out, "PNG")
            return out.getvalue()
    except Exception:  # noqa: BLE001
        return None


def put_media(path, media):
    """按图片或文件放进剪贴板。放不进去抛 Fail。"""
    if media == "image":
        data = png_bytes(path)
        if data is not None:
            clip_put("image/png", data)
            return
    clip_put("text/uri-list", (file_uri(path) + "\r\n").encode("ascii"))


def input_bbox(lay):
    """输入区：消息区下沿到窗口下沿。粘贴上去的缩略图、文件卡片都出现在这里（D4-0）。"""
    x0, _ = lay.abs("msg_tl")
    x1, y1 = lay.abs("msg_br")
    return (x0, y1 + 4, x1, lay.geo["y"] + lay.geo["h"])


def find_copy_item(lines):
    for l in lines:
        word = squash(l["text"])
        if word in COPY_WORDS:
            return l
    return None


def _click_copy(bubble):
    """右键气泡 → 在弹出的菜单里用 OCR 找「复制/Copy」→ 点它。找不到返回 False（菜单已关掉）。"""
    x11.clip_set("")
    ax, ay = bubble["anchor"]
    x11.click(ax, ay, button=3)
    time.sleep(0.6)
    sw, sh = x11.screen_size()
    box = (max(0, ax - 260), max(0, ay - 260), min(sw, ax + 300), min(sh, ay + 420))
    lines, _ = ocr.read(x11.grab(box), offset=box[:2])
    item = find_copy_item(lines)
    if not item:
        x11.key("Escape")
        return False
    x11.click((item["x0"] + item["x1"]) // 2, (item["y0"] + item["y1"]) // 2)
    time.sleep(0.6)
    return True


IMAGE_TARGETS = ("image/png", "image/jpeg", "image/bmp")
FILE_TARGETS = ("text/uri-list", "x-special/gnome-copied-files")
MAX_CLIP = 30 * 1024 * 1024


def classify_clipboard(targets, read):
    """复制以后剪贴板里有什么（D4-0 真机）：图片有 image/png（也带着 text/uri-list，所以先看图片）；
    文件只有 text/uri-list 和 x-special/gnome-copied-files；文字两样都没有。read(格式) 读出字节，读不到是 None。
    返回 {"kind": "image", "data"} / {"kind": "file", "path"} / {"kind": "text"}（文字由调用方另外读）/ None。"""
    for t in IMAGE_TARGETS:
        if t in targets:
            data = read(t)
            return {"kind": "image", "data": data} if data else None
    for t in FILE_TARGETS:
        if t in targets:
            data = read(t)
            for line in (data or b"").decode("utf-8", errors="replace").replace("\r", "\n").split("\n"):
                line = line.strip()
                if line.startswith("file://"):
                    return {"kind": "file", "path": unquote(urlparse(line).path)}
            # 没有本地文件地址（比如一条网址被当成了 uri-list）：当文字
    return {"kind": "text"}


def clip_targets():
    code, out = run(["xclip", "-selection", "clipboard", "-t", "TARGETS", "-o"], timeout=3)
    return [t.strip() for t in out.decode(errors="replace").split("\n") if t.strip()] if code == 0 else []


def clip_bytes(target):
    code, out = run(["xclip", "-selection", "clipboard", "-t", target, "-o"], timeout=15)
    return out[:MAX_CLIP + 1] if code == 0 and len(out) <= MAX_CLIP else None


def copy_any(lay, bubble):
    """右键复制一个气泡，按剪贴板里的格式分：文字返回字符串；图片、文件返回 classify_clipboard 的字典；失败返回 None。"""
    if not _click_copy(bubble):
        return None
    got = classify_clipboard(clip_targets(), clip_bytes)
    if got is None:
        return None
    if got["kind"] != "text":
        return got
    text = x11.clip_get()
    return text or None


def copy_bubble(lay, bubble):
    """右键气泡 → 在弹出的菜单里用 OCR 找「复制/Copy」→ 点它 → 读剪贴板。失败返回 None。"""
    x11.clip_set("")
    ax, ay = bubble["anchor"]
    x11.click(ax, ay, button=3)
    time.sleep(0.6)
    sw, sh = x11.screen_size()
    box = (max(0, ax - 260), max(0, ay - 260), min(sw, ax + 300), min(sh, ay + 420))
    lines, _ = ocr.read(x11.grab(box), offset=box[:2])
    item = find_copy_item(lines)
    if not item:
        x11.key("Escape")
        return None
    x11.click((item["x0"] + item["x1"]) // 2, (item["y0"] + item["y1"]) // 2)
    time.sleep(0.4)
    # 点了菜单项菜单就关了，不再按 Escape（在对话里按 Escape 的效果因版本而异）
    text = x11.clip_get()
    return text or None


# ---------- 会话列表里的未读（设计 24 D5：几个号时发现别的号来了消息） ----------

def is_badge_red(rgb):
    """微信未读角标的红（#FA5151 一类）。"""
    r, g, b = rgb[:3]
    return r > 200 and g < 130 and b < 130


def unread_names(lines, img, box, names, min_red=12):
    """会话列表的 OCR 行和截图 → names 里哪些有未读：这一行认出来是这个号（best_name，免得「主控」认成「主控2」），
    而且它左边（头像那一块，从行上方一点到下方一行高）有红色的角标。按从上到下的顺序，不重复。"""
    ox, oy = box[:2]
    out = []
    for l in sorted(lines, key=lambda l: l["y0"]):
        name = best_name(names, l["text"])
        if name is None or name in out:
            continue
        x1 = max(0, l["x0"] - ox - 2)
        h = l["y1"] - l["y0"]
        y0, y1 = max(0, l["y0"] - oy - h), min(img.height, l["y1"] - oy + 2 * h)
        if x1 < 8 or y1 <= y0:
            continue
        px = img.crop((0, y0, x1, y1)).convert("RGB").getdata()
        if sum(1 for p in px if is_badge_red(p)) >= min_red:
            out.append(name)
    return out


# ---------- 群（设计 27 D6-2）：切过去、被 @ 的提示 ----------
#
# 切到群**不能用搜索框**：真机 2026-11-19，对群名按回车打开的是「搜一搜」网页窗口，不是群（搜索结果第一条不一定是群）。
# 只在左边的会话列表里找到群名那一行、点它，再用标题（带人数）核对。群不在列表第一屏就切不过去：把群置顶。

LIST_ROWS_TRY = 3     # 列表里像这个群的行，最多点这么多个（同名的私聊、别的群）
MENTION_WORDS = ("有人@我", "youwerementioned", "mentioned")   # 会话列表里群被 @ 时那一行写的（中文界面、英文界面），squash 过


def list_rows(lines, name):
    """会话列表的 OCR 行里，名字那一行是 name 的（列表里群名后面一般不带人数，带了也认）。从上到下。"""
    hits = [l for l in lines if title_matches(name, l["text"]) or group_title_matches(name, _label(l["text"])) is not None]
    return sorted(hits, key=lambda l: l["y0"])


def open_from_list(lay, name, is_target, box, settle=1.0, lines=None):
    """在会话列表里点开 name 这一行，标题 is_target(标题) 对上才算。对不上就试下一行；都不行抛 Fail（不碰搜索框）。
    lines：刚才认过的会话列表（看「[有人@我]」时认的），给了就不再认一遍字。"""
    if lines is None:
        img = x11.grab(box)
        lines, _ = ocr.read(img, offset=box[:2])
    rows = list_rows(lines, name)[:LIST_ROWS_TRY]
    for row in rows:
        x11.click((row["x0"] + row["x1"]) // 2, (row["y0"] + row["y1"]) // 2)
        time.sleep(settle)
        if is_target(title_text(lay)):
            return
    raise Fail("会话列表里%s「%s」（切群不用搜索框：请在小号的微信里把这个群置顶）" % ("点开的都不是" if rows else "找不到", name))


def mentioned_names(lines, names):
    """会话列表的 OCR 行 → names（群名）里哪些那一行写着「[有人@我]」/「[You were mentioned]」。
    群名那一行和它下面一行（最后一条消息的预览，提示就写在这里）都看；不看红角标：群里谁说话都有角标，只有 @小号 才要切过去。"""
    out = []
    for name in names:
        for row in list_rows(lines, name):
            h = max(1, row["y1"] - row["y0"])
            near = [l for l in lines if row["y0"] - 2 <= l["y0"] <= row["y1"] + 2 * h]
            text = squash("".join(l["text"] for l in near))
            if any(w in text for w in MENTION_WORDS):
                out.append(name)
                break
    return out
