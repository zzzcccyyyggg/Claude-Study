"""一组固定样本：先由诊断发给大号，大号再逐条转发回小号，诊断再逐条核对。
每条以 Tnn 开头，人和程序都好认。不放真实路径、账号、地址。"""

SAMPLES = [
    ("T01", "T01 你好，这是一条中文测试消息。"),
    ("T02", "T02 Hello, this is an English test message."),
    ("T03", "T03 混排 mixed 文本 with 数字 12345 和标点！？"),
    ("T04", "T04 路径 /home/user/project/src/main.py"),
    ("T05", 'T05 git commit -m "fix: 修复登录问题"'),
    ("T06", "T06 echo \"$(date +%F) $HOME\" | grep -v '^#'"),
    ("T07", "T07 第一行\n第二行 second line\n第三行 3"),
    ("T08", "T08 def f(x):\n    return x * 2  # 缩进四个空格"),
    ("T09", "T09 URL https://example.com/a?b=1&c=2"),
    ("T10", "T10 特殊符号 <>{}[]()~`@#%^&*_+=|\\"),
    ("T11", "T11 l1 O0 I| 易混字符 rn m vv w"),
    ("T12", "T12 全角：，。；“引号”（括号）——破折号"),
]


def all_samples(only=None):
    items = [{"id": i, "text": t} for i, t in SAMPLES]
    if only:
        wanted = {x.strip().upper() for x in only.split(",") if x.strip()}
        items = [s for s in items if s["id"] in wanted]
    return items
