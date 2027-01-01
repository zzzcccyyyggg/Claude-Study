"""判定与清洗层：一个新的对方气泡，最终用哪段文字、能不能直接交给智能体（设计 23 第 7.4 节）。纯函数。

三个来源：
- copied：右键复制拿到的原文（D0 实测 11/11 逐字一致，主路径）；
- notified：桌面通知的正文（微信 4.1.13.26 的 Linux 版不发通知，D3 默认不启用，留着接口）；
- ocr：OCR 认出来的字（96.7%，只用来核对和兜底）。

| 情况 | 用什么 | 直接交给智能体 |
| 复制成功，且与 OCR 相似度 ≥ 0.85 | 复制到的原文 | 是 |
| 复制到的与 OCR 差很多，还没重试 | —（重试一次） | — |
| 复制失败，通知正文完整且与 OCR 一致 | 通知正文 | 是 |
| 只有 OCR | OCR 文字 | 否：回「回 /确认 才执行」 |

和 OCR 比之前先把复制到的文字里的表情代码去掉：复制得到的是 `[微笑]`，画面上是一张小图，OCR 认不出字来，
不去掉的话「好的[微笑]」和「好的」的相似度只有 0.33，正常消息会被当成「复制错了」。"""
from .common import levenshtein, norm, similarity, squash
from .sanitize import strip_emoji

THRESHOLD = 0.85

# 通知正文被截断的样子：结尾是省略号
_TRUNCATED = ("…", "...", "⋯")


def _close(text, ocr, threshold):
    """相似度够，或者是短消息、只差一个字。
    短消息只看相似度太严：「/暂停」被 OCR 认成「/奢停」，3 个字错 1 个只有 0.67（2026-11-16 假窗口实测），
    复制到的明明是对的，却被当成复制错了、按「只有 OCR」处理。8 个字以内允许差一个字。"""
    a, b = squash(strip_emoji(text)), squash(ocr)
    if similarity(a, b) >= threshold:
        return True
    return 0 < max(len(a), len(b)) <= 8 and levenshtein(a, b) <= 1


def decide(ocr, copied=None, notified=None, retried=False, threshold=THRESHOLD):
    """返回 {"action": "use" | "retry", "text": 文字, "source": "copy" | "notify" | "ocr", "auto": 能否直接交给智能体}。

    action 是 retry 时调用方再复制一次，带上 retried=True 再来问。OCR 是空的（气泡里认不出字）时 text 也是空的，
    调用方不往下走。"""
    ocr = norm(ocr) or ""
    copied = norm(copied) if copied else None
    notified = norm(notified) if notified else None
    if copied:
        if _close(copied, ocr, threshold):
            return {"action": "use", "text": copied, "source": "copy", "auto": True}
        if not retried:
            return {"action": "retry", "text": "", "source": "copy", "auto": False}
    if notified and not notified.endswith(_TRUNCATED) and _close(notified, ocr, threshold):
        return {"action": "use", "text": notified, "source": "notify", "auto": True}
    return {"action": "use", "text": ocr, "source": "ocr", "auto": False}
