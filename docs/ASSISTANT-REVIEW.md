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

原生输入只有四份文件。普通导出会生成离线索引和补充文件。v37 保留原生待发正文省略 `kind` 的写法。测试逐项核对每段的所有字段，包含未写类型这一点。整个演练不使用真实微信、网络、外部助手或生产目录。

## 待发正文连续失败

v38 还覆盖派发器未设置类型的[模型提示、排队和等待文字](WECHAT-ANSWER.md)。群等待提示的实际接收者是主控，重开后仍检查两边的授权。旧历史按原版本继续回放。

v39 的[群任务迁移](WECHAT-GROUP-WAITING.md)在两次普通迁移后继续核对原发话人和主控。确认等待提示不会替原群确认答复。

[原版派发器](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L421)写入普通答复时不指定 `kind`。[发送失败处理](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L1168)在两次失败后保存这一段的原文，追加一条简短说明。私聊说明发给原联系人。[群聊说明](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L271)发给主控，带群名，不含失败正文。

- v37 保留了 `dispatch-peek` 的预览标签。即使预览显示 `notice`，原记录未指定 `kind` 时仍按普通文字处理。离线分段记录的显式 `answer` 也按正文处理。一次失败后重启，下一次失败仍可完成归档。其余分段保持原顺序。
- 显式 `ack` 和 `notice` 失败时不存原文，不追加说明。说明自身失败不会再生成一条。收到 `unsure` 时沿用原版的处理，移除该段，不重发，也不将其列作确定失败。
- [未送达存档](ARCHIVES.md)可通过 `unsent` 或 `archive-list`、`archive-read` 查询。撤销原联系人或群成员的权限后不可再读取。要保留存档应使用含历史备份。
- 历史中的 v36 操作仍按旧规则验证。旧备份的历史若保留了无类型的原始记录，升级后尚未结束的投递可以继续按正文处理。旧版普通导出已经补写了 `kind: "notice"` 时，无法区分其来源，继续按显式提示处理，不从目标或正文推断。

```powershell
python -I -B -X utf8 scripts/wechat_failure_compare.py
go test -count=1 ./cmd/station -run "^TestNativeFailure"
```

[失败对照脚本](../scripts/wechat_failure_compare.py)只从归档中提取 `_send_failed`、`_tell` 和重试次数。16 组原版内存用例中，8 组与离线站端配对，覆盖私聊、群聊各四种记录。对照结果包括重试、归档原文、收件人及提示内容。提示中的存档位置按离线相对路径和本地序号核对。正常写入的 8 组共 104 次交互、24 个会话。另 8 组原版写入异常现已与[站端同名冲突](WECHAT-ARCHIVE-COLLISION.md)逐组核对，保留历史的会话另测 4 组回滚和 4 组豁免。[Go 测试](../cmd/station/zones_native_failure_test.go)另行核对不确定送达、撤权、分段、主机备份和 v36 的五条旧回执摘要。
