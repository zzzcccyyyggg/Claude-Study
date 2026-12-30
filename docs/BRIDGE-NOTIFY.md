# 微信通知服务的离线诊断

`diagnose` 的 `notify` 字段模拟一轮前台或后台通知诊断。每轮独立注册、计数并释放，前后台各发一次请求即可。和[其他诊断](DIAGNOSTICS.md)一样，输入只使用合成数据。它不连接桌面总线、不收取真实通知、不创建通知日志，也不会向微信发送消息。

在仓库根目录运行 `go run ./cmd/station -offline-zones`，逐行输入以下样本。

```jsonl
{"op":"diagnose","diagnostic":{"samples":["样本甲"],"notify":{"seconds":5,"events":[{"method":"GetCapabilities"},{"method":"GetServerInformation"},{"at_ms":10,"body":"样本甲","replaces":17},{"at_ms":20,"method":"CloseNotification","id":17},{"at_ms":30,"body":"[2条]"}]}}}
{"op":"diagnose","diagnostic":{"notify":{"events":[{"at_ms":0},{"at_ms":10},{"at_ms":20},{"at_ms":30},{"at_ms":40},{"at_ms":501},{"at_ms":3999},{"at_ms":4000}]}}}
{"op":"diagnose","diagnostic":{"notify":{"bus":"busy"}}}
```

第一轮的 `ids` 为 `[17,2]`。关闭 17 只记入 `closed`，已收到的第一条仍参与统计。两条中一条匹配样本，一条带合并标记，`complete` 和 `merged` 都为 1。第二轮在 501 毫秒收齐六条，到 1,000 毫秒才首次检查到，随后再等 3 秒。3,999 毫秒的通知有效，4,000 毫秒的已过截止点，最终 `received=7`、`checks=8`。第三轮名称被占用，`state=busy`，没有注册或释放。

## 可模拟的行为

| 输入 | 说明 |
|---|---|
| `bus` | 省略或 `primary` 表示首次取得名称，`already` 表示已经持有。`missing`、`unavailable`、`busy` 分别表示缺少依赖、连接失败、名称被占用。名称被占用时不排队。 |
| `seconds` | 上限为 1 至 180 秒，省略或填 0 时使用 180 秒。普通诊断从第 500 毫秒开始，每 500 毫秒检查一次。收齐后再等 3 秒，不超过总时限。 |
| `events` | 按非递减的非负 `at_ms` 输入，最多 1,024 项。同一毫秒保持输入顺序。截止时刻优先结束，其余时刻先收通知再检查数量。 |
| `method` 省略或 `Notify` | 每条都使内部计数加一。非零 `replaces` 作为返回编号，否则使用计数值。允许重复编号。`app`、`icon`、`summary`、`actions`、`hints` 和单条展示时间 `timeout` 不影响收件数量或等待时间。 |
| `CloseNotification` | 传入 `id`，不会删减历史，也不会重置计数器。 |
| `GetCapabilities`、`GetServerInformation` | 查询后才返回 `capabilities` 或 `information`，内容为固定服务元数据。 |
| `interrupt` | 模拟中断，保留此前已收到的统计，后续事件不再处理。 |
| `passive: true` | 只模拟接收服务，无诊断回调、样本计分或提前结束检查，`expected=0`。 |

## 结果与范围

- `state` 为 `timeout` 时已到总时限，即使一条都没收到也可正常结束。`complete` 表示收齐后的等待结束，`interrupted` 表示主动中断。每次成功注册都会先移除对象再释放名称，`removed`、`released` 均为真。`logged` 只计模拟的追加次数，`callbacks` 只计诊断回调次数。
- `samples` 和 `notify` 同级，最多 128 条。按文字相似度选中第一条最高分样本，再统一换行、去除零宽字符和多余空白核对正文。候选文字只因大小写或全角、半角而相似时仍可能核对失败。带 `条]` 或不区分大小写的 `messages]` 的正文计入 `merged`。
- 旧入口 `notifications` 继续只做通知统计，不能与 `notify` 同时传入。新入口还覆盖空样本、回车与换行之间的零宽字符和控制空白。结果不含应用名、通知标题、正文或样本文字。输入可能经过调用方自己的终端或管道，请勿使用真实通知。
- [实现](../wxbridge/notify.go)采用确定的毫秒时钟，未验证真实桌面的调度误差、总线权限或前后台焦点差异。原版函数与合成总线对照 452 项，比较编号、统计、释放结果和固定元数据。

```sh
go test -count=3 -shuffle=on -run '^TestBridgeNotify|^TestDiagnosticNotifications' ./wxbridge
```
