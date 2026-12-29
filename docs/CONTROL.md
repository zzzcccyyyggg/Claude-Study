# 离线三区控制事件

[工作区模型](WORKSPACE.md) · [事件处理](../cmd/station/zones_control.go) · [回归测试](../cmd/station/zones_control_test.go)

在仓库根目录运行 `go run ./cmd/station -offline-zones`，按行输入 JSON。以下示例读取工作区状态，暂停通讯区，完整替换名单，再恢复通讯区和切换站点策略。操作只修改本次会话的内存状态。聊天正文不会作为控制事件执行。

```jsonl
{"op":"zone-status","zone":"work"}
{"op":"zone-stop","zone":"comm"}
{"op":"roster","roster":{"contacts":[{"name":"主控"},{"name":"联系人乙"}],"groups":[{"name":"项目组","self":"助手","members":["张三","李四"],"agent":"codex"}]}}
{"op":"zone-start","zone":"comm"}
{"op":"station-mode","mode":"multi"}
{"op":"select","slot":2}
{"op":"station-mode","mode":"single"}
```

| 操作 | 返回值与限制 |
|---|---|
| `zone-status`、`zone-start`、`zone-stop` | `zone` 取 `work` 或 `comm`。返回区域编号、运行状态、当前授权是否可用和站点策略。任一区域停止时暂缓处理和交付。重启保留原配对，主动解除的配对仍需另行恢复。 |
| `roster` | 传入 1 到 5 个联系人和最多 5 个群。省略群列表会移除全部群。返回联系人及群数量、撤销的回合数 `discarded` 和清理的待领文件数 `removed_files`。名单校验或聊天标题匹配失败时保持原状。 |
| `station-mode` | `single` 只允许当前站。切到 `multi` 后可显式指定其他就绪站点。两种策略保留已选站点、在线状态、暂停标志和作业清单。返回实际策略和当前站号。工作区停止时站号返回 0。 |

撤权会清除该联系人的待处理请求、待确认回复、待领附件及已暂存的发送副本。重新加入名单也无法领取旧附件。移除一位群成员后，其他成员已排队的消息保留。群附件按群存放，成员被移除时会清除该群尚未领取的附件。Orca 在有限的去重历史内仍识别旧消息编号。

这些 JSON 事件是本地复现实验的输入格式。临时停机时保留未完成请求、名单校验失败时回退，以及撤权后清理待发结果，均为离线联调的处理规则。可在仓库根目录运行 `go test -count=1 ./cmd/station ./workspace ./orca -run 'TestZonesControl|TestStationMode|TestDiscard'` 复验。
