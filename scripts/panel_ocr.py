"""Internal JSONL worker for station's optional, local-only OCR panel."""

import base64
import hashlib
from importlib import util
import io
import json
import os
from pathlib import Path
import sys


REQUEST_LIMIT = 3 << 20
PNG_LIMIT = 2 << 20
RESPONSE_LIMIT = 512 << 10
# Files shipped by the RapidOCR 1.4.4 universal wheel, relative to its module.
PINS = {
    "config.yaml": "bf94a1da4cba828e67b1d61e27cee14d9e7da27c9f272e04048a17e41ae97332",
    "models/ch_PP-OCRv4_det_infer.onnx": "d2a7720d45a54257208b1e13e36a8479894cb74155a5efe29462512d42f49da9",
    "models/ch_PP-OCRv4_rec_infer.onnx": "48fc40f24f6d2a207a2b1091d3437eb3cc3eb6b676dc3ef9c37384005483683b",
    "models/ch_ppocr_mobile_v2.0_cls_infer.onnx": "e47acedf663230f8863ff1ab0e64dd2d82b838fceb5957146dab185a89d6215c",
}


class Rejected(Exception):
    """A fixed public error code; never include input or exception text."""


def offline(event, args):
    if event.startswith(("socket.", "subprocess.", "urllib.")) or event in (
            "os.system", "os.exec", "os.posix_spawn", "os.spawn", "os.startfile"):
        raise PermissionError("offline worker")


def start(packages):
    if not packages.is_absolute() or str(packages).startswith(("//", "\\\\")):
        raise ValueError()
    packages = packages.resolve(strict=True)
    root = packages / "rapidocr_onnxruntime"
    for name, digest in PINS.items():
        file = root / name
        if (file.resolve(strict=True) != file or file.stat().st_size > 16 << 20
                or hashlib.sha256(file.read_bytes()).hexdigest() != digest):
            raise ValueError()
    spec = util.spec_from_file_location("station_recognize", Path(__file__).with_name("recognize.py"))
    module = util.module_from_spec(spec)
    spec.loader.exec_module(module)
    image_api, engine = module.load_ocr(packages)
    for session in (engine.text_det.infer.session, engine.text_rec.session.session):
        if session.get_providers() != ["CPUExecutionProvider"]:
            raise ValueError()
    return image_api, engine, module.recognize


def unique_object(fields):
    result = dict(fields)
    if len(result) != len(fields):
        raise ValueError()
    return result


def region(bounds, w, h):
    if type(bounds) is not list or len(bounds) != 4 or any(type(n) is not int for n in bounds):
        raise Rejected("OCR_LAYOUT")
    x0, y0, x1, y1 = bounds
    if not (0 <= x0 < x1 <= w and 0 <= y0 < y1 <= h):
        raise Rejected("OCR_LAYOUT")
    return tuple(bounds)


def decode(image_api, encoded, size):
    try:
        if len(encoded) > 4 * ((PNG_LIMIT + 2) // 3):
            raise Rejected("OCR_IMAGE")
        raw = base64.b64decode(encoded, validate=True)
        if (not raw or len(raw) > PNG_LIMIT or base64.b64encode(raw).decode("ascii") != encoded):
            raise Rejected("OCR_IMAGE")
        with image_api.open(io.BytesIO(raw), formats=("PNG",)) as src:
            if src.is_animated or src.get_format_mimetype() == "image/apng":
                raise Rejected("OCR_IMAGE")
            if src.size != size:
                raise Rejected("OCR_LAYOUT")
            src.verify()
        with image_api.open(io.BytesIO(raw), formats=("PNG",)) as src:
            image = src.convert("RGB")
            image.info.clear()
            return image
    except Rejected:
        raise
    except Exception:
        raise Rejected("OCR_IMAGE") from None


def process(record, worker):
    image_api, engine, recognize = worker
    try:
        request = json.loads(record.decode("utf8"), object_pairs_hook=unique_object)
    except (ValueError, RecursionError):
        raise Rejected("OCR_INPUT") from None
    if (type(request) is not dict or set(request) != {"png", "window", "title_bbox", "msg_bbox", "group"}
            or type(request["group"]) is not bool or type(request["png"]) is not str):
        raise Rejected("OCR_INPUT")
    window = request["window"]
    if (type(window) is not dict or set(window) != {"x", "y", "w", "h"}
            or any(type(v) is not int for v in window.values()) or window["x"] or window["y"]):
        raise Rejected("OCR_LAYOUT")
    w, h = window["w"], window["h"]
    if not (0 < w <= 8192 and 0 < h <= 8192 and w * h <= 8_000_000):
        raise Rejected("OCR_LAYOUT")
    title = region(request["title_bbox"], w, h)
    messages = region(request["msg_bbox"], w, h)
    with decode(image_api, request["png"], (w, h)) as image:
        with image.crop(title) as top:
            header = recognize(engine, top, title[:2])
        if not any(row["x1"] > messages[0] - 8 and row["text"].strip() for row in header):
            raise Rejected("OCR_NO_TITLE")
        with image.crop(messages) as chat:
            lines = recognize(engine, chat, messages[:2])
    return {"header": header, "lines": lines, "group": request["group"]}


def records(stream):
    while True:
        raw = stream.readline(REQUEST_LIMIT + 1)
        if not raw:
            return
        if len(raw) > REQUEST_LIMIT:
            while raw and not raw.endswith(b"\n"):
                raw = stream.readline(65536)
            yield None
        else:
            yield raw


def serve(source, output):
    def reply(data):
        wire = json.dumps(data, ensure_ascii=False, allow_nan=False, separators=(",", ":")).encode("utf8")
        if len(wire) > RESPONSE_LIMIT:
            wire = b'{"error":"OCR_FAILED"}'
        output.write(wire + b"\n")
        output.flush()

    try:
        if (len(sys.argv) != 3 or sys.argv[1] != "--packages"
                or not sys.flags.isolated or not sys.flags.no_site):
            raise ValueError()
        sys.addaudithook(offline)
        worker = start(Path(sys.argv[2]))
    except Exception:
        reply({"error": "OCR_UNAVAILABLE"})
        return 1
    reply({"ready": True})
    for record in records(source):
        try:
            if record is None:
                raise Rejected("OCR_INPUT")
            reply(process(record, worker))
        except Rejected as exc:
            reply({"error": exc.args[0]})
        except BrokenPipeError:
            return 1
        except Exception:
            reply({"error": "OCR_FAILED"})
    return 0


if __name__ == "__main__":
    # Reserve a private protocol descriptor. Silence library diagnostics at
    # both Python and native descriptor levels before loading any packages.
    with os.fdopen(os.dup(sys.stdout.fileno()), "wb") as channel, open(os.devnull, "wb") as sink:
        os.dup2(sink.fileno(), sys.stdout.fileno())
        os.dup2(sink.fileno(), sys.stderr.fileno())
        raise SystemExit(serve(sys.stdin.buffer, channel))
