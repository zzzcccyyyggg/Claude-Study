# 旧微信队列的答复复核

[场景索引](SCENARIOS.md) · [原版派发器](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py) · [中断复现](../scripts/wechat_reply_window.py) · [第 81 组演练](../scripts/assistant_review.py) · [待办](../TODO.md)

运行到一半的旧目录里，可能同时有一条标为 `sent` 的请求和几段准备发出的答复。它们即使属于同一会话、正文相同、时间也相符，仍可能分别来自前后两轮。此时应保留原记录，结合独立证据判断是否继续收取。

## 怎样查看

在已经载入测试通信区的离线会话中提交以下请求。

```json
{"op":"assistant-status","mode":"review"}
```

例如私聊有三段候选答复时，响应如下。

```json
{"action":"assistant-status","mode":"review","items":[{"id":"req-000000000002","thread":"ext-codex","agent":"codex","reason":"possible-repeat","same_route_rows":3}]}
```

- `id` 是当前离线会话里的请求编号。`thread` 和 `agent` 标识会话和目标。结果没有联系人、消息正文、原始终端句柄或收取凭据。
- `possible-repeat` 表示最近同线程的处理区间已经结束，开始时间与保留请求的 `sentAt` 一致。只检查当前有权查看、位于队首且仍处于 `sent` 的已导入请求。
- `same_route_rows` 为同一会话、收件人、发言成员和目标下尚未明确关联的文字候选行数。三行可以是同一答复的三段。计数为零时仍可能需要复核。列表为空也无法证明所有旧答复均已送达。
- 查询不启动助手，不确认或清理任何记录。旧的默认状态、`mode=collect` 和实际收取命令保持原有语义。调用方在决定是否重新收取前应自行核对独立的投递记录。

## 为什么不能直接去重

[原始明文](WECHAT-PARITY.md)里，派发器先结束处理区间，再写答复，最后删除请求。上一条的答复可以仍留在队列。模拟两次相同答复，分别在两处停止。

| 两条可能的历史 | 当前待发内容 | 贸然按相同文字合并的结果 |
| --- | --- | --- |
| 上一轮已确认，本轮答复写入后、请求删除前中断 | 本轮答复 | 再收取本轮有重复风险 |
| 上一轮仍待发送，本轮在结束处理后、写答复前中断 | 上一轮答复 | 跳过本轮会漏掉合法答复 |

私聊或群聊、单段或三段、带或不带早期时间字段，共八对轨迹。每对的 `queue/codex.json`、`turns.json` 和 `sendq.json` 都逐字节一致。轨迹使用合成时钟和编号，单条轨迹内没有编号碰撞。带早期时间的两轮允许时钟读数相同，另一组使用严格递增的时间。这是对缺乏关联字段的反例，无法用来估计实际故障概率。

## 复跑

```powershell
python -I -B -X utf8 scripts/wechat_reply_window.py
python -I -B -X utf8 scripts/assistant_review.py
go test -count=1 ./cmd/station -run TestBridgeReview
```

第二条使用仓库里的 Go 源码构建临时 `station`，将每对共有的三份原版 JSON 和一份合成名单交给通信目录导入器。第一次会话查看两遍，保存前后整个会话目录字节不变。随后导出、核对索引和群聊成员、重新导入，逐段模拟确认并拒绝重复确认。最后一次重启仍可看到原请求，候选数归零。共 192 次交互、24 个外层会话。

原生输入只有四份文件。新导出会生成离线索引和补充文件，并给原先未写 `kind` 的待发行标明 `notice` 或 `answer`。测试逐项核对其余字段和所有段落，不能将新导出视作旧目录的逐字节副本。整个演练不使用真实微信、网络、外部助手或生产目录。
