# 工作区出件轮询

每个独立发件目录使用一个零值 `orca.OutputPoller`。调用方提供合成时间、完整列表以及核验过的文件数据。轮询器只在内存保留元数据、内容摘要和重试状态。它不读取目录、不运行后台任务，也不发送附件。它与单次任务已有的 `FileScanner` 各自保存观察记录。

## 时间与结果

1. `Due(now)` 为真时，调用 `Poll(now, items, code)`。未到时间的调用返回 `Polled=false`，不会覆盖待完成清单。首次成功时 `Baseline=true`，仅登记已有文件。初始列表为空也算成功。
2. 列表成功用空错误码，下一次在 10 秒后。未配置用 `not-configured`，等待 10 秒且保留失败计数。其他列表错误依次等待 10、30、60、120、300 秒，随后保持 300 秒。首次或错误码变化时 `Report=true`，成功时清零。列表失败不会清除上次观察。
3. 文件名、大小和修改时间一致，至少两次看到且相隔不少于 3 秒，才进入 `Ready`。成功读取的列表中若文件消失，该名字重新计时。先按修改时间、再按名称升序，每轮最多 5 项。
4. 每次轮询结束前依次处理清单。归属不明确或文件名被拦截时调用 `Skip(item)`，只记元数据。成功取回时调用 `Finish(item, content, "")`。返回 `new` 只表示此前没有同名同内容记录，仍须经过接收人校验、内容审查和送达确认。`duplicate` 只更新历史，不重复发送。
5. 获取失败用 `Finish(item, nil, code)`。普通错误前两次返回 `retry`，第三次返回 `failed`。`not-found` 或 `too-big` 首次就结束。失败次数按名称累积，成功或终止时重置。终止时记当前元数据，仍可手动取件。手动成功后可调用 `Remember(item, content)`。

## 最小示例

```go
var p orca.OutputPoller
t := time.Unix(1700000000, 0)
p.Poll(t, nil, "")
items := []orca.FileMeta{{Name: "示例.txt", Size: 2, ModifiedNS: t.Add(time.Second).UnixNano()}}
p.Poll(t.Add(10*time.Second), items, "")
r := p.Poll(t.Add(20*time.Second), items, "")
for _, item := range r.Ready {
    result, err := p.Finish(item, []byte("ok"), "")
    fmt.Println(result.Action, err)
}
```

历史保留最近 500 条，先用文件名、大小和纳秒修改时间判断是否需要读取，再用文件名与 SHA-256 判断是否重复。首次基线没有内容摘要。相同内容换名字会作为新文件处理。调用方若需要跨进程保留历史，可重放相同的有序事件。

离线实现额外拒绝重复名字、隐藏文件、路径分隔符、冒号、首尾空白和超过 200 字节的名字。数据长度与清单不符时返回 `ErrInvalid`，不会写进历史。运行 `go test ./orca -run TestOutput` 可验证时间边界、重试、去重、批量上限和历史淘汰。
