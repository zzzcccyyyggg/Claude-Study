"""D4-0 的图片和文件样本（设计 26 第七节）。内容固定、不含任何真实信息，所以收回来以后能和原件逐字节比。

两张图片：一张普通大小，一张很大（看微信会不会缩小）。四个文件：文本（中文名）、PDF、docx、zip。
文件名里有 Fn、In 的编号，人和程序都好认。全部用标准库手工生成（PDF、docx、zip），图片用 Pillow。
"""
import hashlib
import io
import os
import zipfile

from .common import out_path

IMAGES = [("I1", "IMG-I1.png", (800, 600)), ("I2", "IMG-I2.png", (2400, 1800))]
FILES = [("F1", "测试文件-F1.txt"), ("F2", "report-F2.pdf"), ("F3", "表格-F3.docx"), ("F4", "data-F4.zip")]

TXT = ("F1 这是一个中文名的文本文件。\n"
       "English line with quotes \"double\" and 'single'.\n"
       "代码：echo \"$(date +%F) $HOME\" | grep -v '^#'\n"
       "路径 /home/user/project/src/main.py\n"
       "全角：，。；“引号”（括号）——破折号\n") * 20


def _png(size, label):
    from PIL import Image, ImageDraw
    w, h = size
    img = Image.new("RGB", size, (245, 245, 245))
    d = ImageDraw.Draw(img)
    for i in range(0, w, 40):  # 竖条纹：缩小、压缩以后能看出来
        d.rectangle([i, 0, i + 19, h], fill=(int(255 * i / w), 120, int(255 * (1 - i / w))))
    for i in range(0, h, 60):
        d.line([0, i, w, i], fill=(0, 0, 0), width=2)
    d.rectangle([w // 4, h // 4, 3 * w // 4, 3 * h // 4], fill=(255, 255, 255), outline=(0, 0, 0), width=4)
    d.text((w // 4 + 20, h // 4 + 20), "SAMPLE %s %dx%d" % (label, w, h), fill=(0, 0, 0))
    buf = io.BytesIO()
    img.save(buf, "PNG")
    return buf.getvalue()


def _pdf():
    objs = [b"<< /Type /Catalog /Pages 2 0 R >>",
            b"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
            b"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 300 144] /Contents 4 0 R "
            b"/Resources << /Font << /F1 5 0 R >> >> >>",
            None,
            b"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>"]
    stream = b"BT /F1 18 Tf 20 70 Td (F2 sample pdf) Tj ET"
    objs[3] = b"<< /Length %d >>\nstream\n" % len(stream) + stream + b"\nendstream"
    out, offsets = bytearray(b"%PDF-1.4\n"), []
    for n, body in enumerate(objs, 1):
        offsets.append(len(out))
        out += b"%d 0 obj\n" % n + body + b"\nendobj\n"
    xref = len(out)
    out += b"xref\n0 %d\n0000000000 65535 f \n" % (len(objs) + 1)
    for off in offsets:
        out += b"%010d 00000 n \n" % off
    out += b"trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n" % (len(objs) + 1, xref)
    return bytes(out)


FIXED_TIME = (2026, 11, 16, 0, 0, 0)  # zip 里默认写当前时间，每次生成的字节都不同；固定下来，原件才能逐字节比


def _put(z, name, text):
    info = zipfile.ZipInfo(name, date_time=FIXED_TIME)
    info.compress_type = zipfile.ZIP_DEFLATED
    z.writestr(info, text)


def _docx():
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w", zipfile.ZIP_DEFLATED) as z:
        _put(z, "[Content_Types].xml",
                   '<?xml version="1.0" encoding="UTF-8"?><Types xmlns="http://schemas.openxmlformats.org/package/2006/content-types">'
                   '<Default Extension="rels" ContentType="application/vnd.openxmlformats-package.relationships+xml"/>'
                   '<Default Extension="xml" ContentType="application/xml"/>'
                   '<Override PartName="/word/document.xml" ContentType="application/vnd.openxmlformats-officedocument.wordprocessingml.document.main+xml"/></Types>')
        _put(z, "_rels/.rels",
                   '<?xml version="1.0" encoding="UTF-8"?><Relationships xmlns="http://schemas.openxmlformats.org/package/2006/relationships">'
                   '<Relationship Id="rId1" Type="http://schemas.openxmlformats.org/officeDocument/2006/relationships/officeDocument" Target="word/document.xml"/></Relationships>')
        _put(z, "word/document.xml",
                   '<?xml version="1.0" encoding="UTF-8"?><w:document xmlns:w="http://schemas.openxmlformats.org/wordprocessingml/2006/main">'
                   '<w:body><w:p><w:r><w:t>F3 样本 docx</w:t></w:r></w:p></w:body></w:document>')
    return buf.getvalue()


def _zip():
    buf = io.BytesIO()
    with zipfile.ZipFile(buf, "w", zipfile.ZIP_DEFLATED) as z:
        _put(z, "inside-F4.txt", "F4 zip 里面的文本\n" * 10)
    return buf.getvalue()


def sha256(data):
    return hashlib.sha256(data).hexdigest()


def make_all(target_dir=None):
    """生成全部样本，返回 [{"id","kind","name","path","size","sha256", "dims"(图片)}]。重复生成会覆盖同名文件。"""
    target_dir = target_dir or out_path("files-send")
    os.makedirs(target_dir, mode=0o700, exist_ok=True)
    items = []
    contents = [(i, "image", n, _png(sz, i), sz) for i, n, sz in IMAGES]
    contents += [("F1", "file", FILES[0][1], TXT.encode("utf-8"), None), ("F2", "file", FILES[1][1], _pdf(), None),
                 ("F3", "file", FILES[2][1], _docx(), None), ("F4", "file", FILES[3][1], _zip(), None)]
    for sid, kind, name, data, dims in contents:
        path = os.path.join(target_dir, name)
        with open(path, "wb") as f:
            f.write(data)
        item = {"id": sid, "kind": kind, "name": name, "path": path, "size": len(data), "sha256": sha256(data)}
        if dims:
            item["dims"] = list(dims)
        items.append(item)
    return items
