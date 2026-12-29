# 工作区出口状态

[状态模型](../workspace/egress.go)只引用合成目录里的标签。所有状态、故障、延迟均来自调用者给出的离线样例。没有进程探测、联网测试、真实地址、认证材料、可执行配置或宿主机操作。

## 设置和清除

在 `go run ./cmd/station -offline-zones` 中，可在预置的工作区停区后切换到跟随模式，再模拟一次测试和一次清除。

```jsonl
{"op":"admin","admin":{"argv":["stop","ws01"]}}
{"op":"admin","admin":{"argv":["set-egress","ws01"],"payload":{"mode":"follow"}}}
{"op":"admin","admin":{"argv":["test-egress","ws01"],"payload":{"active":"active","sub":"running","frames":["egress ok=1 ms=12 at=100 n=1 fails=0 kind=- h=12"]}}}
{"op":"admin","admin":{"argv":["clear-egress","ws01"],"payload":{"direct":true}}}
```

| 选择 | 行为 |
| --- | --- |
| `{"mode":"follow"}` | 跟随合成目录默认项。没有默认项时保留纳管状态，原因显示为 `no-default`。 |
| `{"mode":"pinned","source":"s1","name":"示例甲"}` | 固定到已有的来源和标签。检查引用是否存在、失效或到期。 |
| `{"mode":"blocked"}` | 停用。已经纳管且运行中的工作区仅可执行这一类切换。 |
| `{"direct":true}` | 只用于清除。已纳管或尚待选择的记录必须明确确认。 |

通常要求工作区处于 `stopped` 或 `failed`。配置或清除成功会移除工作区的 `egressPending` 标记。绑定前失败保留旧选择。提交后应用失败时保留新选择和失败原因。停区保存返回的 `pending` 指配置等待应用，和工作区尚未选择出口的 `egressPending` 分别记录。同编号工作区删除后重建时，旧观测不会转给新记录。

## 查看状态和模拟测试

- `configured` 表示已配置，`ok` 表示合成状态为活动、运行中且已就绪，`health.ok` 表示上次样例成功。这三项独立判断。没有观测时运行状态为未知。摘要中的地址和端口永远为空，`auth` 仅表示原摘要的管理类型标志。
- `guard` 取空值表示未知，显式为假时 `CheckStart` 返回错误。只有合成服务不活跃时仍允许以降级状态启动。操作失败与防护状态分开记录。
- `test-egress` 为只读操作。未配置时报前提错误。未运行时返回 `forwarder=false`，无需等待。运行时读取可选 `statusText` 和最多 26 帧的 `frames`，对应第 0 到 25 秒。首次出现更大样本序号即返回，否则标记 `timedOut` 并保留最后可用样本。测试结果只反映输入序列，不证明目录选择可用。
- 持久观测只在 Go 模型的 `Apply("observe", …)` 更新，可给出 `active`、`sub`、`listening`、`statusText`、`guard` 和十进制字符串 `restarts`。有效状态需检查选择、来源代次和时间。换线前或晚于模拟时钟 5 秒以上的旧样本不会显示在状态摘要中。延迟 0 显示为空，历史条目中 `x` 表示缺失，最多显示 10 条。

## 验证范围

执行 `go test -run TestEgress ./workspace` 复核[状态和故障测试](../workspace/egress_test.go)。`ApplyObserved` 允许用单一故障名模拟提交前冲突、来源变化、提交后失败和观测异常。合成目录对标签使用更窄的字符集，管理参数会拒绝重复字段。省略原部署中独立代理、服务安装、规则生成与更新、真实探测和账号处理。单元观测、来源选择和离线状态不能用于判断真实网络。
