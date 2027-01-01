"""本地 OCR（RapidOCR，CPU）。只识别传进来的那一小块，返回带屏幕坐标的行。"""
import time

from .common import Fail, use_pylib

_engine = None


def engine():
    global _engine
    if _engine is None:
        use_pylib()
        try:
            from rapidocr_onnxruntime import RapidOCR
        except ImportError:
            raise Fail("还没装 OCR：通讯区的 setup 没装好 OCR，请管理员在管理页面重新执行通讯区的安装")
        # 默认 limit_type=min 会把小图放大到短边 736，一块消息区要 5 秒以上；改成只限制长边
        _engine = RapidOCR(det_limit_side_len=1280, det_limit_type="max")
    return _engine


def read(img, offset=(0, 0)):
    """返回 (行列表, 耗时秒)。每行 {x0,y0,x1,y1,text,score}，坐标已加上 offset（截图左上角在屏幕上的位置）。"""
    t0 = time.time()
    result, _ = engine()(img, use_cls=False)
    lines = []
    for box, text, score in result or []:
        xs = [p[0] for p in box]
        ys = [p[1] for p in box]
        lines.append({
            "x0": int(min(xs)) + offset[0], "y0": int(min(ys)) + offset[1],
            "x1": int(max(xs)) + offset[0], "y1": int(max(ys)) + offset[1],
            "text": text, "score": round(float(score), 3),
        })
    lines.sort(key=lambda l: (l["y0"], l["x0"]))
    return lines, time.time() - t0


def text_of(lines):
    return "\n".join(l["text"] for l in lines)
