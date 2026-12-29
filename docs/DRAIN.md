# 微信桥投递与重试

`wxbridge.DrainPacer` 是每个通信区共用的内存状态。调用者提供时间、当前分段的类型、合成界面观测和此前连续失败次数。它只计算下一步，不接触客户端、剪贴板、目录或账号。处理前应按当前配置确认收件人、文件权限和会话，重试和补通知时也要复核。

## 调用方式

```go
var pacer wxbridge.DrainPacer
now := time.Unix(1700000000, 0)
first, err := pacer.Step(now, "text", "failed", 0)
if err != nil {
    panic(err)
}
second, err := pacer.Step(first.Next, "text", "sent", first.Failures)
if err != nil {
    panic(err)
}
// first.Status == "retry", second.Status == "sent"
```

`StepWhen(now, state, paused, kind, observed, failures)` 还检查外层状态。`running` 和 `not-ready` 允许尝试，暂停或其他状态返回 `wait`。空类型和空观测一起表示没有待发项。`Step` 假定通信区允许发送。每条普通消息或每个分段使用 `text`，早期回执使用 `ack`，补充说明使用 `notice`，附件使用 `file`。

`Next(now)` 只读查询最早尝试时间。每两次计入节流的尝试至少相隔 1.5 秒，任意滚动 60 秒内最多 15 次。正好过去 60 秒的尝试退出窗口。收到 `wait` 时不消耗观测，也不改变失败次数。切换失败和文字界面异常不计入节流。文件检查在计时之后进行，所以暂存缺失和发送异常都占用一次额度。

## 单段决策

| 观测 | 处理 |
| --- | --- |
| `sent` | 确认本段，连续失败次数归零。 |
| `unsure` | 结束本段，避免可能的重复。仅文件需要另补说明。 |
| `failed`、`switch`、`error`、`not-pasted`、`not-sent` | 首次失败保留队首，第二次失败结束。 |
| `missing` | 仅文件可用，立即结束并补充重新领取提示。 |
| `no-recipient`、`not-listed` | 丢弃无明确归属或已撤权的条目，保留原版共享失败计数，不新增回执。 |

`Done` 表示只结束本段。`Retry` 表示失败后保留同一段，使用返回的 `Failures` 再试。`Paced` 标记本次计入节流。`Reason` 保留观测码，等待时说明原因。`Note` 是桥状态中记录的提示类别。

普通文字两次明确失败后，`KeepText` 提示调用方保留失败的完整分段。`ack` 与 `notice` 失败后不再衍生通知。文件重试时仍需保留暂存，发送结束时使用 `DropStaged` 释放暂存副本。撤权后的清理由上层负责。

`NoticeText(name)` 只在 `Notice` 为真时生成说明。文件名通过安全检查后才回显。原版在本地保存失败文字并可能给出截图位置，离线模型不会写文件或声称已保存。普通文字通知省略磁盘位置，保留失败原因和 `/桥` 提示。

运行 `go test ./wxbridge -run '^TestDrain'` 可复核分段、重试、节流、暂存与收件人分支。
