# 微信通信区的离线消息路由

[返回首页](../README.md) · [输入和结果](../wxbridge/bridge.go) · [文字规则](../wxbridge/text.go) · [指令与会话](../wxbridge/route.go) · [附件](../wxbridge/files.go)

本模块接收已选中会话的合成事件。它能判断一条消息该发给哪个助手、是否需要私聊确认、哪些附件属于同一批。所有输出都是调用者可检查的数据。程序不接触聊天客户端、剪贴板和真实聊天记录，不连接网络，也不会执行消息中的命令。

在仓库根目录执行 `go test -count=1 ./wxbridge`。无需账号、模型或其他程序。

## 一次私聊和一次群聊

以下代码可放在导入了 `time` 和 `wscompute/wxbridge` 的 Go 函数中。

```go
b, err := wxbridge.New(wxbridge.Config{
    Contacts: []wxbridge.Contact{{Name: "主控", Default: "claude"}},
    Groups: []wxbridge.Group{{
        Name: "项目组", Self: "助手", Members: []string{"张三"}, Target: "codex",
    }},
})
if err != nil {
    panic(err)
}
now := time.Unix(1700000000, 0)
private := b.Handle(now, wxbridge.Event{
    ID: "a1", Side: "L", Title: "主控", Text: "@codex 检查结果",
})
group := b.Handle(now, wxbridge.Event{
    ID: "g1", Side: "L", Title: "项目组(3)", Sender: "张三", Text: "@助手 整理摘要",
})
```

|返回值|Action|Peer|Thread|Body|
|---|---|---|---|---|
|`private`|forward|主控|ext-codex|检查结果|
|`group`|forward|项目组|ext-codex-g1|张三：整理摘要|

同一助手在两个会话中使用独立线程。首个私聊没有编号后缀，第二个用 `-2`，群从 `-g1` 开始。可用 `NewFromControl(raw)` 直接解析工作区的 `ControlJSON`。对已有桥调用 `ReloadControl(raw)` 时，相同名称的编号保持稳定。已删除对象的编号不转让。改变默认助手后使用新默认值，临时模型选择在重新加载时清除。撤去成员资格会取消该成员尚未确认的消息。

## 如何消费一次返回

先按顺序处理 `Result.Before` 中已结束的附件批次，再处理此次 `Result`。只有 `forward` 承载可提交的助手请求。`Peer` 是请求归属，`Sender` 是群成员的名单姓名。有 `Reply` 时按 `ReplyTo` 区分答复对象。主控确认一条群消息时，会同时产生面向群助手的 `forward` 和给主控的说明。

以上是桥接包的返回值。通过三区站端接入时，[OCR 确认通知](ASSISTANT-MESSAGES.md#谁来确认识别结果)由站端排队。按 `dispatch-peek` 返回的收件人和编号投递，避免把 `message` 的即时说明再发一次。群任务只有实际受理后才会向主控报告成功。

第 25 版起，私聊命令、切换目标、群内禁用命令和不支持的内容等[文字回复](ASSISTANT-COMMAND-REPLY.md)也进入待发队列。读取 `dispatch-peek` 得到 `action=notice`、`kind=reply`，按通知自身的 `id` 确认。`/暂停` 只给即时反馈，`/继续` 的回复会排队。OCR、任务排满和断连各用原有通知，避免重复投递。

第 26 版起，私聊图片首次未复制到时会[重试一次](ASSISTANT-MEDIA-ARCHIVE.md)。若第二次仍取不到，仅提示原联系人重发，图片 OCR 不作为正文。

|Action|处理方式|
|---|---|
|`forward`|使用 `Thread`、`Agent`、`Model`、`Effort`、`Body` 和 `Attachments`。下游仍需独立核对当前工作区归属及权限。|
|`reply`|本地提示、模式切换或确认请求。只有一段提示文字，不能当作助手输入。|
|`retry`|文字副本与识别结果冲突。用相同事件 ID 提交第二份证据并设 `Retried: true`。|
|`buffer`|附件或说明仍在等待更多内容。用调用方提供的时间驱动 `Flush`。|
|`command`|表示 `status`、`stop`、`get` 或 `files` 请求。调用方可以用受控的模拟对象处理，`Arg` 只作数据。|
|`drop`|依据 `Reason` 判断重复、非名单、人工模式、限速等情况。|

## 消息规则

- `Side` 为 `L` 才接收。私聊标题和带人数的群标题分开匹配。标题去掉首尾符号、空白和常见时间标记。精确匹配优先，非 ASCII 标题允许少量同长度误识别。模糊候选超过一个时丢弃。多个标题行精确命中不同联系人时，OCR 候选按名单顺序选第一个。`HandleSelected` 和 `ObserveSelected` 另查完整会话名，拒绝多行歧义。群发言人只做空白、大小写及常用全角字符规整，保留首尾符号，禁止模糊匹配。
- 合成的 `Text` 表示已核对的文字。测试多来源时改用 `OCR`、`Copied`、`Notified`。复制文本与识别文字相似度至少 85% 时采用复制文本，最多 8 个字符时允许 1 处差异。截断通知不能自动采用。只有 OCR 的普通请求进入 10 分钟确认期，每位私聊联系人保留最新一条。
- 核对复制文本、通知和历史气泡时，带圈数字 0 到 50、带圈拉丁字母与常见拉丁连字按展开形式比较。例如 `工作ﬂow①` 与 `工作flow1` 能对齐。交付正文保留选定来源中的原字符。这些展开规则不作用于联系人、群名、成员名或指令。`HandleSelected` 和 `ObserveSelected` 仍要求精确匹配选中会话。
- [文字清理](../wxbridge/text.go) 在比较复制文字、通知和交付正文时共用 185 个表情标签。按大小写精确匹配，保留 `[OK]`、`[WIP]` 和数组下标。私聊默认去掉引文，启用 `InlineQuotes` 时只在识别出作者前缀后移除末尾的右引号。没有作者的引文保留原标点。群聊始终丢弃引文。
- 群聊需成员在名单中且本人正文提到 `@助手`。引文、附件和管理命令不会成为群助手请求。每位成员在同一个群的滑动 60 秒内最多处理 3 条，超额提示每分钟最多一次。群 OCR 待确认内容只告知第一个私聊联系人。没有私聊管理员时直接丢弃。
- 私聊 `@目标` 和 `/新 目标` 可以切换助手，`//` 将首个斜杠作为转义。`/模型` 调整会话选项，`SetBusy` 可模拟目标正在工作。`/停 群名`、`/状态 群名` 只允许指定名单中的群。人工模式只接受私聊 `/继续` 或 `/resume`。管理端 `SetMode(mode, seq)` 拒绝重复或过时的序号。
- [查询或停止群队列](TERMINAL.md#查询与停止)时，离线模拟助手接受本通信区所有已登记私聊联系人的明确群名。结果只回原私聊。外部 CLI 仍限主控，群 OCR 确认和告警也只给主控。
- `Handle` 处理已知为新的单条事件。可选 `ID` 在各会话内部记住最近 50 个编号。无 ID 时不按正文去重，连续发送相同正文可能是两条不同消息。已有一屏合成气泡时，可用 [Observe](../wxbridge/seen.go) 对齐最多 50 条历史，首次只记录，不重放历史。丢失对齐后私聊仅提醒可能遗漏，群聊只检查旧记录中没有的候选。

## 附件与说明的时序

给 `Event.Attachment` 传入 `&wxbridge.Attachment{Name: "报告.txt", Data: []byte("合成内容")}`。文件名只是标签，程序只读取传入的字节。先交附件，再发 `@codex 检查报告`，最后一次文字到达 4 秒后调用 `b.Flush(now, false)`，可取得一份包含 `检查报告 data/transfer/in/报告.txt` 和文件字节的结果。Claude 的同类引用保留 `@`。

普通文字立即交付。附件到达后等待 10 秒，若有说明则从最后一条说明起再等 3 秒。计时刚好到达这两个边界时仍可合并。一批最多等 60 秒，最多 5 份附件，超过后分批。模型选择、状态等管理请求会先交出旧批次。手动模式和工作区未连接时 `Flush` 不交付。

[三区联调的入站流程](INBOUND.md)支持 WebP、GB18030 文本和即时上传。以下是未设置 `Intake` 时的独立快照模式。

支持 UTF-8 或 GB18030 文本、PDF、PNG、JPEG、GIF、WebP、ZIP 与根据目录结构识别的 Office 文件。单文件上限 20 MiB，图片上限 10 MiB 和 5000 万像素。禁止路径分隔符，按类型核对扩展名。重名且内容不同时追加 `-2` 到 `-9`。静态 PNG 重新编码，静态 JPEG 和 WebP 保留压缩数据，GIF 保留原始字节。压缩包只读取目录，不提取成员。

## 工作区文件回传审批

[出站策略](../wxbridge/outbound.go) 使用独立的内存发件箱。每个合成工作区建立一个 `NewOutbound(auto)`，由调用者先校验该工作区与接收人的对应关系。桥中的人工模式和发件箱的自动投递开关是两项独立设置。

|调用|作用|
|---|---|
|`box.Check(now, peer, how, file)`|检查单份 `Attachment`。来源 `how` 为自动发现 `auto`、答复提及 `mention` 或本人明确请求 `get`。|
|`box.Get(now, peer, want, files)`|处理 `/取 文件名`。先按名称精确匹配，再忽略大小写，最后允许唯一的子串匹配。空条件或多个候选时只返回列表，按输入次序最多列 10 份。|
|`box.Mentions(now, peer, text, files)`|从合成答复里匹配 `out/` 引用，允许百分号编码和折行。单条答复提到超过 3 份已有文件时只返回列表。|
|`box.Take(now, peer, id)`|一次性取走已排队的字节副本。接收人不符、已到期或已撤销时返回失败。|
|`box.Cancel(peer, id)`、`box.Revoke(peer)`|撤销单个暂存项，或清理指定接收人尚未领取的全部副本。两项均为离线模拟事件，与聊天里的 `/取消` 分开。|

**出站文件的明确领取动作是 `/取 文件名`。** ZIP、DOCX、XLSX、PPTX 和关闭自动投递时的文件，首次发现只产生 `offered` 提示，没有可提取的字节。调用 `Get` 时应重新提供当前工作区的快照。即使先前提示过，仍需通过名称、格式和内容检查。`/确认` 消费的是待核对文字。

可以用合成内容复现关闭自动投递后的两步操作。

```go
box := wxbridge.NewOutbound(false)
file := wxbridge.Attachment{Name: "报告.txt", Data: []byte("合成文字")}
offer := box.Check(now, "主控", "auto", file)
if offer.Status == "offered" {
    // 模拟主控私聊发出 /取 报告.txt
    d := box.Get(now, "主控", "报告.txt", []wxbridge.Attachment{file})
    if d.Status == "queued" {
        result, ok := box.Take(now, "主控", d.ID)
        if !ok || string(result.Data) != "合成文字" {
            panic("文件核对失败")
        }
    }
}
```

[类型与内容检查](../wxbridge/outbound_policy.go) 对可疑文件名、格式不符、超限、空文件和疑似敏感文字返回 `held`。整个文件都不入队，也不记录命中片段。图片上限 10 MiB，其他文件上限 20 MiB。出站 WebP 仅比对文件头，GIF 按普通文件交付。重复、来源无效或候选不唯一会得到 `drop`。仅 `queued` 提供可领取的 `ID`，它只在对应发件箱内有意义。

自动发现对最近 500 条记录按文件名和内容摘要去重。[答复提及](../wxbridge/outbound_mentions.go) 按接收人、文件名和内容摘要，在 10 分钟内抑制重复，最多保留每人 100 条。暂存副本超过 24 小时后清理。调用 `Check`、`Take` 或 `Expire(now)` 驱动时间，无需后台线程。这两个时间都不代表领取提示的审批有效期。

## 验证边界

所有会话、编号和去重记录都保存在内存中，重建对象后不会自动恢复。没有实现真实桌面采集、自动选窗、消息发送或外部文件传输。出站策略不会读取真实目录、解析复杂文档正文或判定实际收件人身份。屏幕历史和发送检查仍将非相同内容的模糊比较限制在 4096 个字符内。[收件来源判断](ASSISTANT-MESSAGES.md)另行处理长文本。文字比较采用 [Unicode 15.0 NFKC](UNICODE.md)。静态 WebP 入件会执行[解码检查](PICTURE.md)。附件先判 UTF-8，再按严格的 [GB18030](GB18030.md) 规则解码，持久化前也检查解码后的文本。JPEG 重新编码不保证与其他编码器字节相同，文件类型核对也不能证明文件内容安全。

[路由测试](../wxbridge/bridge_test.go) · [文字清理测试](../wxbridge/text_test.go) · [附件与气泡测试](../wxbridge/files_test.go) · [名单变化测试](../wxbridge/roster_test.go) · [出站审批测试](../wxbridge/outbound_test.go)
