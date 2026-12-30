# 群聊读写诊断

在 `station -offline-zones` 中用 `diagnose` 检查合成观测。`diagnostic.group` 接受一个群名和至少一项 `read`、`at`、`card`、`send`。每项使用自己的画面和观察值。程序仅读取请求，不连接微信、点击头像、操作剪贴板或实际发言。

## 复测一次复制重试

以下一行可直接输入离线会话。第一行是发话人名字，后两行是正文。第一次复制未拿到内容，最后一行的复制结果由 `retry` 给出。

```jsonl
{"op":"diagnose","diagnostic":{"group":{"group":"测试群","at":{"self":"助手","bubbles":[{"side":"L","text":"甲\n@助手 提问\n下一行","lines":[{"text":"甲","x0":10,"x1":30,"y0":10,"y1":20},{"text":"@助手 提问","x0":20,"x1":120,"y0":25,"y1":45},{"text":"下一行","x0":20,"x1":80,"y0":50,"y1":70}]}],"retry":"@助手\u2005提问","list":[{"text":"测试群","x0":50,"x1":150,"y0":80,"y1":100},{"text":"[有人@我]","x0":50,"x1":150,"y0":110,"y1":130}]}}}}
```

返回 `action=diagnostic`。在 `group` 中可核对以下结果。

- `copyAttempts` 为 `[[60,35],[50,60]]`。拆出昵称后，第一次取正文首行，重试取末行。
- `at.bubbleLines=2`，`at.copyAnchor="last"`。`at.copyForm.separator=[8197]` 表示 U+2005，`at.copyShape` 只包含字符类别和码点。
- `at.listWords` 为 `["有人@我","["]`。没有提供红点像素，`at.redBadgePixels=0`。列表提示和红点分别判断。
- 若加上 `"copied":""`，空字符串也算拿到了复制结果。此时只有一次观察，`copyAnchor` 为 `first`，`copyForm.found` 为 `false`。

## 四项观测

| 输入 | 读取方式 | 返回内容 |
| --- | --- | --- |
| `read` | `initial` 是打开时的标题，`reread` 是第二次核对，`title` 是统计时的标题。前两项省略时沿用 `title`。`names` 用中英文逗号、顿号、分号或换行拆分。`lines` 传 OCR 行，`bubbles` 传另一次读到的气泡 | 首次未认对时标记 `manualSelection`。`read.titleOk` 对应第二次，`titleHasCount`、`memberCount`、`titleMatchesGroup` 对应最后一次。少于三条气泡或六行文字时标记 `sparse` |
| `at` | 在 `bubbles` 中拆分左侧昵称，取最后一个同时含 `@` 和 `self` 的候选。`copied` 缺失或为 `null`，且正文多于一行才看 `retry`。`manual=true` 模拟自动切换到私聊失败后手动切开 | 分别检查 OCR 中的分隔、复制内容中是否紧跟昵称、首个 `@` 后最多 16 个字符的形状。允许人工填 `muted` 为“是”或“否” |
| `card` | 取最后一个左侧气泡，`left` 为消息区左边界。`lines` 是资料卡 OCR，`known` 是合成微信号。缺少左侧气泡则拒绝 | `cardAnchor` 是模拟点击坐标。`words` 只给固定词。`wxidReadable` 为 `exact`、`one-off`、`none` 或未提供微信号时的 `null` |
| `send` | 传非空 `who` 与 `confirm="y"` 或 `"Y"`。`changed` 表示观测到画面变化，`real` 表示手机端人工判断 | `confirmedOnScreen` 与 `realMention` 独立。后者只记录“真”“普通”“不确定”，其他答案记为 `null`。没有确认时整个请求被拒绝 |

例如可在同一请求中核对标题变化、同名昵称、资料卡与模拟发送。

```jsonl
{"op":"diagnose","diagnostic":{"group":{"group":"测试群","read":{"initial":"其他","reread":"测试群(3)","title":"测试群（4）","names":"甲，乙","lines":[{"text":"甲","x0":8,"x1":20,"y0":10,"y1":20}],"duplicate":"甲","after":[{"text":"甲"},{"text":"甲"}],"remark":"群昵称"},"card":{"known":"demo_123","bubbles":[{"side":"L","x0":70,"y0":100}],"lines":[{"text":"微信号：demo_124"}]},"send":{"who":"甲","confirm":"y","changed":true,"real":"普通"}}}}
```

首次选群需要人工确认，随后认对群，最后读到 4 人。`read.duplicateName` 为 `{"before":1,"hits":2}`。资料卡差一个字符，模拟发出后人工判断为普通文字。**看到画面变化无法证明对方收到提醒**。诊断结果不能替代[群消息来源和成员判定](ASSISTANT-MESSAGES.md)。

## 如何读数字

- `labels` 按输入顺序用“成员1”等序号。`hits` 按标题规则允许部分 OCR 误差，`exact` 要求去掉两端空白后逐字匹配，`merged` 统计含该名字却没被独立识别的行。`heightRatio` 把命中行的平均高度除以所有正行高的中位数，`xOffset` 是相对最左行的平均偏移取整数。`duplicate` 选定要重读的昵称，`after` 提供改名后的行。重复输入的名字各自保留序号，改名前命中数按同名项相加。
- `at.list` 取最先匹配群名的一行，以行高为单位，从上方一行到下方三行查固定提示词。`origin` 是列表图左上角的绝对坐标。`pixels` 按绝对坐标提供稀疏像素 `{"x":18,"y":85,"r":201,"g":129,"b":129}`，省略的像素为黑色。名字左侧、上方一行至下方两行范围内，红通道大于 200，绿、蓝均小于 130 的像素达到 12 个才提示有红点。
- 资料卡逐行去空白并转为小写，提取至少四个字符的英文字母、数字、下划线和连字符组合。优先完全一致，其次长度相同且仅差一个字符。资料卡必须同时有“微信号”类别词和精确命中才在 `rows` 显示“通过”。
- `rows` 保留汇总顺序，`verdicts` 使用原判定文字并将人名替换为序号或“小号”。提示中的截图路径只作原文展示。不会生成截图、保存 OCR 原文、回显群名、微信号或消息正文。字符形状保留标点和其他符号的码点，请仅用合成数据。

## 验收边界

```sh
go test -count=1 -run '^TestGroupDiag' ./wxbridge
```

[六项公开测试](../wxbridge/groupdiag_test.go)检查三次标题观察、同名计数、复制重试、红点阈值、资料卡、发送确认、匿名输出和输入限制。每组最多 64 个名字，每帧最多 512 个气泡，每组行数组最多 1,024 项，红点像素最多 16,384 个且坐标不得重复。输入样本超限或坐标框反向时拒绝。

另以留存的群聊诊断原函数做 803 组离线对照。752 份报告一致，51 组双方拒绝。比较包含匿名判定、汇总行、点击与复制位置，不含时间戳。桌面读数、可复制原文、联系人切换成败和手机端确认均来自内存样本。未验证真实桌面、名册文件选择、OCR 模型或客户端送达。
