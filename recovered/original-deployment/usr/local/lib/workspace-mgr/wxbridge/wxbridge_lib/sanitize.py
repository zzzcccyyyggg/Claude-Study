"""判定与清洗层：去掉微信特有的格式（设计 23 第 4.3 节）。纯函数，好测。

智能体收到的必须是你的原话，不加任何前缀后缀，也不能带出微信的痕迹：
- 表情代码 `[微笑]`、`[Smile]` 等：按下面的表情表删掉（表里没有的方括号内容一律不动，`arr[0]`、`[WIP]` 都原样留着）；
- 引用回复（被引用的内容 + 一行 `- - - - -` 分隔线 + 你写的话）：只留你写的那部分；配置成 inline 时改写成
  「上一条你说的：……」放在前面；
- `[图片]`、`[文件]`、`[语音]` 这类占位：整条不转发，回「暂不支持」；
- 全角空格、不换行空格、零宽字符、`\r\n`：规范化。行首的缩进（代码）不动。

表情表随代码维护：真机上右键复制到的表情代码如果不在表里，补进来（D0 的 12 条样本里没有表情，还没在真机上核对过）。
有意不收：`[OK]`、`[666]`、`[NO]` 这类和普通文字分不开的（`[OK] 测试通过` 是常见的日志写法），宁可留在原话里。"""
import re

from .common import norm

# 微信内置的表情（简体中文界面）。只收中文名，英文界面的另见 EMOJI_EN
EMOJI_ZH = (
    "微笑 撇嘴 色 发呆 得意 流泪 害羞 闭嘴 睡 大哭 尴尬 发怒 调皮 呲牙 惊讶 难过 囧 抓狂 吐 偷笑 愉快 白眼 傲慢 困 惊恐 "
    "憨笑 悠闲 咒骂 疑问 嘘 晕 衰 骷髅 敲打 再见 擦汗 抠鼻 鼓掌 坏笑 右哼哼 左哼哼 鄙视 委屈 快哭了 阴险 亲亲 可怜 "
    "笑脸 生病 脸红 破涕为笑 恐惧 失望 无语 嘿哈 捂脸 奸笑 机智 皱眉 耶 吃瓜 加油 汗 天啊 社会社会 旺柴 好的 打脸 哇 "
    "翻白眼 让我看看 叹气 苦涩 裂开 嘴唇 爱心 心碎 拥抱 强 弱 握手 胜利 抱拳 勾引 拳头 合十 啤酒 咖啡 蛋糕 玫瑰 凋谢 "
    "菜刀 炸弹 便便 月亮 太阳 庆祝 礼物 红包 發 福 烟花 爆竹 猪头 跳跳 发抖 转圈 西瓜 篮球 乒乓 饭 瓢虫 足球 闪电 "
    "刀 差劲 爱你 不要 害怕 哈欠 饥饿 流汗 奋斗 糗大了 吓 嘿嘿"
).split()

# 英文界面的表情名。只收不像普通单词、方括号里不大会正常出现的（OK、NO、Wow、Heart、Party 之类不收）
EMOJI_EN = (
    "Smile Grimace Drool Scowl CoolGuy Sob Shy Silent Sleep Cry Awkward Angry Tongue Grin Surprise Frown Blush Scream "
    "Puke Chuckle Joyful Slight Smug Drowsy Panic Laugh Commando Scold Shocked Shhh Dizzy Toasted Speechless NosePick "
    "TearingUp Sly Whimper Facepalm Smirk Concerned Yeah! Onlooker GoForIt Sweats OMG Respect Doge NoProb MyBad "
    "KeepFighting LetDown Sigh Worship ThumbsUp ThumbsDown BrokenHeart Bah！L Bah！R Pooh-pooh"
).split()

_EMOJI = re.compile(r"\[(?:%s)\]" % "|".join(re.escape(e) for e in sorted(set(EMOJI_ZH + EMOJI_EN), key=len, reverse=True)))

# 整条只有一个占位、什么文字都没有：图片、文件、语音这类，暂不支持（第三期才考虑文件，设计 23 第 4.3 节第 4 条）
PLACEHOLDERS = frozenset(
    "图片 文件 语音 视频 动画表情 表情 链接 位置 名片 聊天记录 小程序 视频号 音乐 转账 红包 语音通话 视频通话".split()
    + ["Photo", "Image", "File", "Voice", "Video", "Sticker", "Link", "Location", "Contact Card", "Chat History",
       "Mini Program", "Transfer", "Red Packet", "Voice Call", "Video Call"]
)
_PLACEHOLDER = re.compile(r"^\[([^\[\]\n]{1,12})\]$")

# 引用回复的分隔线：「- - - - - - -」（减号和空格交替，至少 4 个减号），独占一行
_QUOTE_RULE = re.compile(r"^\s*(?:-\s+){3,}-\s*$")
# 被引用的那一段的样子：「名字：内容」，有时没有书名号
_QUOTE_HEAD = re.compile(r"^「?(?P<who>[^：:\n]{1,20})[：:](?P<body>.*?)」?$", re.S)

_SPACES = str.maketrans({"　": " ", " ": " ", " ": " ", " ": " ", " ": " "})


def strip_emoji(text):
    """删掉表情表里的代码。表里没有的方括号不动。"""
    return _EMOJI.sub("", text or "")


def normalize(text):
    """统一换行、去零宽字符、全角空格和不换行空格变成普通空格；每行去掉行尾空白、整体去掉首尾空行。行首缩进保留。"""
    return norm((text or "").translate(_SPACES)) or ""


def split_quote(text):
    """(你写的话, 被引用的内容)。没有引用格式时被引用的是 None。

    分隔线以最后一条为准：被引用的那段里自己也可能带着一条（引用一条引用回复）。"""
    lines = text.split("\n")
    for i in range(len(lines) - 1, -1, -1):
        if _QUOTE_RULE.match(lines[i]):
            quoted = "\n".join(lines[:i]).strip()
            own = "\n".join(lines[i + 1:])
            return own, (quoted or None)
    return text, None


def clean(text, quote="drop"):
    """返回 {"status": "ok" | "empty" | "unsupported", "text": 清洗后的原话, "quoted": 有没有引用}。

    quote：drop（默认，被引用的内容丢掉）或 inline（改写成「上一条你说的：……」放在前面）。
    status 不是 ok 时 text 是空串，调用方回固定的话，不往下走。"""
    text = normalize(text)
    m = _PLACEHOLDER.match(text)
    if m and m.group(1).strip() in PLACEHOLDERS:
        return {"status": "unsupported", "text": "", "quoted": False}
    own, quoted = split_quote(text)
    own = normalize(strip_emoji(own))
    if not own:
        return {"status": "empty", "text": "", "quoted": quoted is not None}
    if quoted is not None and quote == "inline":
        m = _QUOTE_HEAD.match(quoted)
        body = normalize(strip_emoji(m.group("body") if m else quoted))
        if body:
            own = "上一条你说的：" + body + "\n" + own
    return {"status": "ok", "text": own, "quoted": quoted is not None}
