# 从两屏合成文本中提取助手答复

[提取入口](../orca/screen.go) · [段落与工具记录](../orca/screen_words.go) · [敏感信息检查](../orca/screen_redact.go) · [边界测试](../orca/screen_test.go)

下面的例子只使用内存里的行文本。调用方提供已绑定的智能体、这一轮实际送出的正文，以及模拟后端进入空闲时的累计等待时长。

```go
before := []string{"› Ask Codex to do anything", "90% context left"}
after := []string{
    "› 进度",
    "• Explored",
    "  └ List demo",
    "• 已完成。",
    "  共两个文件。",
    "─ Worked for 3s",
    "› Ask Codex to do anything",
    "90% context left",
}
text, ready := orca.CollectScreen(before, after, "进度", "codex", 3*time.Second)
// ready 为 true，text 为 "已完成。\n共两个文件。"
```

## 判断顺序

1. `ScreenLooksLikeAgent(agent, lines)` 在最后 15 个非空行查找 Claude 或 Codex 的界面特征。未知智能体返回 false。`ScreenAsksHuman(lines)` 识别信任、更新和命令确认等提示。两者独立返回判断。上层应暂停需要人工处理的交互。
2. `ExtractScreen(before, after, sent, agent)` 倒序查找带提示符的回显，优先于答复中重复出现的提问。首行比较取前 40 个字符，回显截短后至少 6 个字符可反向匹配。后续多行回显逐行跳过。回显滚出屏幕时按出现次数抵消旧行，保留新行顺序。
3. 过滤界面边框、状态栏、进度提示和工具记录。顶格圆点开始一段，续行保留列表和代码的相对缩进。某些容易与正文混淆的英文动词，只有后续出现对应的结果标记才会被识别为工具动作。
4. `CollectScreen` 在空闲且答复为空、累计不足 30 秒时返回 `("", false)`。调用方保留请求，等下次观测。达到 30 秒后返回 `("", true)`，交给 [Split](../orca/reply.go) 生成无可读内容的占位提示。收到非空正文后可立即处理。
5. `ScreenSensitive` 在删除生成过程文字、截断和分段之前检查完整答复。命中会使 `CollectScreen` 只返回一条固定提示。未命中时，过滤匹配的生成过程和本地保存路径。这里不会访问路径、写入隔离文件或投递到真实客户端。

## 验证范围

在仓库根目录执行 `go test -count=1 ./orca -run '^TestScreen'`。公开测试使用合成屏幕，可独立运行。另一次本地对照使用了 439 组输入，比较界面与人机确认判断、提取正文、敏感标记、显示文字和空闲等待决策。全部一致。原部署和私有对照工具未放入本仓库。

这里的屏幕是已经解码的文本行。接口不读取真实终端，也不响应确认或生成按键。回显比较覆盖全角 ASCII、大小写、零宽字符和空白。由于没有引入外部 Unicode 规范化库，某些兼容字符和非英文正则词界可能与参考实现不同。`ExtractScreen` 保留原始答复，可能包含敏感文字。联调应使用合成输入并将 `CollectScreen` 的结果交给队列。
