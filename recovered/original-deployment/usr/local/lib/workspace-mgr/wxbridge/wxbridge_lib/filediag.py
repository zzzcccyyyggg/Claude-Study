"""D4-0 文件探测（设计 26 第七节）：在真微信上摸清收发图片和文件的几件事，只留结论和数字。

发（files_send）：图片和文件能不能粘贴进输入框、能不能发出去。粘贴有几种做法，按顺序试，记下哪种行得通：
    图片 → 剪贴板放 image/png；文件 → 剪贴板放 text/uri-list，不行再放 x-special/gnome-copied-files；
    都不行 → 问管理员要不要试「工具栏按钮 + 文件对话框」。
收（files_read）：大号手机把这些样本转发回来以后，在气泡上右键，记下菜单里有哪些词；点「复制」看剪贴板里有什么
    （格式、字节数、能不能解成图片、文件地址指向的文件和原件是不是一个）；对第一张图和第一个文件再试一次「另存为」；
    并比对微信自己的目录在这段时间里多了什么文件。
聊天内容不留：结果里只有界面词、格式名、字节数、尺寸、sha256 比较的结论；截图和原始字节只存在本机的 ~/.wxbridge/diag/。
"""
import hashlib
import io
import os
import re
import time
from collections import Counter
from urllib.parse import quote, unquote, urlparse

from . import chat, filesamples, layout, ocr, x11
from .common import HOME, Fail, config, load_json, name_matches, out_path, run, save_json, squash

# 菜单里认的词：只记这些界面词在不在，不记别的行（右键菜单旁边就是聊天内容）
MENU_WORDS = {
    "复制": ("复制", "copy"), "另存为": ("另存为", "saveas", "saveas..."), "转发": ("转发", "forward"),
    "收藏": ("收藏", "favorite", "favourite"), "引用": ("引用", "quote"), "多选": ("多选", "multi-select", "select"),
    "删除": ("删除", "delete"), "打开文件夹": ("打开文件夹", "在文件夹中显示", "showinfolder", "openfolder", "openfilelocation"),
    "下载": ("下载", "download"), "打开": ("打开", "open"), "翻译": ("翻译", "translate"), "提醒": ("提醒", "remind"),
    "搜一搜": ("搜一搜", "search"), "撤回": ("撤回", "recall"), "置顶": ("置顶", "pin"),
}
COPY_WORDS = MENU_WORDS["复制"]
SAVE_WORDS = MENU_WORDS["另存为"]
DIALOG_WORDS = {"打开": ("打开", "open"), "保存": ("保存", "save"), "取消": ("取消", "cancel"),
                "文件名": ("文件名", "filename", "文件名称"), "选择": ("选择", "select", "choose")}
SIZE_RE = re.compile(r"\d+(\.\d+)?\s?(kb|mb|gb|k|m|b)\b", re.I)
STATUS_WORDS = ("未下载", "下载中", "已下载", "已过期", "已失效", "已取消", "发送中", "发送失败", "等待下载", "点击下载",
                "expired", "downloading", "download")
SKIP_TARGETS = {"TARGETS", "TIMESTAMP", "MULTIPLE", "SAVE_TARGETS", "DELETE", "INSERT_SELECTION", "INSERT_PROPERTY"}
SKIP_DIRS = (".wxbridge", ".local/opt", ".local/share/wxbridge", ".cache/pip", ".orca")  # 微信桥自己的和装好的程序，和微信的下载无关
MAX_BYTES = 30 * 1024 * 1024


# ---------- 纯函数 ----------

def sha256(data):
    return hashlib.sha256(data).hexdigest()


def file_uri(path):
    return "file://" + quote(path)


def uri_list_bytes(path):
    return (file_uri(path) + "\r\n").encode("ascii")


def gnome_files_bytes(path):
    return ("copy\n" + file_uri(path)).encode("ascii")


def uri_paths(text):
    """text/uri-list、x-special/gnome-copied-files 里的本地文件路径。"""
    out = []
    for line in text.replace("\r", "\n").split("\n"):
        line = line.strip()
        if line.startswith("file://"):
            out.append(unquote(urlparse(line).path))
    return out


def menu_words(lines):
    """OCR 出的菜单行里，哪些是认得的界面词。只返回词，不返回别的行。"""
    found = []
    for l in lines:
        word = squash(l["text"])
        if not word or len(word) > 12:
            continue
        for name, aliases in MENU_WORDS.items():
            if word in aliases and name not in found:
                found.append(name)
    return found


def find_item(lines, aliases):
    for l in lines:
        if squash(l["text"]) in aliases:
            return l
    return None


def describe_bubble(lines, stem):
    """气泡附近的 OCR：几行、有没有大小（12.3 KB）、有没有认出样本名、有哪些状态词。不留原文。"""
    text = " ".join(l["text"] for l in lines)
    squashed = squash(text)
    return {"lines": len(lines), "sizeText": bool(SIZE_RE.search(text)),
            "stemSeen": bool(stem) and squash(stem) in squashed,
            "statusWords": [w for w in STATUS_WORDS if squash(w) in squashed]}


def categorize(path):
    """路径只留结构：家目录写成 ~，账号目录、十六进制目录、年月换成占位。"""
    p = path.replace(HOME, "~", 1)
    parts, after_root = [], False
    for seg in p.split("/"):
        if after_root and seg:
            seg, after_root = "<id>", False
        elif re.fullmatch(r"[0-9a-f]{16,}", seg, re.I):
            seg = "<hex>"
        elif re.fullmatch(r"wxid_\w+", seg):
            seg = "<id>"
        elif re.fullmatch(r"\d{4}-\d{2}", seg):
            seg = "YYYY-MM"
        else:
            after_root = seg == "xwechat_files"
        parts.append(seg)
    return "/".join(parts)


def category_of_file(path):
    return "%s/*%s" % (categorize(os.path.dirname(path)), os.path.splitext(path)[1].lower())


def snapshot_files(roots=None, maxdepth=9, limit=200000):
    """{路径: (大小, 修改时间)}。不跟随符号链接；跳过微信桥自己的目录。"""
    roots = roots or [HOME, "/tmp"]
    snap = {}
    skip = tuple(os.path.join(HOME, d) for d in SKIP_DIRS)
    for root in roots:
        base_depth = root.rstrip("/").count("/")
        for cur, dirs, files in os.walk(root, followlinks=False):
            if cur.startswith(skip) or cur.rstrip("/").count("/") - base_depth >= maxdepth:
                dirs[:] = []
                continue
            for name in files:
                p = os.path.join(cur, name)
                try:
                    st = os.lstat(p)
                except OSError:
                    continue
                if os.path.islink(p):
                    continue
                snap[p] = (st.st_size, st.st_mtime)
                if len(snap) >= limit:
                    return snap
    return snap


def diff_snapshots(before, after):
    """新出现或变了的文件：[(路径, 大小)]。"""
    return [(p, v[0]) for p, v in after.items() if before.get(p) != v]


def summarize_new(changes):
    """按「目录结构 + 扩展名」归并：{类别: {count, bytes}}，字节数大的在前，最多 30 类。"""
    groups = {}
    for p, size in changes:
        g = groups.setdefault(category_of_file(p), {"count": 0, "bytes": 0})
        g["count"] += 1
        g["bytes"] += size
    top = sorted(groups.items(), key=lambda kv: -kv[1]["bytes"])[:30]
    return dict(top)


def input_bbox(lay):
    """输入区：消息区下沿到窗口下沿。粘贴上去的缩略图、文件卡片都出现在这里。"""
    x0, _ = lay.abs("msg_tl")
    x1, y1 = lay.abs("msg_br")
    return (x0, y1 + 4, x1, lay.geo["y"] + lay.geo["h"])


def judge(sample, copy):
    """剪贴板里拿到的东西，和原件比。返回 {"method": ..., "exact": 字节是否一致, "dimsKept": 图片尺寸是否保持}。
    图片：有能解开的 image/* 就算拿到；文件：uri-list 指向的文件和原件 sha256 一致才算（拿到路径不等于拿到文件）。"""
    out = {"method": None, "exact": False, "dimsKept": None}
    if not copy or not copy.get("data"):
        return out
    for target, info in copy["data"].items():
        if not info:
            continue
        if sample["kind"] == "image" and target.startswith("image/") and info.get("dims"):
            out.update(method="copy-image", exact=info["sha256"] == sample["sha256"],
                       dimsKept=info["dims"] == sample.get("dims"))
            return out
        if sample["kind"] == "file":
            if info.get("sha256") == sample["sha256"] and not target.startswith("text/"):
                out.update(method="copy-bytes", exact=True)
                return out
            for f in info.get("files") or []:
                if f.get("exists") and f.get("sha256") == sample["sha256"]:
                    out.update(method="copy-uri", exact=True)
                    return out
    return out


# ---------- 剪贴板 ----------

def clip_targets():
    code, out = run(["xclip", "-selection", "clipboard", "-t", "TARGETS", "-o"], timeout=3)
    if code != 0:
        return []
    return [t.strip() for t in out.decode(errors="replace").split("\n") if t.strip()]


def clip_bytes(target, limit=MAX_BYTES):
    code, out = run(["xclip", "-selection", "clipboard", "-t", target, "-o"], timeout=15)
    return out[:limit] if code == 0 else None


def clip_set_image(path):
    code, _ = run(["xclip", "-selection", "clipboard", "-t", "image/png", "-i", path], timeout=10, capture=False)
    if code != 0:
        raise Fail("写剪贴板失败（xclip，图片）")


def clip_set_target(target, data):
    code, _ = run(["xclip", "-selection", "clipboard", "-t", target, "-i"], data=data, timeout=10, capture=False)
    if code != 0:
        raise Fail("写剪贴板失败（xclip，%s）" % target)


def _evaluate_target(sid, target, data, sample):
    info = {"bytes": len(data), "sha256": sha256(data)}
    if target.startswith("image/"):
        try:
            from PIL import Image
            im = Image.open(io.BytesIO(data))
            info.update(dims=list(im.size), format=im.format)
        except Exception:
            info["decodable"] = False
    elif target in ("text/uri-list", "x-special/gnome-copied-files"):
        files = []
        for p in uri_paths(data.decode("utf-8", errors="replace"))[:3]:
            f = {"exists": os.path.isfile(p), "where": categorize(p)}
            if f["exists"]:
                with open(p, "rb") as fh:
                    content = fh.read(MAX_BYTES + 1)
                f.update(bytes=len(content), sha256=sha256(content), sameAsSample=sha256(content) == sample["sha256"])
            files.append(f)
        info["files"] = files
    elif target.startswith("text/") or target in ("UTF8_STRING", "STRING"):
        info["length"] = len(data)
    if len(data) <= MAX_BYTES:  # 原始字节只存本机，方便人去看
        with open(out_path("files-recv-%s-%s.bin" % (sid, re.sub(r"[^A-Za-z0-9._-]", "_", target))), "wb") as f:
            f.write(data)
    return info


def read_clipboard(sample):
    targets = clip_targets()
    res = {"item": True, "targets": targets, "data": {}}
    for t in targets:
        if t in SKIP_TARGETS:
            continue
        data = clip_bytes(t)
        res["data"][t] = None if data is None else _evaluate_target(sample["id"], t, data, sample)
    return res


# ---------- 发 ----------

def clear_input(lay):
    x11.click(*lay.abs("input"))
    x11.key("ctrl+a")
    x11.key("BackSpace")
    time.sleep(0.3)


def paste_attempt(lay, setter, stem=None):
    """清空输入框 → 放剪贴板 → 粘贴 → 看输入区有没有明显变化，文件还看有没有认出文件名。"""
    box = input_bbox(lay)
    clear_input(lay)
    before = x11.grab(box)
    setter()
    time.sleep(0.4)
    targets = clip_targets()
    x11.click(*lay.abs("input"))
    x11.key("ctrl+v")
    time.sleep(1.5)
    after = x11.grab(box)
    pasted = x11.differs(x11.tiny(before), x11.tiny(after), fraction=0.01)
    lines = ocr.read(after, offset=box[:2])[0] if pasted else []
    seen = (squash(stem) in squash(" ".join(l["text"] for l in lines))) if stem else None
    return {"targets": targets, "pasted": pasted, "nameSeen": seen, "ocrLines": len(lines)}, after


def methods_for(sample):
    if sample["kind"] == "image":
        return [("clip-image/png", lambda: clip_set_image(sample["path"]))]
    return [("clip-text/uri-list", lambda: clip_set_target("text/uri-list", uri_list_bytes(sample["path"]))),
            ("clip-gnome-copied-files", lambda: clip_set_target("x-special/gnome-copied-files", gnome_files_bytes(sample["path"])))]


def dialog_attempt(ui, lay, sample, capture=layout.capture_point):
    """工具栏按钮 + 文件对话框：让管理员指一下按钮，点开，把路径打进去回车。"""
    ui.show("→ 把鼠标移到输入框上面那一排小图标里「发送文件」的按钮上（文件夹形状的那个），停 2 秒就记下，不要点击。")
    pos = capture()
    box_in = input_bbox(lay)
    clear_input(lay)
    before = x11.grab(box_in)
    x11.click(*pos)
    time.sleep(1.8)
    shot = x11.grab()
    shot.save(out_path("files-dialog-%s.png" % sample["id"]))
    lines = ocr.read(shot)[0]
    words = [name for name, aliases in DIALOG_WORDS.items() if any(squash(l["text"]) in aliases for l in lines)]
    x11.key("ctrl+l")
    time.sleep(0.4)
    x11.xdo("type", "--delay", "30", sample["path"])
    time.sleep(0.4)
    x11.key("Return")
    time.sleep(2.5)
    after = x11.grab(box_in)
    pasted = x11.differs(x11.tiny(before), x11.tiny(after), fraction=0.01)
    if not pasted:
        x11.key("Escape")
        time.sleep(0.4)
        x11.key("Escape")
    return {"opened": bool(words), "dialogWords": words, "pasted": pasted, "button": list(pos)}


def press_send(lay, timeout=12.0):
    before = chat.msg_snapshot(lay)
    x11.key("Return")
    return chat.wait_change(lay, before, timeout=timeout)


def step_files_send(ui, args):
    lay = layout.prepare()
    contact = config()["contact"]
    chat.ensure_chat(lay, contact)
    items = filesamples.make_all()
    if getattr(args, "samples", None):
        wanted = {x.strip().upper() for x in args.samples.split(",") if x.strip()}
        items = [s for s in items if s["id"] in wanted]
    ui.say("开始给「%s」发 %d 个样本（2 张图片、4 个文件），不要动鼠标键盘" % (contact, len(items)))
    rows, asked_dialog = [], set()
    for s in items:
        if not name_matches(contact, chat.title_text(lay)):
            raise Fail("发 %s 之前，对话被切走了（标题已经不是「%s」）。已停下，没有往别的对话发" % (s["id"], contact))
        stem = os.path.splitext(s["name"])[0] if s["kind"] == "file" else None
        row = {"id": s["id"], "kind": s["kind"], "bytes": s["size"], "attempts": [], "pasted": False, "sent": False,
               "method": None}
        for name, setter in methods_for(s):
            info, after = paste_attempt(lay, setter, stem)
            info["method"] = name
            row["attempts"].append(info)
            after.save(out_path("files-send-%s-%s.png" % (s["id"], name.replace("/", "_"))))
            if info["pasted"]:
                row.update(pasted=True, method=name)
                break
        if not row["pasted"] and s["kind"] not in asked_dialog:
            asked_dialog.add(s["kind"])
            answer = ui.ask("%s 没能直接粘贴进输入框。要试一下「工具栏按钮 + 文件对话框」吗？回车 = 试；输入 n = 跳过。" % s["id"])
            if not answer.lower().startswith("n"):
                lay = layout.prepare()
                row["dialog"] = dialog_attempt(ui, lay, s)
                if row["dialog"]["pasted"]:
                    row.update(pasted=True, method="dialog")
        if row["pasted"]:
            t0 = time.time()
            row["sent"] = press_send(lay)
            row["seconds"] = round(time.time() - t0, 2)
        else:
            clear_input(lay)
        rows.append(row)
        ui.say("%s %s" % (s["id"], ("已发出（%s）" % row["method"]) if row["sent"] else ("粘贴上了但回车后画面没变" if row["pasted"] else "没能粘贴")))
        time.sleep(args.interval)
    result = {"contact": contact, "rows": rows, "t": time.time(),
              "samples": [{k: s[k] for k in ("id", "kind", "name", "size", "sha256", "dims") if k in s} for s in items]}
    save_json("files_send.json", result)
    problems = ui.ask("请看大号的手机：这 %d 个有没有没收到的、图片很糊或被缩小的、文件打不开或内容不对的？\n"
                      "把有问题的编号写在这里（例如 I2,F3），都好就直接回车。" % len(items))
    result["phoneProblems"] = [x.strip().upper() for x in re.split(r"[,\s，、]+", problems) if x.strip()]
    result["phoneChecked"] = True
    save_json("files_send.json", result)
    sent = sum(r["sent"] for r in rows)
    msg = "发出 %d / %d；方法：%s；手机上有问题的：%s" % (
        sent, len(rows), "、".join("%s→%s" % (r["id"], r["method"] or "无") for r in rows),
        "、".join(result["phoneProblems"]) or "没有")
    ui.say(msg)
    if sent != len(rows):
        raise Fail(msg)
    return msg


# ---------- 收 ----------

def _clip_box(pos, bbox, w=320, h=200):
    x0, y0, x1, y1 = bbox
    return (max(x0, pos[0] - w), max(y0, pos[1] - h), min(x1, pos[0] + w), min(y1, pos[1] + h))


def _right_click_menu(pos):
    """右键，返回 (菜单区 OCR 行, 截图)。"""
    x11.click(pos[0], pos[1], button=3)
    time.sleep(0.8)
    sw, sh = x11.screen_size()
    box = (max(0, pos[0] - 260), max(0, pos[1] - 260), min(sw, pos[0] + 360), min(sh, pos[1] + 460))
    img = x11.grab(box)
    return ocr.read(img, offset=box[:2])[0], img


def save_as_probe(pos, sample):
    lines, _ = _right_click_menu(pos)
    item = find_item(lines, SAVE_WORDS)
    if not item:
        x11.key("Escape")
        return {"item": False}
    x11.click((item["x0"] + item["x1"]) // 2, (item["y0"] + item["y1"]) // 2)
    time.sleep(1.8)
    shot = x11.grab()
    shot.save(out_path("files-saveas-dialog-%s.png" % sample["id"]))
    dlines = ocr.read(shot)[0]
    words = [name for name, aliases in DIALOG_WORDS.items() if any(squash(l["text"]) in aliases for l in dlines)]
    target = out_path("files-saveas-%s%s" % (sample["id"], os.path.splitext(sample["name"])[1] or ".png"))
    if os.path.exists(target):
        os.remove(target)
    x11.key("ctrl+l")
    time.sleep(0.4)
    x11.xdo("type", "--delay", "30", target)
    time.sleep(0.4)
    x11.key("Return")
    time.sleep(2.5)
    res = {"item": True, "dialogWords": words, "saved": os.path.isfile(target)}
    if res["saved"]:
        with open(target, "rb") as f:
            data = f.read()
        res.update(bytes=len(data), sameAsSample=sha256(data) == sample["sha256"])
        if sample["kind"] == "image":
            try:
                from PIL import Image
                res["dimsKept"] = list(Image.open(io.BytesIO(data)).size) == sample.get("dims")
            except Exception:
                res["decodable"] = False
    else:
        x11.key("Escape")
        time.sleep(0.4)
        x11.key("Escape")
    return res


def probe_received(ui, lay, sample, capture=layout.capture_point, save_as=False):
    ui.show("→ 在微信里找到转发回来的「%s」（%s），把鼠标停在它上面（可以滚动，不要点击），停 2 秒就记下。"
            % (sample["id"], "图片" if sample["kind"] == "image" else "文件卡片"))
    pos = capture()
    bbox = lay.msg_bbox()
    row = {"id": sample["id"], "kind": sample["kind"]}
    if not (bbox[0] <= pos[0] < bbox[2] and bbox[1] <= pos[1] < bbox[3]):
        row["error"] = "鼠标不在消息区里"
        return row
    stem = os.path.splitext(sample["name"])[0] if sample["kind"] == "file" else None
    box = _clip_box(pos, bbox)
    img = x11.grab(box)
    img.save(out_path("files-bubble-%s.png" % sample["id"]))
    row["bubble"] = describe_bubble(ocr.read(img, offset=box[:2])[0], stem)
    x11.clip_set("")
    lines, menu_img = _right_click_menu(pos)
    menu_img.save(out_path("files-menu-%s.png" % sample["id"]))
    row["menuWords"] = menu_words(lines)
    item = find_item(lines, COPY_WORDS)
    if not item:
        x11.key("Escape")
        row["copy"] = {"item": False}
    else:
        x11.click((item["x0"] + item["x1"]) // 2, (item["y0"] + item["y1"]) // 2)
        time.sleep(0.8)
        row["copy"] = read_clipboard(sample)
    row["judge"] = judge(sample, row["copy"])
    if save_as:
        row["saveAs"] = save_as_probe(pos, sample)
    return row


def downloaded_matches(changes, samples):
    """新出现的文件里，大小和 sha256 都对得上原件的：{样本编号: 路径类别}。"""
    found = {}
    for p, size in changes:
        for s in samples:
            if s["id"] in found or size != s["size"]:
                continue
            try:
                with open(p, "rb") as f:
                    if sha256(f.read(MAX_BYTES + 1)) == s["sha256"]:
                        found[s["id"]] = category_of_file(p)
            except OSError:
                continue
    return found


def row_ok(row, downloads):
    """这一个样本的字节有没有拿到手：图片要尺寸没被缩小（微信重新压缩过，字节不会一样）；文件要和原件逐字节一致。"""
    j = row.get("judge") or {}
    if j.get("method"):
        return bool(j.get("exact") or (row["kind"] == "image" and j.get("dimsKept")))
    sa = row.get("saveAs") or {}
    if sa.get("sameAsSample") or (row["kind"] == "image" and sa.get("dimsKept")):
        return True
    return row["id"] in downloads


def step_files_read(ui, args):
    lay = layout.prepare()
    chat.ensure_chat(lay, config()["contact"])
    sent = load_json("files_send.json") or {}
    samples = sent.get("samples") or [{k: s[k] for k in ("id", "kind", "name", "size", "sha256", "dims") if k in s}
                                      for s in filesamples.make_all()]
    snap0 = snapshot_files()
    ui.ask("现在请在大号手机上，把小号发来的这 %d 个样本（图片 I1、I2，文件 F1～F4）按原来的顺序逐条转发回小号"
           "（长按 → 多选 → 逐条转发 → 选小号）。转发完、小号这边都收到了，在这里按回车。" % len(samples))
    time.sleep(2)
    lay = layout.prepare()
    rows = []
    for s in samples:
        rows.append(probe_received(ui, lay, s, save_as=s["id"] in ("I1", "F1")))
        time.sleep(0.5)
    snap1 = snapshot_files()
    changes = diff_snapshots(snap0, snap1)
    downloads = downloaded_matches(changes, samples)
    result = {"rows": rows, "newFiles": summarize_new(changes), "newFileCount": len(changes),
              "newBytes": sum(size for _, size in changes), "downloadedSameAsSample": downloads, "t": time.time()}
    save_json("files_read.json", result)
    got = [r["id"] for r in rows if row_ok(r, downloads)]
    missing = [s["id"] for s in samples if s["id"] not in got]
    words = sorted({w for r in rows for w in r.get("menuWords", [])})
    msg = "拿到字节 %d / %d（没拿到：%s）；右键菜单里认出：%s；这段时间微信目录新增 %d 个文件" % (
        len(got), len(samples), "、".join(missing) or "无", "、".join(words) or "无", len(changes))
    ui.say(msg)
    if missing:
        raise Fail(msg)
    return msg


# ---------- 汇总 ----------

def build_rows(send, read):
    """[(验证什么, 结果, 是否通过)]，只有结论和数字。"""
    rows = []
    if send:
        problems = set(send.get("phoneProblems") or [])
        for r in send["rows"]:
            ok = r["sent"] and r["id"] not in problems and send.get("phoneChecked")
            tries = "；".join("%s：%s%s" % (a["method"], "粘上了" if a["pasted"] else "没粘上",
                              "" if a["nameSeen"] is None else ("，认出文件名" if a["nameSeen"] else "，没认出文件名"))
                             for a in r["attempts"])
            dlg = r.get("dialog")
            if dlg:
                tries += "；对话框：%s，%s" % ("打开了（%s）" % "、".join(dlg["dialogWords"]) if dlg["opened"] else "没认出对话框",
                                           "发上去了" if dlg["pasted"] else "没发上去")
            rows.append(("文件·发 %s（%s）" % (r["id"], "图片" if r["kind"] == "image" else "文件"),
                         "%s；回车后画面%s；手机上%s" % (tries or "没试", "变了" if r["sent"] else "没变",
                                                  "有问题" if r["id"] in problems else ("没问题" if send.get("phoneChecked") else "没核对")),
                         "通过" if ok else "不通过或没核对"))
    if read:
        for r in read["rows"]:
            if r.get("error"):
                rows.append(("文件·收 %s" % r["id"], r["error"], "不通过"))
                continue
            j = r.get("judge") or {}
            copy = r.get("copy") or {}
            kinds = [t for t, v in (copy.get("data") or {}).items() if v]
            detail = ["菜单词：%s" % ("、".join(r.get("menuWords") or []) or "没认出"),
                      "复制：%s" % ("没有「复制」" if not copy.get("item") else "剪贴板格式 %s" % ("、".join(kinds) or "空"))]
            if j.get("method"):
                detail.append("%s，字节%s" % (j["method"], "一致" if j["exact"] else "不一致"))
                if j.get("dimsKept") is not None:
                    detail.append("图片尺寸%s" % ("没变" if j["dimsKept"] else "变了"))
            sa = r.get("saveAs")
            if sa is not None:
                detail.append("另存为：%s" % ("没有该菜单项" if not sa.get("item") else
                                           ("存下了，字节%s" % ("一致" if sa.get("sameAsSample") else "不一致") if sa.get("saved") else "没存下")))
            b = r.get("bubble") or {}
            detail.append("气泡 OCR：%d 行%s%s%s" % (b.get("lines", 0), "，有大小" if b.get("sizeText") else "",
                                                 "，认出文件名" if b.get("stemSeen") else "",
                                                 "，状态词 " + "、".join(b["statusWords"]) if b.get("statusWords") else ""))
            rows.append(("文件·收 %s" % r["id"], "；".join(detail),
                         "通过" if row_ok(r, read.get("downloadedSameAsSample", {})) else "不通过"))
        rows.append(("文件·微信自己的目录", "这一步里新增 %d 个文件、%.1f MB；原件在下载目录里找到：%s；主要位置：%s"
                     % (read["newFileCount"], read["newBytes"] / 1048576, "、".join("%s→%s" % kv for kv in read["downloadedSameAsSample"].items()) or "没有",
                        "；".join("%s（%d 个，%.1f MB）" % (k, v["count"], v["bytes"] / 1048576) for k, v in list(read["newFiles"].items())[:5]) or "无"),
                     "记录"))
    return rows
