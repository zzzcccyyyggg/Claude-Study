"""D6-0 群聊探测（设计 27 第八节）：在真微信的一个测试群里摸清群聊界面的几件事，只留结论和数字。

要一个测试群：小号、你自己的大号、再一个你自己的号（群里只有你自己的号，探测期间微信桥要暂停）。
四步，每一步先说要你在手机上做什么，做好按回车：
  group_read  标题后面有没有人数；气泡上方的发话人小字能不能认出来、认得准不准、会不会和气泡的字连在一起；
              同名冒充时画面上是什么样（一个人把群昵称改成和另一个人一样）；好友备注和群昵称哪个显示。
  group_at    有人 @小号 时，气泡的 OCR 字是什么样、右键复制拿到的原文里 @ 后面是什么空白（码点）；
              小号停在别的对话时，会话列表里这个群那一行出现了哪些词（「[有人@我]」之类）、有没有红角标。
  group_card  点发话人头像弹出的资料卡：有没有「微信号」、认字准不准（设计 27 第三节 B 方式要用）。
  group_send  小号往群里发一句带 @名字 的话：粘贴出来的是真 @ 还是普通文字。
聊天内容不留：结果里只有词在不在、数字、码点；群名、成员名、微信号都记成「成员1」这样的序号。
截图和 OCR 原文只存在本机的 ~/.wxbridge/diag/（0700）。
"""
import json
import os
import re
import statistics
import time
import unicodedata

from . import bubbles, chat, layout, ocr, x11
from .common import Fail, config, group_title_matches, out_path, save_json, split_group_title, title_matches

# 会话列表里这个群那一行可能出现的词：只记在不在，不记别的字（旁边是聊天内容）
LIST_WORDS = {"有人@我": ("有人@我", "有人@", "@我", "youwerementioned", "mentioned"), "草稿": ("草稿", "draft"),
              "条": ("条新消息", "条消息", "newmessage"), "免打扰": ("免打扰", "muted", "donotdisturb"), "[": ("[",)}
CARD_WORDS = {"微信号": ("微信号", "微信", "wechat", "id"), "昵称": ("昵称", "name"), "地区": ("地区", "region"),
              "备注": ("备注", "remark"), "发消息": ("发消息", "message"), "朋友圈": ("朋友圈", "moments")}
ROW_NAMES = "成员%d"


# ---------- 纯函数 ----------

def split_names(text):
    """「张三，李四、王五」→ ["张三", "李四", "王五"]。"""
    return [p.strip() for p in re.split(r"[,，、;；\n]", text or "") if p.strip()]


def _height(line):
    return line["y1"] - line["y0"]


def label_stats(lines, names):
    """OCR 的每一行（x0、y0、x1、y1、text）里，哪些是这几个名字（气泡上方的发话人小字）。每个名字：
    hits 出现几次；heightRatio 它那一行的字高比其他行的中位数（发话人小字应该更小，小于 1）；
    xOffset 离消息区左边多少像素（小字和气泡左边对齐）；exact 有几次和名字逐字一样（OCR 准不准）。
    行比名字多出别的字（发话人小字和气泡的字被连成一行）算 merged。纯函数。"""
    heights = [_height(l) for l in lines if _height(l) > 0]
    median = statistics.median(heights) if heights else 0
    left = min([l["x0"] for l in lines] or [0])
    out = {}
    for i, name in enumerate(names, 1):
        hits = [l for l in lines if title_matches(name, l["text"])]
        merged = [l for l in lines if name and name.lower() in l["text"].lower() and l not in hits]
        out[ROW_NAMES % i] = {
            "hits": len(hits),
            "exact": sum(1 for l in hits if l["text"].strip() == name),
            "heightRatio": round(statistics.mean(_height(l) for l in hits) / median, 2) if hits and median else None,
            "xOffset": int(statistics.mean(l["x0"] - left for l in hits)) if hits else None,
            "merged": len(merged),
        }
    return out


def at_form(copied, self_name):
    """右键复制的原文里，@小号名 后面跟的那个空白的码点（微信会插 U+2005 这类特殊空格）。
    返回 {"found": 有没有 @名字, "separator": [码点…]（名字后面连着的空白字符）, "attached": @ 是否紧贴名字}。只有码点，没有别的字。"""
    text = copied or ""
    if not self_name:
        return {"found": False, "separator": [], "attached": False}
    i = text.lower().find("@" + self_name.lower())
    if i < 0:
        j = text.lower().find(self_name.lower())
        return {"found": False, "separator": [], "attached": False} if j < 0 else {
            "found": False, "separator": [], "attached": False, "nameWithoutAt": True}
    rest = text[i + 1 + len(self_name):]
    sep = []
    for ch in rest:
        if ch.isspace():
            sep.append(ord(ch))
        else:
            break
    return {"found": True, "separator": sep, "attached": True}


def at_shape(text, limit=16):
    """复制到的原文里第一个 @ 后面 limit 个字符的「形状」，不带字：字母和汉字是 L，数字 N，空白是 S:码点，标点和别的是 P:码点。
    例：@静默 帮我 → ["L", "L", "S:32", "L", "L"]。看 @ 后面的空白是普通空格还是 U+2005 一类，也看名字和话怎么隔开。没有 @ 返回 None。"""
    text = text or ""
    i = text.find("@")
    if i < 0:
        return None
    out = []
    for ch in text[i + 1:i + 1 + limit]:
        cat = unicodedata.category(ch)[0]
        out.append("S:%d" % ord(ch) if ch.isspace() else "N" if cat == "N" else "L" if cat == "L" else "P:%d" % ord(ch))
    return out


def row_words(texts):
    """会话列表里这个群那几行文字里有哪些词（只返回词的名字）。"""
    joined = "\n".join(texts).replace(" ", "").lower()
    return [word for word, variants in LIST_WORDS.items() if any(v.replace(" ", "").lower() in joined for v in variants)]


def card_words(texts):
    joined = "\n".join(texts).replace(" ", "").lower()
    return [word for word, variants in CARD_WORDS.items() if any(v.lower() in joined for v in variants)]


def wxid_accuracy(known, texts):
    """资料卡上认出来的字里，有没有你给的微信号（逐字一样 / 只差一个字符 / 没有）。"""
    want = re.sub(r"\s", "", known or "").lower()
    if not want:
        return None
    best = 0
    for t in texts:
        got = re.sub(r"\s", "", t).lower()
        for m in re.finditer(r"[a-z0-9_\-]{4,}", got):
            cand = m.group(0)
            if cand == want:
                return "exact"
            if len(cand) == len(want):
                best = max(best, sum(1 for a, b in zip(cand, want) if a == b))
    return "one-off" if best >= len(want) - 1 and best else "none"


def _mark(ok):
    return "✓" if ok else "✗"


def read_verdict(result, names):
    """group_read 的结果说成人话（只打在本机终端上，可以带名字；存盘的结果里仍然只有序号）。"""
    out = ["结果："]
    if result.get("titleHasCount"):
        out.append("  ✓ 认出这是群（群里 %s 人）" % result.get("memberCount"))
    else:
        out.append("  ✗ 没认出这是群：标题里没看到人数。请把 ~/.wxbridge/diag/group-title.png 发给开发")
    for i, name in enumerate(names, 1):
        v = (result.get("labels") or {}).get(ROW_NAMES % i) or {}
        hits, exact, merged = v.get("hits", 0), v.get("exact", 0), v.get("merged", 0)
        if not hits:
            out.append("  ✗ 没认出「%s」说的话：画面上没找到他的名字%s" % (name, "（名字和消息内容粘在一起了）" if merged else "（他可能没在画面上说话）"))
        elif exact == hits and not merged:
            out.append("  ✓ 认出「%s」说的话：%d 条全对" % (name, hits))
        else:
            out.append("  ✗ 「%s」说的话认得不准：%d 条里 %d 条名字一字不差%s" % (name, hits, exact, "，还有名字和内容粘在一起的" if merged else ""))
    if "duplicateName" in result:
        out.append("  · 冒充测试：改名以后画面上「同一个名字」出现了 %d 次" % result["duplicateName"]["hits"])
    return "\n".join(out)


def at_verdict(result, self_name):
    """group_at 的结果说成人话。"""
    form = result.get("copyForm") or {}
    out = ["结果：",
           "  %s 看到了别人 @%s 的那条消息" % (_mark(result.get("foundBubble")), self_name)]
    if result.get("foundBubble"):
        out.append("  %s 复制那条消息%s" % (_mark(result.get("copied")), "成功" if result.get("copied") else "没成功"))
        if result.get("copied"):
            out.append("  %s 复制出来的内容里%s「@%s」" % (_mark(form.get("found")), "有" if form.get("found") else "没找到", self_name))
    row = result.get("listRowFound")
    out.append("  %s 微信左边列表里找到了这个群" % _mark(row))
    if row:
        out.append("  %s 这个群那一行显示了「有人 @ 你」的提示" % _mark("有人@我" in (result.get("listWords") or [])))
        out.append("  %s 这个群那一行有红点" % _mark((result.get("redBadgePixels") or 0) >= 12))
    return "\n".join(out)


# ---------- 步骤（要真微信，只在测试机上跑）----------

def anchor_of(line):
    """右键点哪里：这一行偏左一点（和 bubbles.segment 的 anchor 一样的算法）。"""
    return (line["x0"] + min(40, (line["x1"] - line["x0"]) // 2), (line["y0"] + line["y1"]) // 2)


def copy_with_retry(lay, bubble):
    """右键复制。先点第一行（私聊里一直这么点）；没拿到、而且这个气泡不止一行，再点最后一行。
    真机 2026-11-19：群里右键复制没拿到。怀疑气泡上方的发话人名字（「王迪」）被并进了这个气泡、成了第一行，
    右键点在名字上，菜单里没有「复制」。返回 (原文或 None, "first" / "last" / None)。"""
    copied = chat.copy_bubble(lay, bubble)
    if copied is not None:
        return copied, "first"
    lines = bubble.get("lines") or []
    if len(lines) > 1:
        copied = chat.copy_bubble(lay, dict(bubble, anchor=anchor_of(lines[-1])))
        if copied is not None:
            return copied, "last"
    return None, None


def _private_chat():
    """切走时去的私聊：取管理页面名单里的第一个号（真机 2026-11-19：诊断自己的默认主控名「主控」在这台机器上不存在，
    小号里主控叫「Arra」，切不过去）。读不到名单才用诊断自己的设置。"""
    try:
        from . import run as runmod
        with open(os.path.join(runmod.control_dir(), "contacts.json"), encoding="utf-8") as handle:
            name = json.load(handle)["contacts"][0]["name"]
        if isinstance(name, str) and name.strip():
            return name.strip()
    except Exception:  # noqa: BLE001  名单读不到不能让探测停下
        pass
    return config()["contact"]


def _group(lay, ui):
    """确认停在测试群上。**不用搜索框切群**（真机 2026-11-19：对群名按回车打开的是「搜一搜」网页，不是群）：
    标题对不上就请人在会话列表里点开它。标题原图存下来（含群名，只在本机）。返回 (群名, 标题有没有认成这个群)。"""
    name = ui.ask("群名叫什么？（不要带后面括号里的人数，例如：支付宝到账500万元）：")
    if not name:
        raise Fail("没有填群名")
    is_target = lambda t: group_title_matches(name, t) is not None  # noqa: E731
    if not is_target(chat.title_text(lay)):
        ui.show("脚本没认出现在打开的是这个群。请在微信左边的列表里点一下这个群，然后回车。")
        ui.ask("点好了就按回车：")
    title = chat.title_text(lay)
    try:
        box = lay.title_bbox()
        x11.grab(box).save(out_path("group-title.png"))
    except Exception:  # noqa: BLE001
        pass
    right = is_target(title)
    if not right:
        ui.show("注意：脚本还是没认出这是群（它看到的标题是「%s」）。先接着做，做完请把 ~/.wxbridge/diag/group-title.png 发给开发。" % title.replace("\n", " / "))
    return name, right


def _lines(lay):
    box = lay.msg_bbox()
    img = x11.grab(box)
    lines, secs = ocr.read(img, offset=box[:2])
    return img, lines, secs


def _list_lines(lay):
    x1, _ = lay.abs("msg_tl")
    g = lay.geo
    box = (g["x"] + 56, g["y"] + 72, x1 - 4, g["y"] + g["h"] - 4)
    img = x11.grab(box)
    lines, _ = ocr.read(img, offset=box[:2])
    return box, img, lines


def step_group_read(ui, args):
    lay = layout.prepare()
    ui.show("准备：让群里两个人各发几句话，测试机的微信里要能看到这些消息。")
    name, title_ok = _group(lay, ui)
    names = split_names(ui.ask("刚才说话的人，在群里显示的名字是什么？（几个人用逗号隔开，不要写小号自己，例如：Arra,云端之灵-小梁）："))
    title = chat.title_text(lay)
    parsed = split_group_title(title)
    img, lines, secs = _lines(lay)
    img.save(out_path("group-msg.png"))
    save_json("group-lines.json", {"lines": lines, "title": title, "group": name, "names": names})
    found, _ = chat.read_bubbles(lay)
    census = label_stats(lines, names)
    for row in census.values():
        row["bubbleStartsWithIt"] = False
    for i, n in enumerate(names, 1):
        census[ROW_NAMES % i]["bubbleStartsWithIt"] = any(b["text"].strip().lower().startswith(n.lower()) for b in found)
    result = {"titleHasCount": parsed is not None, "titleOk": title_ok, "memberCount": parsed[1] if parsed else None,
              "titleMatchesGroup": group_title_matches(name, title) is not None, "ocrLines": len(lines),
              "bubbles": len(found), "ocrSeconds": round(secs, 2), "labels": census}
    dup = ui.ask("【不想做就直接回车】测试有人冒充：让一个人把自己的群昵称改成和另一个人一样，改好后在这里输入这个名字：")
    if dup:
        _, lines2, _ = _lines(lay)
        result["duplicateName"] = {"hits": len([l for l in lines2 if title_matches(dup, l["text"])]),
                                   "before": sum(r["hits"] for k, r in census.items() if names[int(k[2:]) - 1].lower() == dup.lower())}
    remark = ui.ask("【不想做就直接回车】小号给群里某个好友设过备注的话，群里显示的是备注还是群昵称？输入 备注 / 群昵称 / 不确定：")
    if remark in ("备注", "群昵称", "不确定"):
        result["remarkOrGroupNick"] = remark
    result["t"] = time.time()
    save_json("group_read.json", result)
    msg = read_verdict(result, names)
    ui.show(msg)
    if len(found) < 3 or len(lines) < 6:
        ui.show("注意：画面上的消息太少（只看到 %d 条），结果不一定准。请让群里两个人多发几句，再重新运行这一步。" % len(found))
    return msg


def step_group_at(ui, args):
    lay = layout.prepare()
    name, _ = _group(lay, ui)
    self_name = ui.ask("小号在群里叫什么？（别人 @ 它时显示的名字，例如：静默）：")
    ui.show("请让群里另一个人发一条：@%s 你好" % self_name)
    ui.ask("发好了就按回车：")
    found, _ = chat.read_bubbles(lay)
    found = bubbles.split_senders(found)   # 群里名字被并成了气泡第一行，右键会点在名字上（真机 2026-11-19）
    at = [b for b in found if "@" in b["text"] and self_name.lower().replace(" ", "") in b["text"].lower().replace(" ", "")]
    result = {"foundBubble": bool(at)}
    if at:
        b = at[-1]
        copied, how = copy_with_retry(lay, b)
        form = at_form(copied, self_name)
        result.update({"ocrStartsWithAt": b["text"].strip().startswith("@"), "copied": copied is not None, "copyForm": form,
                       "copyAnchor": how, "bubbleLines": len(b.get("lines") or []),
                       "copyShape": at_shape(copied) if isinstance(copied, str) else None,
                       "ocrHasSeparator": bool(re.search(r"@\s*" + re.escape(self_name) + r"\s+\S", b["text"], re.I))})
    # 前半段（@ 原文）先存下来：后面切对话、读会话列表出了岔子，这一半不能白做
    result["t"] = time.time()
    save_json("group_at.json", result)
    ui.show("下一步：脚本要把小号切到别的聊天，看群被 @ 时左边列表里有没有提示。")
    try:
        chat.ensure_chat(lay, _private_chat())
    except Fail:
        result["switchedBy"] = "manual"
        ui.show("脚本切不过去。请在微信左边列表里手动点开任意一个别的聊天（不要点这个群）。")
        ui.ask("点好了就按回车：")
    ui.show("请让群里另一个人再发一条：@%s 再试一次" % self_name)
    ui.ask("发好了就按回车：")
    time.sleep(1.5)
    box, img, lines = _list_lines(lay)
    row = [l for l in lines if title_matches(name, l["text"])]
    near = []
    if row:
        top, bottom = row[0]["y0"] - _height(row[0]), row[0]["y1"] + 3 * _height(row[0])
        near = [l["text"] for l in lines if top <= l["y0"] <= bottom]
        px = img.crop((0, max(0, row[0]["y0"] - box[1] - _height(row[0])), max(1, row[0]["x0"] - box[0] - 2),
                       row[0]["y1"] - box[1] + 2 * _height(row[0]))).convert("RGB").getdata()
        result["redBadgePixels"] = sum(1 for p in px if chat.is_badge_red(p))
    img.save(out_path("group-list.png"))
    save_json("group-list-lines.json", {"lines": lines})
    result.update({"listRowFound": bool(row), "listWords": row_words(near)})
    muted = ui.ask("这个群开了「消息免打扰」吗？输入 是 或 否：")
    if muted in ("是", "否"):
        result["muted"] = muted
    result["t"] = time.time()
    save_json("group_at.json", result)
    msg = at_verdict(result, self_name)
    ui.show(msg)
    return msg


def step_group_card(ui, args):
    lay = layout.prepare()
    _group(lay, ui)
    known = ui.ask("【不想填就直接回车】要看的那个人的微信号是什么？（用来核对脚本认得准不准）：")
    ui.show("请让这个人在群里发一句话。脚本会点他的头像看资料，再自己关掉。")
    ui.ask("发好了就按回车：")
    found, _ = chat.read_bubbles(lay)
    lefts = [b for b in found if b["side"] == "L"]
    if not lefts:
        raise Fail("画面上没看到别人发的消息")
    b = lefts[-1]
    mx0, _, _, _ = lay.msg_bbox()
    x, y = max(mx0 + 8, b["x0"] - 28), b["y0"] + 14
    x11.click(x, y)
    time.sleep(1.2)
    g = lay.geo
    box = (g["x"], g["y"], g["x"] + g["w"], g["y"] + g["h"])
    img = x11.grab(box)
    lines, secs = ocr.read(img, offset=box[:2])
    img.save(out_path("group-card.png"))
    texts = [l["text"] for l in lines]
    save_json("group-card-lines.json", {"lines": lines})
    x11.key("Escape")
    time.sleep(0.6)
    result = {"words": card_words(texts), "wxidReadable": wxid_accuracy(known, texts), "ocrSeconds": round(secs, 2), "t": time.time()}
    save_json("group_card.json", result)
    wx = {"exact": "✓ 微信号认得一字不差", "one-off": "✗ 微信号认错了一个字", "none": "✗ 没认出微信号"}.get(result["wxidReadable"], "· 没填微信号，没核对")
    msg = "结果：\n  %s 点开了资料卡，上面%s「微信号」\n  %s" % (_mark("微信号" in result["words"]), "有" if "微信号" in result["words"] else "没看到", wx)
    ui.say(msg)
    return msg


def step_group_send(ui, args):
    lay = layout.prepare()
    _group(lay, ui)
    who = ui.ask("要 @ 谁？输入他在群里的名字（脚本会在群里发一句「@名字 群聊探测，请忽略」）：")
    if not who or ui.ask("确定要发吗？输入 y 发，别的不发：").lower() != "y":
        raise Fail("没有发")
    changed, last = chat.send_text(lay, "@%s 群聊探测，请忽略" % who)
    real = ui.ask("在手机上看这句话：被 @ 的人收到提醒了吗（名字是蓝色的）？收到了输入 真，只是普通文字输入 普通，看不出输入 不确定：")
    result = {"confirmedOnScreen": bool(changed), "realMention": real if real in ("真", "普通", "不确定") else None, "t": time.time()}
    save_json("group_send.json", result)
    msg = "结果：\n  %s 小号把这句话发出去了\n  · 你说这是：%s" % (_mark(changed), {"真": "真的 @（对方收到提醒）", "普通": "普通文字（对方不会收到提醒）"}.get(result["realMention"], "没看出来"))
    ui.say(msg)
    return msg


def build_rows(read, at, card, send):
    """汇总里的几行：只有结论和数字。"""
    rows = []
    if read:
        rows.append(("群标题", "%s人数%s" % ("带" if read["titleHasCount"] else "不带", "（%s 人）" % read["memberCount"] if read["memberCount"] else ""),
                     "记录" if read["titleHasCount"] else "不通过：分不清群和私聊"))
        for k, v in read["labels"].items():
            rows.append(("发话人小字 " + k, "认出 %d 次，逐字一样 %d 次，字高比 %s，连在气泡里 %d 次" % (v["hits"], v["exact"], v["heightRatio"], v["merged"]),
                         "通过" if v["hits"] and v["exact"] == v["hits"] and not v["merged"] else "看数字"))
        if "duplicateName" in read:
            rows.append(("同名冒充", "改名以后画面上这个名字出现 %d 次" % read["duplicateName"]["hits"], "记录"))
        if "remarkOrGroupNick" in read:
            rows.append(("备注和群昵称", "群里显示：" + read["remarkOrGroupNick"], "记录"))
    if at:
        form = at.get("copyForm") or {}
        rows.append(("@小号", "气泡%s；原文里 @ 后面的空白码点 %s" % ("找到" if at["foundBubble"] else "没找到", form.get("separator")), "记录"))
        rows.append(("会话列表里的群", "这一行的词 %s；红角标像素 %s；免打扰 %s" % (at.get("listWords"), at.get("redBadgePixels"), at.get("muted", "没问")), "记录"))
    if card:
        rows.append(("资料卡", "词 %s；微信号认字 %s" % (card["words"], card["wxidReadable"] or "没核对"),
                     "通过" if "微信号" in card["words"] and card["wxidReadable"] == "exact" else "看数字"))
    if send:
        rows.append(("小号发 @", "画面上%s；@ 是：%s" % ("看到了" if send["confirmedOnScreen"] else "没看到", send["realMention"]), "记录"))
    return rows
