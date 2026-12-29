# 会话选择与空闲回访

`wxbridge.Visits` 按通信区独立保存选择状态。输入是合成名单、已核对的会话名、列表提示和模拟时间。模块不连接客户端，不执行切换，也不读取图像、消息或真实账号。

## 一轮选择

```go
var visits wxbridge.Visits
q := wxbridge.VisitInput{
    Peers: []wxbridge.VisitPeer{
        {Name: "主控", Baseline: true},
        {Name: "项目组", Group: true, Baseline: true},
    },
    Current: "主控", Mentions: []string{"项目组"}, Idle: true,
}
now := time.Unix(1700000000, 0)
choice, err := visits.Step(now, q)
if err != nil {
    panic(err)
}
// choice.Action == "switch-unread"
// choice.Peer == "项目组"
// choice.ViaMention == "项目组"
```

`Current` 是本轮确认的会话。上层必须独立核对下一轮标题，不能把选择结果当成已经读到目标会话的证明。`Baseline` 表示已有消息基线，`HasSnapshot` 表示有可比较的聊天画面，两者分开。`Switchable` 省略时允许模拟切换到名单内任何会话，显式空列表表示全部失败。`Failed` 可单独指定失败项。

| 返回动作 | 含义 |
| --- | --- |
| `prime` | 请求为新会话建立基线。核对标题后仅记录现有内容，不能将旧消息当作新请求。 |
| `switch-unread` | 根据私聊未读或群内被提及的提示选择会话。 |
| `switch-visit` | 空闲时回访长时间未查看的私聊。 |
| `read` | 保持当前会话，交由上层检查画面、对齐消息。 |
| `switch-back` | 回访未处理新消息，返回原私聊。 |
| `switch-wanted` | 当前会话无法确认时，优先选择 `OutboxTo` 指定的在册目标，否则选首位。 |
| `wrong-chat` | 无法切换到该目标，不能继续读取或发送。 |
| `idle` | 无可用名单或暂停时无法确认当前会话。 |

`Attempts` 按真实尝试顺序列出目标，包含失败项。`Checked` 表示本轮检查了列表未读提示。`ViaMention` 标记因被提及而选择的群，读取阶段只有当前名字一致才返回这个标记。

## 时间与优先次序

1. 多会话且未暂停时，先尝试建立一个缺失的基线。当前会话没有画面快照时，留给普通读取。切换失败后该目标 60 秒内不再尝试建基线，本轮仍可检查未读。
2. 首轮、列表变化或距上次检查满 20 秒时检查提示。先按观察顺序查看私聊，再查看被提及的群。普通群未读、当前会话、名单外名称和类型不匹配的提示不参与。切换失败可继续试下一个。
3. 仅当发件箱与待合并批次都为空时传入 `Idle: true`。其他私聊从首次计时起满 300 秒可回访，每轮最多尝试一个。失败也会重新计时。群不会被定时回访。
4. 切换到未读、回访或返回目标后，最多 15 秒优先读当前会话。稳定读完可提前解除。距上次稳定读取满 60 秒且空闲时，`Reread` 提示重新读一次，即使画面看起来没变。

上层稳定读取后调用 `visits.AfterRead(now, peer, handled, failed)`。`handled` 表示已处理新内容。来自私聊的空闲回访若无新内容，尝试切回一次。来自群聊、原目标已撤销、已经处理消息或已在原会话时留在当前会话。外部成功切换可调用 `visits.Switched(now, peer)` 触发优先读取。

每次 `Step` 按精确名称和会话类型更新名单。撤销或改变类型会清除相关回访与提醒，整组会话替换时可用 `Reset`。同名冲突直接拒绝，不改变原状态。名单授权、消息基线和投递均由上层管理。

运行 `go test ./wxbridge -run '^TestVisits'` 可复核选择顺序、时间边界、撤销和返回行为。
