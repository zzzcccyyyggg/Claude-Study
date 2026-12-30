# 接收入站附件

## 从合成私聊到算力结果

在仓库根目录运行 `python scripts/inbound.py`，会核对两份同名文件、三次进程重启、说明合并、助手接收、本机打包与 ZIP 内容。运行 `python scripts/chunks.py` 可把一份超过 8 MiB 的合成文件交给算力站，核对分块顺序和最终摘要。两项测试均使用临时目录。

也可以按[三部分联调](ZONES.md)启动 `-offline-zones`，逐行送入以下事件。`data` 是 Base64。`ready_ms` 从开始取件算起，时间在进程内推进。

```jsonl
{"op":"message","message":{"id":"p1","title":"主控","side":"L","fetch":{"kind":"file","name":"日报.txt","data":"YWJj","ready_ms":19999}}}
{"op":"message","message":{"id":"p2","title":"主控","side":"L","fetch":{"kind":"file","name":"日报.txt","data":"ZGVm"}}}
{"op":"message","message":{"id":"note","title":"主控","side":"L","text":"@codex 请打包"}}
{"op":"advance","seconds":4}
```

第一行应返回 `action=buffer`，其中 `inbound.polls=21`、`elapsed_ms=20000`、`attempts=1`。第二行应显示 `日报-2.txt` 和 `attempts=2`。第四行的 `items` 只有一个请求，包含两个 `data/transfer/in/` 引用。取出 `id` 交给[隔离区助手](ASSISTANT.md)。[完整示例](../scripts/inbound.py)还会检查领取权限和送达回执。

### 无需 Python 的打包示例

从默认配属的全新进程开始，把以下十行接在上面四行之后，合成输入应得到一个真实生成的 ZIP 和一条待领提示。下面的请求编号仅适用于新进程中的首次会话。确认提示后，`/取` 列出站端本次生成的文件。最后一行 `pending` 和 `notices` 均应为零。带文件名的领取及压缩包内容验证见脚本。

```jsonl
{"op":"assistant","assistant":{}}
{"op":"dispatch-peek"}
{"op":"ack","id":"notice-req-000000000002-1"}
{"op":"compute","id":"req-000000000002","task":"ZIP打包"}
{"op":"assistant","id":"req-000000000002","assistant":{"use_result":true}}
{"op":"advance","seconds":3}
{"op":"dispatch-peek"}
{"op":"ack","id":"out-000000000003"}
{"op":"message","message":{"id":"q","title":"主控","side":"L","text":"/取"}}
{"op":"status"}
```

### 哪一步算收到

1. 私聊先核对联系人、方向和状态。可以用 `message.fetch`、`tick.screen.rows[i].fetch` 或 `panel.evidence[i].fetch` 提供取件证据。屏幕事件先经过基线和重复检测。群聊附件、混合文字与文件的证据都不能直接进入此流程。
2. 取到字节才递增序号。[类型和命名](FILEGUARD.md)检查完成后，按需[处理图片](PICTURE.md)，再通过[文件通道](XFER.md)写入当前配属的独立收件目录。上传确认后立即记入私聊的 `/文件` 记录。上传失败时保留既有批次，错误提示不带原名或文件内容。
3. 上传完成后开始等 10 秒。说明文字按观察时间计，最后一句后再等 3 秒。刚好到达边界仍可合并。第六个附件另起一批。未读画面可暂缓一般到期，满 60 秒结束等待。相同内容同名的重复引用保留在提示词中，站端只取一份输入。
4. 转发前复核文件授权和暂存字节。关闭文件通道后不能靠已有批次绕过授权。新进程从合成事件重建临时磁盘目录和未结束的批次。记录版本 4 以前的附件仍按当时的时序回放。恢复时不会重新执行已记录的算力任务。

`attachment` 仍可传现成字节，关闭文件通道时兼容旧调用方的 `drop/file-link`。`fetch` 提供延迟及故障证据，关闭通道时会收到 `not-configured` 提示。浏览器示例只使用现成快照，未提供真实微信目录访问。合成标签最长 1,024 字节。标签可以配合 OCR，但不能把 `copied` 或 `notified` 和 `attachment` 填在同一气泡里。即使文件已交给隔离区，站端的共享目录仍会拒绝 Windows 设备名（如 `CON.txt`）及同批仅大小写不同的文件名。此时请换名重发。

## 取件函数

私聊媒体气泡尚未拿到复制结果时，可先[等待 1.5 秒、再复制一次](ASSISTANT-MEDIA-ARCHIVE.md#如何提供复制观察)。已经提供取件故障或损坏文件时，按下方取件规则处理。

`wxbridge.Fetch` 只模拟取得一份附件字节。输入只有合成标签、相对时间、字节和故障类型。不会读取主机文件或剪贴板，也不实际等待。上层仍要独立核对授权、文件类型、大小、内容和上传结果。

```go
got, err := wxbridge.Fetch(wxbridge.FetchInput{
    Kind: "file", Name: "例子.txt", Data: []byte("ok"), ReadyMS: 1250,
}, true)
if err != nil {
    panic(err)
}
// got.Polls == 3
// got.ElapsedMS == 2000
```

## 可读时间

- `configured=false` 时返回 `not-configured`，不轮询。
- `kind=file` 在第 0 毫秒先查一次，随后每隔 1000 毫秒再查。`ready_ms=20000` 能在第 21 次取到。更晚才可读则返回 `not-downloaded`，耗时仍为 20000 毫秒。
- `data=null` 或省略表示文件尚未出现。`data=""` 是已下载的空文件，交给文件检查阶段判断 `empty`。JSON 中非空字节按 Base64 表示。
- `kind=image` 直接取得字节，不轮询，不使用原名。空内容返回 `not-fetched`。后续由图片处理阶段判断有效性。
- `error` 用于未知类型、未知故障或负时间。正常业务失败用 `Reason` 和 `Text` 返回。`Attachment` 不随结果序列化。调用者自行决定如何推进模拟时钟。

## 故障与重名

`missing` 模拟一直没有出现的文件。`denied`、`outside`、`path`、`symlink`、`not-regular`、`not-fetched` 模拟拒绝读取，`too-big` 表示发现超限。标签只接受单层名称。实际文件输入超过 20 MiB 也返回 `too-big`。错误提示来自 `InboundError`，不包含用户的文件名和数据。

上传阶段使用已检查过的名称。始终以最初名称调用 `InboundCandidate(base, n)`，只在 `exists-different` 时递增 `n`。第 1 次使用原名，第 2 到第 9 次在最后一个扩展名前插入编号。例如 `报告.汇总.csv` 的第二个候选为 `报告.汇总-2.csv`。相同内容由实际传输层认定，不需要新名称。

| 最终上传结果 | `PutFailure` 返回 |
| --- | --- |
| 成功，传入空字符串 | 空字符串 |
| 9 次同名内容不同 | `name-taken` |
| `not-configured` | `not-configured` |
| `bad-size` 或 `too-big` | `too-big` |
| 其他失败 | `unreachable` |

运行 `go test ./wxbridge -run '^TestInbound'` 可验证边界、快照复制、保密和错误映射。`scripts/inbound.py` 另行检查站端的合成收件、批次恢复和打包领取流程。
