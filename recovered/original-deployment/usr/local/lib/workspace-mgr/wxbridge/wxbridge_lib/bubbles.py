"""把消息区的 OCR 行切成气泡：靠左是对方，靠右是自己；时间分隔条去掉。纯函数，好测。"""
import re

from .common import similarity, squash

_TIME = re.compile(
    r"^(\d{1,2}:\d{2}(:\d{2})?|(上午|下午|晚上|凌晨|中午)?\d{1,2}:\d{2}|昨天.*|前天.*|星期.*|周[一二三四五六日天].*"
    r"|yesterday.*|(mon|tue|wed|thu|fri|sat|sun)[a-z]*.*|\d{4}[/\-年]\d{1,2}[/\-月]\d{1,2}.*|\d{1,2}[/\-月]\d{1,2}.*)$"
)


def is_time_divider(line, x0, x1):
    width = x1 - x0
    cx = (line["x0"] + line["x1"]) / 2
    centered = abs(cx - (x0 + width / 2)) < 0.12 * width
    return centered and bool(_TIME.match(squash(line["text"])))


SENDER_INDENT = 6   # 像素：发话人名字比气泡里的字至少往左这么多（真机 2026-11-19：名字 379～382，正文 390～392）


def split_senders(found, min_indent=SENDER_INDENT):
    """群聊（设计 27 D6-2）：别人每条消息上方有一行灰色的发话人名字，segment 会把它并成气泡的第一行，
    右键就点在名字上（菜单里没有「复制」）、气泡的字也多了名字。这里把它分出来：
    左边（对方）的气泡，第一行比第二行往左缩进至少 min_indent 像素，第一行就是发话人：
    记进 sender，从 lines、text 里去掉，anchor 改点正文第一行。
    只有一行的左边气泡（名字下面是图片、文件这类没有字的消息）：整行都是名字，sender 是它、text 空、media 由
    with_blocks 补。只在群里用；私聊没有这行名字，不调用。
    分过的（已经有 sender）不再分：再分一次会把正文第一行当成名字。label 记下名字那一行的框（relabel_media 用）。"""
    out = []
    for b in found:
        lines = b.get("lines") or []
        if b.get("side") != "L" or not lines or b.get("sender"):
            out.append(b)
            continue
        if len(lines) >= 2 and lines[1]["x0"] - lines[0]["x0"] >= min_indent:
            body = lines[1:]
        elif len(lines) == 1 and b.get("labelOnly"):
            body = []
        else:
            out.append(b)
            continue
        head = lines[0]
        nb = dict(b, sender=head["text"].strip(), lines=body, label=(head["x0"], head["y0"], head["x1"], head["y1"]))
        nb["text"] = "\n".join(l["text"] for l in body)
        if body:
            first = body[0]
            nb["y0"] = first["y0"]
            nb["x0"] = min(l["x0"] for l in body)
            nb["anchor"] = (first["x0"] + min(40, (first["x1"] - first["x0"]) // 2), (first["y0"] + first["y1"]) // 2)
        out.append(nb)
    return out


def merge_rows(lines):
    """OCR 有时把同一行字从中间拆成两个框。真机（2026-11-16）：T12「T12 全角：，。；“引号”（括号）——破折号」在「——」处被拆开，
    后半截「破折号」成了单独的一个框，切气泡时当成了另一个气泡——发送后「最后一个右侧气泡」只剩 3 个字，和原文的相似度恰好是
    0.136，确认失败；右键复制那一步也因此找不到它。

    竖向重叠超过一半、水平空隙不大的框，合并成一行（从左到右拼）。换行的两行（上下不重叠）、不同的气泡不受影响。
    合并后的置信度按字数加权平均，免得一小块低置信度的碎片把整行拉到阈值以下。"""
    out = []
    for l in sorted(lines, key=lambda l: (l["y0"], l["x0"])):
        prev = out[-1] if out else None
        if prev is not None:
            h = min(prev["y1"] - prev["y0"], l["y1"] - l["y0"]) or 1
            overlap = min(prev["y1"], l["y1"]) - max(prev["y0"], l["y0"])
            gap = l["x0"] - prev["x1"] if l["x0"] >= prev["x0"] else prev["x0"] - l["x1"]
            if overlap >= 0.5 * h and gap <= max(60, 3 * h):
                n1, n2 = max(1, len(prev["text"].strip())), max(1, len(l["text"].strip()))
                # 按左右顺序拼：同一行的两块上边可能差一两个像素，按 y 排序时右边那块会排在前面
                # （2026-11-16 假窗口实测：「好的[微笑]，继续」被表情拆成两块，拼成了「，继续好的」）
                left, right = (prev, l) if l["x0"] >= prev["x0"] else (l, prev)
                prev.update({
                    "text": left["text"] + (" " if gap > 0.4 * h else "") + right["text"],
                    "x0": min(prev["x0"], l["x0"]),
                    "x1": max(prev["x1"], l["x1"]), "y0": min(prev["y0"], l["y0"]), "y1": max(prev["y1"], l["y1"]),
                    "score": round((prev["score"] * n1 + l["score"] * n2) / (n1 + n2), 3),
                })
                continue
        out.append(dict(l))
    return out


def is_green(rgb):
    r, g, b = rgb[:3]
    return g > r + 40 and g > b + 25


def side_by_colour(img, offset=(0, 0), min_ratio=0.15):
    """按气泡底色分左右：自己的气泡是绿的（浅色 #95EC69、深色 #3EB575），对方的是白的或深灰的。
    数这一行框里绿色像素的比例（字和字之间露出来的都是气泡底色），不靠框的边缘取一个点（OCR 的框可能比字宽）。
    为什么不按位置：自己的长气泡折行以后，后面较短的那一行离左边比离右边近，按位置会被当成对方的
    （2026-11-16 假窗口实测，微信桥自己的一条长回复的第二行被当成了「对方发来的消息」）。"""
    ox, oy = offset

    def side(line):
        box = (max(0, line["x0"] - ox), max(0, line["y0"] - oy), min(img.width, line["x1"] - ox), min(img.height, line["y1"] - oy))
        if box[2] - box[0] < 2 or box[3] - box[1] < 2:
            return None
        small = img.crop(box).convert("RGB").resize((min(64, box[2] - box[0]), min(16, box[3] - box[1])))
        px = list(small.getdata())
        return "R" if sum(1 for p in px if is_green(p)) / max(1, len(px)) >= min_ratio else "L"
    return side


def segment(lines, bbox, min_score=0.5, side_of=None):
    """lines：OCR 行（屏幕坐标）；bbox：消息区 (x0,y0,x1,y1)。返回从上到下的气泡列表。
    side_of(line) 给出 "L"/"R"（按颜色，见 side_by_colour）；没给或给不出时按位置：离左边近是对方。"""
    x0, y0, x1, y1 = bbox
    keep = []
    for l in merge_rows(lines):
        if l["score"] < min_score or not l["text"].strip():
            continue
        if is_time_divider(l, x0, x1):
            continue
        side = side_of(l) if side_of else None
        if side is None:
            side = "L" if (l["x0"] - x0) <= (x1 - l["x1"]) else "R"
        keep.append(dict(l, side=side))
    heights = sorted(l["y1"] - l["y0"] for l in keep) or [16]
    line_h = heights[len(heights) // 2]
    bubbles = []
    for l in keep:
        cur = bubbles[-1] if bubbles else None
        if (cur and cur["side"] == l["side"]
                and l["y0"] - cur["y1"] < max(10, 0.9 * line_h)
                and abs(l["x0"] - cur["lines"][0]["x0"]) < max(30, 2 * line_h)):
            cur["lines"].append(l)
            cur["x0"] = min(cur["x0"], l["x0"])
            cur["x1"] = max(cur["x1"], l["x1"])
            cur["y1"] = max(cur["y1"], l["y1"])
        else:
            bubbles.append({"side": l["side"], "lines": [l], "x0": l["x0"], "y0": l["y0"], "x1": l["x1"], "y1": l["y1"]})
    for b in bubbles:
        b["text"] = "\n".join(l["text"] for l in b["lines"])
        first = b["lines"][0]
        # 右键点第一行偏左一点：一定落在气泡里，又不会点到头像
        b["anchor"] = (first["x0"] + min(40, (first["x1"] - first["x0"]) // 2), (first["y0"] + first["y1"]) // 2)
    return bubbles


def best_match(text, candidates):
    """在候选（有 id、text 的字典）里找 OCR 文字最像的那个。返回 (候选, 相似度)。"""
    best, score = None, 0.0
    for c in candidates:
        s = similarity(text, c["text"])
        if s > score:
            best, score = c, s
    return best, score


def align_new(previous, current, same=lambda a, b: a["side"] == b["side"] and similarity(a["text"], b["text"]) >= 0.9):
    """previous、current 都是从上到下的气泡序列。current = previous 的某个后缀 + 新气泡。返回新气泡。
    取最长的 k，使 current 的前 k 个和 previous 的后 k 个一一相同；对不上（k=0）时整屏都算新的，由调用方决定怎么处理。"""
    for k in range(min(len(previous), len(current)), 0, -1):
        if all(same(previous[len(previous) - k + i], current[i]) for i in range(k)):
            return current[k:]
    return list(current)


# ---------- 按像素找气泡的外框（设计 26 第 4.1 节第 1 步：认出图片和文件卡片） ----------
#
# 上面按 OCR 行切气泡，只看得见有字的东西：没有字的照片根本不出现；有字的截图会被切成好几个「文字气泡」，
# 右键复制拿不到原文，就走了「只有 OCR、回 /确认」那条路（2026-11-17 真机：截图里的字被当成主控说的话）。
# 这里按像素把消息区切成一块一块（背景色以外的连成片的区域），每一块就是一个气泡、一张图片或一张文件卡片：
# - 一块里的几个 OCR 气泡合成一个（截图里的字不再拆开）；
# - 一块里没有字、又够大的，补一个「媒体」气泡（只能靠右键复制认出是什么）；
# - 块的边上一圈（气泡里文字外面的留白）不是一种颜色的（照片、截图），标上 media：右键复制拿不到图片时，不把图里的字当成话。
#   用边上一圈而不是整块的主色：真机截图上文字气泡整块的主色只占 0.68～0.78（字多、缩放后有过渡色），和截图（0.56）分不开；
#   边上一圈文字气泡是 0.85～0.98，截图 0.74（2026-11-17 的两张真机截图）。白底的截图边上也是纯色，认不出来，靠右键复制认。
# 头像是贴着左边或右边的小方块，用来定左右；整列、整行的分隔线不算。

MEDIA_MIN = 36          # 像素：没有字的块，宽高都要够这么大才算图片（时间条、小图标不算）
AVATAR_MAX = 64         # 像素：头像最大边长
RING_MIN = 0.8          # 边上一圈里占得最多的那种颜色不到这个比例：照片或截图


def _runs(flags, min_gap):
    """flags 是一串真假；返回连续为真的区间 [(开始, 结束)]，中间不到 min_gap 个假的算连着。"""
    out, start, gap = [], None, 0
    for i, f in enumerate(flags):
        if f:
            if start is None:
                start = i
            gap = 0
            end = i + 1
        elif start is not None:
            gap += 1
            if gap >= min_gap:
                out.append((start, end))
                start, gap = None, 0
    if start is not None:
        out.append((start, end))
    return out


def _dhash(a):
    """一块的差值哈希（16 位十六进制）：同一张图滚动前后一样，用来认「看过没有」。a 是灰度数组。"""
    import numpy as np
    h, w = a.shape
    ys = (np.arange(8) * h // 8).clip(0, h - 1)
    xs = (np.arange(9) * w // 9).clip(0, w - 1)
    small = a[ys][:, xs]
    bits = (small[:, 1:] > small[:, :-1]).flatten()
    return "%016x" % int("".join("1" if b else "0" for b in bits), 2)


def _ring(np, a, inset=2, width=3, corner=10, thr=8):
    """一块边上一圈（避开圆角）里占得最多的颜色的比例；块太小返回 None。a 是这一块的 RGB 数组。"""
    h, w, _ = a.shape
    if h < 2 * corner + 2 or w < 2 * corner + 2:
        return None
    px = np.concatenate([a[inset:inset + width, corner:w - corner].reshape(-1, 3),
                         a[h - inset - width:h - inset, corner:w - corner].reshape(-1, 3),
                         a[corner:h - corner, inset:inset + width].reshape(-1, 3),
                         a[corner:h - corner, w - inset - width:w - inset].reshape(-1, 3)]).astype(np.int32)
    packed = (px[:, 0] << 16) | (px[:, 1] << 8) | px[:, 2]
    v, c = np.unique(packed, return_counts=True)
    m = int(v[c.argmax()])
    mode = np.array([(m >> 16) & 255, (m >> 8) & 255, m & 255])
    return round(float((np.abs(px - mode).max(axis=1) <= thr).mean()), 3)


def find_blocks(img, offset=(0, 0), thr=6, row_gap=4, col_gap=5):
    """消息区截图 → 块：[{x0,y0,x1,y1（屏幕坐标）, side（L/R/None）, avatar（布尔）, ring（边上一圈的主色占比，太小是 None）, hash}]。
    没有 numpy 时返回 []（只靠 OCR 行，和以前一样）。"""
    try:
        from .common import use_pylib
        use_pylib()
        import numpy as np
    except ImportError:
        return []
    a = np.asarray(img.convert("RGB"), dtype=np.int16)
    h, w, _ = a.shape
    if h < 8 or w < 40:
        return []
    left = a[:, :4].astype(np.int32)
    packed = (left[..., 0] << 16) | (left[..., 1] << 8) | left[..., 2]
    # 背景色：最左边几列里最多的颜色（消息区左边是空白；整块里最多的颜色可能是一张大白图）
    vals, counts = np.unique(packed, return_counts=True)
    bgv = int(vals[counts.argmax()])
    bg = np.array([(bgv >> 16) & 255, (bgv >> 8) & 255, bgv & 255], dtype=np.int16)
    mask = np.abs(a - bg).max(axis=2) > thr
    mask[:, mask.mean(axis=0) > 0.9] = False     # 竖的分隔线、滚动条
    mask[mask.mean(axis=1) > 0.9, :] = False     # 横的分隔线
    gray = a.mean(axis=2)
    ox, oy = offset
    blocks = []
    for y0, y1 in _runs(mask.any(axis=1), row_gap):
        sub = mask[y0:y1]
        segs = []
        for x0, x1 in _runs(sub.any(axis=0), col_gap):
            ys = np.where(sub[:, x0:x1].any(axis=1))[0]
            segs.append((x0, y0 + int(ys[0]), x1, y0 + int(ys[-1]) + 1))
        side = None
        for x0, by0, x1, by1 in segs:
            small = (x1 - x0) <= AVATAR_MAX and (by1 - by0) <= AVATAR_MAX and abs((x1 - x0) - (by1 - by0)) <= 8
            if small and x0 <= 0.12 * w:
                side = "L"
            elif small and x1 >= 0.88 * w:
                side = "R"
        for x0, by0, x1, by1 in segs:
            small = (x1 - x0) <= AVATAR_MAX and (by1 - by0) <= AVATAR_MAX and abs((x1 - x0) - (by1 - by0)) <= 8
            avatar = small and (x0 <= 0.12 * w or x1 >= 0.88 * w)
            blocks.append({"x0": x0 + ox, "y0": by0 + oy, "x1": x1 + ox, "y1": by1 + oy, "avatar": avatar,
                           "side": side, "ring": _ring(np, a[by0:by1, x0:x1]), "hash": _dhash(gray[by0:by1, x0:x1])})
    return blocks


def _inside(b, blk, margin=3):
    cx, cy = (b["x0"] + b["x1"]) // 2, (b["y0"] + b["y1"]) // 2
    return blk["x0"] - margin <= cx <= blk["x1"] + margin and blk["y0"] - margin <= cy <= blk["y1"] + margin


def with_blocks(found, blocks):
    """把按 OCR 行切的气泡和按像素找的块对起来：同一块里的合成一个；块的主色不够多的标 media（照片、截图、文件卡片也可能）；
    没有字、够大、又不是头像的块补一个媒体气泡。返回新的从上到下的气泡列表。"""
    if not blocks:
        return found
    used = set()
    out = []
    for blk in blocks:
        if blk["avatar"]:
            continue
        inside = [i for i, b in enumerate(found) if i not in used and _inside(b, blk)]
        media = blk["ring"] is not None and blk["ring"] < RING_MIN
        side = blk["side"] or None
        if inside:
            used.update(inside)
            first = dict(found[inside[0]])
            if len(inside) > 1:
                parts = [found[i] for i in inside]
                first["lines"] = [l for p in parts for l in p.get("lines", [])]
                first["text"] = "\n".join(p["text"] for p in parts)
                first["x0"] = min(p["x0"] for p in parts)
                first["x1"] = max(p["x1"] for p in parts)
                first["y1"] = max(p["y1"] for p in parts)
            if media:
                first["media"] = True
                if side:
                    first["side"] = side  # 图片上的字没有气泡底色，按颜色分左右会认错；按头像
            first["block"] = (blk["x0"], blk["y0"], blk["x1"], blk["y1"])
            out.append(first)
        elif (blk["x1"] - blk["x0"]) >= MEDIA_MIN and (blk["y1"] - blk["y0"]) >= MEDIA_MIN:
            if side is None:
                continue  # 找不到头像：说不清是谁发的，不当成消息
            out.append({"side": side, "lines": [], "text": "[图] " + blk["hash"], "media": True,
                        "x0": blk["x0"], "y0": blk["y0"], "x1": blk["x1"], "y1": blk["y1"],
                        "anchor": ((blk["x0"] + blk["x1"]) // 2, (blk["y0"] + blk["y1"]) // 2),
                        "block": (blk["x0"], blk["y0"], blk["x1"], blk["y1"])})
    out += [b for i, b in enumerate(found) if i not in used]
    out.sort(key=lambda b: (b["y0"], b["x0"]))
    return out


def relabel_media(img, found, offset=(0, 0), thr=6):
    """群里（设计 27 D6-2）：分出发话人名字的气泡，重新判断是不是图片——只看名字下面那一块。

    4.11.22 真机：Arra 在群里两次「@静默 你好」都被当成图片扔了（日志 drop group-media）。左边的头像有名字加气泡上半截
    那么高，find_blocks 按行找块时头像把名字和气泡之间的空隙连上了，名字和气泡并成一块；这一块边上一圈一半是背景色、
    一半是气泡底色（管理员的截图上 0.50），不到 RING_MIN，就被标成了 media。
    这里：块从名字那一行的下面开始，再去掉上面整行都是背景色的，剩下的才是气泡，重新算边上一圈。
    img 是消息区截图，found 里的坐标是屏幕坐标（offset 是截图左上角）。没有 numpy 时原样返回。"""
    if not any(b.get("label") and b.get("block") for b in found):
        return found
    try:
        from .common import use_pylib
        use_pylib()
        import numpy as np
    except ImportError:
        return found
    a = np.asarray(img.convert("RGB"), dtype=np.int16)
    left = a[:, :4].astype(np.int32)
    packed = (left[..., 0] << 16) | (left[..., 1] << 8) | left[..., 2]
    vals, counts = np.unique(packed, return_counts=True)
    bgv = int(vals[counts.argmax()])
    bg = np.array([(bgv >> 16) & 255, (bgv >> 8) & 255, bgv & 255], dtype=np.int16)
    ox, oy = offset
    out = []
    for b in found:
        if not (b.get("label") and b.get("block")):
            out.append(b)
            continue
        bx0, by0, bx1, by1 = b["block"]
        x0, x1 = max(0, bx0 - ox), min(a.shape[1], bx1 - ox)
        top, bottom = max(by0, b["label"][3] + 1) - oy, min(a.shape[0], by1 - oy)
        if x1 - x0 < 2 or bottom - top < 2:
            out.append(b)
            continue
        part = a[max(0, top):bottom, x0:x1]
        rows = np.where((np.abs(part - bg).max(axis=2) > thr).any(axis=1))[0]
        if not len(rows):
            out.append(b)
            continue
        part = part[rows[0]:rows[-1] + 1]
        ring = _ring(np, part)
        nb = dict(b, block=(bx0, max(0, top) + int(rows[0]) + oy, bx1, max(0, top) + int(rows[-1]) + 1 + oy))
        if ring is not None and ring >= RING_MIN:
            nb.pop("media", None)
        elif ring is not None:
            nb["media"] = True
        out.append(nb)
    return out
