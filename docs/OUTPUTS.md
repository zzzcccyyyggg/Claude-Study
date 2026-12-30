# 隔离区生成文件后，微信通信区怎样选择收件人

[三区联调](ZONES.md) · [传输校验](XFER.md) · [文件记录和领取确认](CLAIMS.md) · [跨进程示例](../scripts/outputs.py)

工作区有两种文件来源。算力站按请求生成的 ZIP 保留请求与收件人的对应关系。工作区自己写入 `data/transfer/out/` 的文件可能晚于答复出现，通信区还要判断它属于谁。本页演示第二种流程。要比较两种交付方式，可运行[二号站 ZIP 与普通出件联调](ASSISTANT-OUTPUTS.md)。

## 试一次

运行 `python scripts/outputs.py`。脚本在临时目录中构建测试程序，模拟主控收件、进程重启、回复提及文件和两个人同时使用。所有数据在本机生成。也可以在[浏览器面板](PANEL.md)中点击「工作区出件」，再打开「调度状态」检查 `/文件` 和 `/取`。

在 `go run ./cmd/station -offline-zones` 的同一个进程内，逐行发送以下事件。示例内容是两个字节 `ok` 的 Base64 表示。系统时钟只随 `advance` 前进。

```jsonl
{"op":"workspace-output","output":{"action":"put","name":"日报.txt","data":"b2s="}}
{"op":"advance","seconds":10}
{"op":"advance","seconds":10}
{"op":"dispatch-peek"}
```

默认只有一位私聊联系人「主控」。第一次扫描记下文件名、大小、修改时间，第二次确认没有变化。最后一步应得到 `kind=output`、`file.status=queued`、`parts=[]` 和带原始字节的 `attachment`。只读普通答复的 `peek` 不包含独立文件通知。把上一行结果里的 `id` 填到下一组的第一行。

```jsonl
{"op":"verify-delivery","id":"替换为收到的通知编号","delivery":[{"title":"主控","checks":[{"changed":true,"cleared":true}]}]}
{"op":"workspace-output","output":{"action":"list"}}
{"op":"message","message":{"id":"audit","title":"主控","side":"L","text":"/文件"}}
{"op":"message","message":{"id":"get","title":"主控","side":"L","text":"/取 .txt"}}
```

在 `list` 中核对 `sent`。只有 `日报.txt` 符合查询，最后一行会直接返回附件和新的 `receipt`。用相同的媒体观察格式单独确认这次领取。以前一版文件的编号确认，只能更新原回执。覆盖同名文件前应先推进时钟，新内容必须重新通过稳定性检查。

### 按扩展名查找

接着放入另一份文本文件，再发同一条指令。

```jsonl
{"op":"workspace-output","output":{"action":"put","name":"周报.txt","data":"b2s="}}
{"op":"message","message":{"id":"choose","title":"主控","side":"L","text":"/取 .txt"}}
```

现在会得到 `file.reason=ambiguous` 和两份候选，没有附件或回执。发 `/取 周报.txt` 可指定一份。只想看列表时发 `/取`，因为只有一个匹配项时 `/取 .txt` 会直接取件。

从第 18 版事件起，`.txt`、`.zip` 等[支持的扩展名](../wxbridge/outbound_mentions.go)也可作为查询词。匹配时忽略大小写，在当前联系人可见的完整文件名中查找该片段。命中多项时，回复正文只列最近的 10 项。隐藏文件、路径和受限文件不会因这种查询而开放。

## 三个入口

|入口|判断和反馈|
|---|---|
|[自动扫描](POLLING.md)|首次列出的旧文件只作基线。正常时每 10 秒检查一次，每次最多处理 5 个稳定条目。文件已不存在或过大时立即提示，其他下载错误连续 3 次才提示。相同名称和内容仅更新时间不自动重发。|
|[答复提及](MENTIONS.md)|`act` 或后端终答提到 `data/transfer/out/日报.txt` 时可立即取回。先排正文，再排独立通知。超过 3 份只列候选。每位收件人对相同名称和内容有 600 秒去重期。|
|[主动领取](CLAIMS.md)|`/取` 按时间列出最多 10 份。`/取 名称` 依次按原名、小写相等、唯一子串匹配。重名不猜。目录内的文件允许再次领取，原有的站端待领项仍为一次性。|

[活动时段](ACTIVITY.md)从后端确认开始处理时起算，结束后保留 60 秒，前端允许 5 秒的时差。简化的 `act` 在同一时刻起止。自动分发只查私聊。单个私聊联系人默认接收。多人时按文件修改时间查找活跃联系人，没有命中则标为 `unclaimed`。同时命中多人时，分别记录 `ambiguous` 并提示手动领取，通知不带附件字节。

## 模拟故障

在上面的会话中，以下事件先模拟读取目录超时，再清除故障并重新领取。`fault` 会持续生效，直到替换或清除。

```jsonl
{"op":"workspace-output","output":{"action":"fault","fault":"list:timeout"}}
{"op":"message","message":{"id":"timeout","title":"主控","side":"L","text":"/取 日报.txt"}}
{"op":"workspace-output","output":{"action":"fault"}}
{"op":"message","message":{"id":"again","title":"主控","side":"L","text":"/取 日报.txt"}}
```

第二行返回 `file.status=failed` 和 `file.reason=timeout`，不生成附件或回执。最后一行恢复取件。可替换第一行的 `fault` 对比不同阶段。

| `fault` 值 | 模拟的阶段和可观察结果 |
| --- | --- |
| `list` 或 `list:timeout` 等 | 读取出件目录失败。自动扫描按 10、30、60、120、300 秒退避。`list:not-configured` 每 10 秒再查。清除故障不会提前触发扫描。用 `workspace-output list` 查看 `failures` 和 `next_seconds`。 |
| `not-found`、`too-big` | 文件通过稳定性检查后首次下载即终止，提示原联系人手动重试。 |
| `fetch`、`busy`、`full`、`timeout`、`unreachable` 等 | 模拟下载失败。自动扫描前两次为 `retry`，第三次为 `failed`。手动领取会立即说明本次失败原因。 |
| `stage` | 已取回内容，在通信区暂存时失败。没有发出附件，清除后可重新领取。需要确认的 ZIP 可在收到提示后用 `/取` 触发暂存。 |

支持的[传输错误码](../cmd/station/zones_output_fault.go)可以单独使用，也可以加 `list:` 前缀。`list`、`fetch`、`stage` 是独立的模拟选项。未知值和 `list:stage` 会被拒绝。可在仓库根目录运行 `go test ./wxbridge ./cmd/station -run '^TestOutput(Text|Failure)'` 复测提示、归属、故障和补取。

## 使用边界

明确提到的[子目录路径](ASSISTANT-GET-SERIES.md#为什么不能直接领取子目录)只能成为缺件标签，不会被当作出件或下载路径。

- `workspace-output` 是工作区测试事件，无法从聊天文本调用。`seed` 与 `put` 字段相同，用于首次扫描前预置旧文件。直接 `put` 会先为已有目录建立基线。`poll` 在到期时尝试一次。一次大幅度 `advance` 不会补扫中间的时间点。`list` 只读元数据。
- 会话暂停不消耗下载重试次数。暂停文件通道会保留文件回执，文字回执可以继续。
- 每个通信区配属有独立的临时目录。第 19 版允许最多 64 个名字，当前文件合计最多 25 MiB。`seed` 和 `put` 的 `data` 传入文件本身的 Base64 编码，不读取外部路径。保存会话时还受[大文件历史额度](STORE.md#普通出件的容量)限制。
- 文件能放进目录后，还要通过发送检查。图片最多 10 MiB，其他文件最多 20 MiB。超过相应上限的可识别文件标为 `held`。例如 20 MiB 的合规文本可正常发送，多 1 字节时仅提示文件太大。下载前重新检查会话、文件权限和内容摘要。撤销联系人后再加回不会恢复旧授权。
- 通知队列最多 256 项，暂存附件合计最多 20 MiB。没有空位时，自动扫描会等待。仍有通知位置但附件空间不足时，需要发送附件的自动出件会提示暂存失败，可由原联系人发 `/取 文件名` 补取。只需发文字的确认提示和拦截提示仍可排队。见[容量测试](../cmd/station/zones_output_capacity_test.go)。
- 原版按共享目录查找。这里的手动领取和提及范围收窄到有权查看该条目的联系人。无归属文件不会交给以后新加的人。不同通信区即使共享工作区也不能互取。离线快照仍可能含明文和附件。
- 浏览器只允许固定名称和格式的演示数据。实际微信画面、跨机传输、真实的目录监听与远端权限未验证。测试见[目录与授权](../cmd/station/zones_output_test.go)和[后端终答](../cmd/station/zones_output_mentions_test.go)。
