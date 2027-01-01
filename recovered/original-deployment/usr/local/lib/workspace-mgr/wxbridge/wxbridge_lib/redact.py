"""判定与清洗层：答复发回微信之前过滤（设计 23 第十节）。纯函数。

发回微信的内容腾讯看得到。答复里像是有密钥、口令、令牌的，**整条不发**（不是打码后发），存到通讯区
`~/.wxbridge/held/`，你进通讯区自己看。这里只判断、只返回命中的种类，不返回命中的那段文字（日志也只记种类）。

宁可多拦：拦错了只是这条答复要你自己去看，放过了就是密钥进了腾讯的服务器。"""
import re

_RULES = (
    # 私钥：PEM、OpenSSH、PGP
    ("private-key", re.compile(r"-----BEGIN (?:[A-Z0-9]+ )*PRIVATE KEY(?: BLOCK)?-----")),
    # 常见的令牌前缀
    ("token-sk", re.compile(r"(?<![A-Za-z0-9])sk-[A-Za-z0-9_\-]{16,}")),
    ("token-github", re.compile(r"(?<![A-Za-z0-9])(?:gh[pousr]_[A-Za-z0-9]{20,}|github_pat_[A-Za-z0-9_]{20,})")),
    ("token-slack", re.compile(r"(?<![A-Za-z0-9])xox[abposr]-[A-Za-z0-9\-]{10,}")),
    ("token-aws", re.compile(r"(?<![A-Za-z0-9])(?:AKIA|ASIA)[0-9A-Z]{16}(?![0-9A-Z])")),
    ("token-gitlab", re.compile(r"(?<![A-Za-z0-9])glpat-[A-Za-z0-9_\-]{20,}")),
    ("token-google", re.compile(r"(?<![A-Za-z0-9])AIza[0-9A-Za-z_\-]{35}")),
    ("token-jwt", re.compile(r"(?<![A-Za-z0-9])eyJ[A-Za-z0-9_\-]{8,}\.eyJ[A-Za-z0-9_\-]{8,}\.[A-Za-z0-9_\-]{8,}")),
    # Orca 的配对链接：等于 Orca 的设备凭据（设计 25 第七节，绝不出现在别处）
    ("orca-pairing", re.compile(r"orca://\S+", re.I)),
    # password=xxx、pwd: xxx：口令后面跟着像值的东西（4 个字符以上，不是 *** 、<占位>、$变量、... 这类）
    ("assignment", re.compile(
        r"(?i)(?<![A-Za-z0-9])(?:password|passwd|pwd|passphrase)\s*[:=]\s*[\"']?(?![*<\[{$]|\.\.\.|x{4})[^\s\"'*]{4,}")),
    # token=…、api_key: "…"：值要 8 个字符以上、不全是数字（「token: 4096」这种讲用量的话不拦）
    ("assignment", re.compile(
        r"(?i)(?<![A-Za-z0-9])(?:token|secret|api[_\-]?key|access[_\-]?key|private[_\-]?key|client[_\-]?secret)"
        r"\s*[:=]\s*[\"']?(?![*<\[{$]|\.\.\.|x{4}|\d+(?![^\s\"',;]))[^\s\"'*]{8,}")),
    ("assignment-zh", re.compile(r"(?:口令|密码|令牌|密钥|秘钥)\s*(?:是|为|:|：|=)\s*[\"'“「]?(?![*<\[{]|\.\.\.)[^\s\"'”」*]{4,}")),
    # URL 里带着用户名和口令：https://user:pass@host
    ("url-credential", re.compile(r"[a-z][a-z0-9+.\-]*://[^\s/:@]+:[^\s/@]{3,}@", re.I)),
)


def findings(text):
    """命中的种类（去重、按规则顺序）。空表示可以发。"""
    text = text or ""
    out = []
    for name, rx in _RULES:
        if name not in out and rx.search(text):
            out.append(name)
    return out


def is_safe(text):
    return not findings(text)
