"""版式探测：把微信主界面的「骨架」量出来，只留数字，不留内容。

D3 的自动校准要靠这个版本微信的真实版式推算输入框、消息区的位置（设计 24 第四节），而真实截图里有头像、昵称、聊天内容，
不能随便发出来。这里直接在通讯区里把结构量成数字：
- OCR 到的每一行文字只留位置、字数、置信度；只有预先列好的界面词（Search、复制 之类）才留原文；
- 竖直、水平的分隔线位置（相邻两列/两行像素变化最大的地方）；
- 一张 16 像素一格的马赛克图，只用来看大块的明暗分区，认不出任何内容。
全部是纯函数（图片进、数字出），不依赖微信，好测。"""
from .common import squash

# 这些词是微信界面本身的字，不是用户内容，可以留原文。全部按 squash（小写、去空白、全角转半角）后比较
UI_WORDS = {
    "search", "搜索", "copy", "复制", "forward", "转发", "quote", "引用", "delete", "删除", "multi-select", "多选",
    "send", "发送", "chats", "聊天", "contacts", "通讯录", "favorites", "收藏", "moments", "朋友圈", "weixin", "微信",
    "login", "登录", "scantologin", "switchaccount", "切换账号", "transferfilesonly", "仅传输文件",
    "files", "文件", "emoji", "表情", "pin", "置顶", "mute", "消息免打扰", "settings", "设置",
}


def describe_lines(lines, geo, keep_words=UI_WORDS, known_texts=()):
    """OCR 行（屏幕坐标）→ 相对窗口左上角的位置和字数。不在 keep_words 里的文字一律不留。
    known_texts：诊断自己发的样本原文。一块识别出来的文字如果是某条样本的一部分（碎片），说明它就是我们的测试内容，
    可以留原文（用来看 OCR 把样本拆成了哪几块）；别人的聊天内容不会是我们样本的一部分，仍然不留。"""
    known = [squash(k) for k in known_texts]
    out = []
    for l in lines:
        word = squash(l["text"])
        item = {
            "x": l["x0"] - geo["x"], "y": l["y0"] - geo["y"],
            "w": l["x1"] - l["x0"], "h": l["y1"] - l["y0"],
            "chars": len(l["text"].strip()), "score": l["score"],
        }
        if word in keep_words:
            item["word"] = word
        elif word and len(word) >= 2 and any(word in k for k in known):
            item["sampleText"] = l["text"]
        out.append(item)
    return out


def anchors(described):
    """从带 word 的行里取已知界面词的位置：同一个词多次出现就都列出来。"""
    found = {}
    for item in described:
        if "word" in item:
            found.setdefault(item["word"], []).append({"x": item["x"], "y": item["y"], "w": item["w"], "h": item["h"]})
    return found


def edge_peaks(img, axis, count=4, min_gap=24, skip=8):
    """沿 axis（"x" 找竖直分隔线，"y" 找水平分隔线）找相邻像素变化最大的几个位置，返回 [(位置, 强度), …]，强度大的在前。
    全程在 Pillow 里做（整张图的逐像素差，再按行或列求平均），不逐像素写 Python 循环。
    min_gap：两个峰至少隔这么远，免得同一条边出现好几次。skip：不看贴着窗口边缘的几个像素（窗口边框）。"""
    from PIL import Image, ImageChops
    gray = img.convert("L")
    w, h = gray.size
    if axis == "x":
        diff = ImageChops.difference(gray.crop((0, 0, w - 1, h)), gray.crop((1, 0, w, h)))
        profile = list(diff.resize((w - 1, 1), resample=Image.BOX).getdata())  # BOX：整列取平均
        size = w - 1
    elif axis == "y":
        diff = ImageChops.difference(gray.crop((0, 0, w, h - 1)), gray.crop((0, 1, w, h)))
        profile = list(diff.resize((1, h - 1), resample=Image.BOX).getdata())
        size = h - 1
    else:
        raise ValueError(axis)
    order = sorted(range(skip, max(skip, size - skip)), key=lambda i: -profile[i])
    peaks = []
    for i in order:
        if len(peaks) >= count or profile[i] <= 0:
            break
        if all(abs(i - j) >= min_gap for j, _ in peaks):
            peaks.append((i, profile[i]))
    return peaks


def mosaic(img, cell=16):
    """把图缩成 cell 像素一格再放大回来：只剩大块的明暗，认不出文字、头像。"""
    from PIL import Image
    w, h = img.size
    small = img.convert("RGB").resize((max(1, w // cell), max(1, h // cell)), resample=Image.BOX)
    return small.resize((small.size[0] * cell, small.size[1] * cell), resample=Image.NEAREST)


def build(img, geo, lines, contact_seen=None):
    """img：微信窗口的截图；lines：对同一块区域的 OCR 结果（屏幕坐标）。返回只有数字的字典。"""
    described = describe_lines(lines, geo)
    return {
        "window": {"w": geo["w"], "h": geo["h"]},
        "ocrLines": described,
        "anchors": anchors(described),
        "verticalEdges": [{"x": i, "strength": round(s, 1)} for i, s in edge_peaks(img, "x", count=5)],
        "horizontalEdges": [{"y": i, "strength": round(s, 1)} for i, s in edge_peaks(img, "y", count=6)],
        "titleIsContact": contact_seen,
    }
