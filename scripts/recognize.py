"""Convert trusted local PNG snapshots into observe events for station -offline-zones."""

import argparse
import base64
from contextlib import redirect_stdout
from importlib import metadata
import io
import json
import math
from pathlib import Path
import re
import sys


WINDOW = (1000, 800)
HEADER = (70, 31, 590, 71)
MESSAGES = (324, 84, 970, 654)
MAX_RECORD = 512 << 10
RAPIDOCR_VERSION = "1.4.4"


def local_path(value):
    if value.startswith(("\\\\", "//")) or "://" in value:
        raise argparse.ArgumentTypeError("Provide a local file or directory.")
    return Path(value)


def load_ocr(packages):
    if packages is not None:
        if not packages.is_absolute() or not packages.is_dir():
            raise ValueError("--packages must be an absolute local directory")
        sys.path.insert(0, str(packages))
    try:
        if metadata.version("rapidocr-onnxruntime") != RAPIDOCR_VERSION:
            raise ValueError("RapidOCR ONNX Runtime 1.4.4 is required")
        from PIL import Image
        from rapidocr_onnxruntime import RapidOCR
    except ImportError as exc:
        raise RuntimeError("Missing offline OCR packages. See docs/OCR.md.") from exc
    return Image, RapidOCR(det_limit_side_len=1280, det_limit_type="max")


def read_png(image_api, path, cropped):
    if not path.is_file() or path.stat().st_size > 32 << 20:
        raise ValueError("expected a local PNG of at most 32 MiB")
    with image_api.open(path, formats=("PNG",)) as src:
        w, h = src.size
        if max(w, h) > 8192 or w * h > 8_000_000 or src.is_animated:
            raise ValueError("unsupported panel dimensions or animated image")
        if not cropped and src.size != WINDOW:
            raise ValueError("expected a 1000x800 window, or use --title with a cropped panel")
        # Keep both consumers on the same RGB grid. Omit input metadata.
        image = src.convert("RGB")
        image.info.clear()
        return image


def recognize(engine, region, offset):
    ox, oy = offset
    result, _ = engine(region, use_cls=False)
    lines = []
    remaining = 128 << 10
    for points, text, score in result or ():
        xs, ys = zip(*points)
        x0, x1 = int(min(xs)), int(max(xs))
        y0, y1 = int(min(ys)), int(max(ys))
        score = round(float(score), 3)
        if not (0 <= x0 < x1 <= region.width and 0 <= y0 < y1 <= region.height
                and math.isfinite(score) and 0 <= score <= 1):
            raise ValueError("OCR returned an invalid rectangle or score")
        remaining -= len(text.encode("utf-8"))
        if remaining < 0 or len(lines) >= 512:
            raise ValueError("OCR result exceeds the station region limit")
        lines.append(dict(x0=x0 + ox, y0=y0 + oy, x1=x1 + ox, y1=y1 + oy,
                          text=text, score=score))
    return sorted(lines, key=lambda line: (line["y0"], line["x0"]))


def observe(engine, image, title, group, frame_id):
    panel = {"group": group}
    if title is None:
        header = recognize(engine, image.crop(HEADER), HEADER[:2])
        if not any(line["x1"] > MESSAGES[0] - 8 and line["text"].strip() for line in header):
            raise ValueError("no chat title was recognized in the header")
        panel["header"] = header
        panel["lines"] = recognize(engine, image.crop(MESSAGES), MESSAGES[:2])
    else:
        panel["title"] = title
        panel["lines"] = recognize(engine, image, (0, 0))
    png = io.BytesIO()
    image.save(png, format="PNG", optimize=True)
    panel["png"] = base64.b64encode(png.getvalue()).decode("ascii")
    # Keep OCR observations separate from independently supplied copy evidence.
    value = dict(op="observe", id=frame_id, panel=panel)
    data = json.dumps(value, ensure_ascii=True, allow_nan=False, separators=(",", ":")).encode("ascii") + b"\n"
    if len(data) > MAX_RECORD:
        raise ValueError("encoded snapshot exceeds 512 KiB, use a smaller offline message panel")
    return data


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("png", type=local_path, nargs="+", help="PNG frames in chronological order")
    parser.add_argument("--packages", type=local_path, help="absolute path to a trusted offline pip target")
    parser.add_argument("--title", help="exact selected chat title, only for pre-cropped message panels")
    parser.add_argument("--group", action="store_true", help="enable group label recognition")
    parser.add_argument("--id-prefix", default="frame", help="unique prefix for this series")
    args = parser.parse_args()
    if not re.fullmatch(r"[A-Za-z0-9_-]{1,48}", args.id_prefix):
        parser.error("--id-prefix must contain 1 to 48 ASCII letters, digits, underscores or hyphens")
    if args.title is not None and (not args.title.strip() or len(args.title.encode("utf-8")) > 1024
                                   or not args.title.isprintable()):
        parser.error("--title must be a single nonempty label")
    stream = sys.stdout.buffer
    with redirect_stdout(sys.stderr):
        images, engine = load_ocr(args.packages)
        for i, path in enumerate(args.png, start=1):
            try:
                with read_png(images, path, args.title is not None) as image:
                    data = observe(engine, image, args.title, args.group, f"{args.id_prefix}-{i}")
            except (OSError, ValueError, images.DecompressionBombError) as exc:
                raise ValueError(f"frame {i}: {exc}") from exc
            stream.write(data)
            stream.flush()


if __name__ == "__main__":
    try:
        main()
    except (OSError, RuntimeError, ValueError) as exc:
        raise SystemExit(str(exc)) from None
