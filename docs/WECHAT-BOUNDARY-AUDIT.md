# 微信通信区边界审计

这份审计把离线复原代码与 W1、W2、W3 的实机要求分开记录。代码只接收调用方提供的窗口候选、OCR、截图摘要和附件字节。它不会登录微信、调用桌面 API、读取真实剪贴板或向聊天客户端发送内容。

## 已有离线证据

| 范围 | 当前行为 | 主要证据 |
| --- | --- | --- |
| W1 窗口状态 | `CheckChatWindow` 只在输入候选中选择可见客户端窗口，区分无窗口、需校准、已登出、其他会话和可用状态。标题必须匹配已登记联系人或群。 | [`wxbridge/chat.go`](../wxbridge/chat.go)、[`wxbridge/chat_test.go`](../wxbridge/chat_test.go) |
| W1 X11 命令边界 | 新增可注入的 `X11Adapter`，覆盖 `xdotool` 搜索、`xwininfo` 几何、窗口标题、前台切换、终端聚焦和 `xclip` 剪贴板。所有调用使用固定可执行文件白名单和 argv，不自动启动或登录。 | [`wxbridge/x11_adapter.go`](../wxbridge/x11_adapter.go)、[`docs/WECHAT-X11-ADAPTER.md`](WECHAT-X11-ADAPTER.md)、[`wxbridge/x11_adapter_test.go`](../wxbridge/x11_adapter_test.go) |
| W1 未读和群提及 | `UnreadChats` 只处理调用方传入的裁剪图和 OCR 行。私聊按屏幕顺序，群聊按名单顺序并要求提及提示。 | [`wxbridge/chat.go`](../wxbridge/chat.go)、`TestChatUnread` |
| W1 选中会话 | `HandleSelected` 对已选标题再次做精确校验，群成员使用名单精确匹配。标题变化会丢弃事件，不会自动切换到近似联系人。 | [`wxbridge/bridge.go`](../wxbridge/bridge.go)、[`docs/WXBRIDGE.md`](WXBRIDGE.md) |
| W2 稳定读取 | `Cycle` 记录移动后的三秒保持期、截图基线、旧消息重读和未知会话。`Watch` 只建模单次轮询、退避和重启结果。带代际的 `CompleteFor`、`ExitFor` 会拒绝迟到的旧 worker 回调，避免旧循环改变新循环的退避或停止状态。`DesktopLease` 记录经过平台适配器核验的 owner、PID 和启动代际，拒绝第二个活动进程，并忽略旧进程的迟到退出通知。`AcquireDesktopProcessLock` 在 Unix 使用 `flock`，在 Windows 使用 `LockFileEx`，由打开的句柄持有单实例锁，进程退出后由操作系统释放。`DesktopSupervisor` 将 OS 锁、逻辑租约和 `Watch` 代际串在一个适配器边界中，要求平台适配器在真实启动后显式提交核验过的 PID，并在退出时提交同一代际。路径会遍历祖先目录，拒绝 symlink、非目录以及非 sticky 的组或其他用户可写目录。 | [`wxbridge/cycle.go`](../wxbridge/cycle.go)、[`wxbridge/watch.go`](../wxbridge/watch.go)、[`wxbridge/desktop_lease.go`](../wxbridge/desktop_lease.go)、[`wxbridge/desktop_process_lock.go`](../wxbridge/desktop_process_lock.go)、[`wxbridge/cycle_test.go`](../wxbridge/cycle_test.go)、[`wxbridge/watch_test.go`](../wxbridge/watch_test.go)、[`wxbridge/desktop_lease_test.go`](../wxbridge/desktop_lease_test.go)、[`wxbridge/desktop_process_lock_test.go`](../wxbridge/desktop_process_lock_test.go) |
| W2 人工接管 | `manual` 会阻止收发、排队刷出和自动选择。仅允许恢复命令。暂停标志和序号使用安全的本地状态文件。 | [`wxbridge/pause.go`](../wxbridge/pause.go)、[`wxbridge/mode_tree.go`](../wxbridge/mode_tree.go)、[`wxbridge/pause_test.go`](../wxbridge/pause_test.go) |
| W3 入件 | 入件只接受字节快照，检查类型、扩展名、大小、图片解码和重名。不会打开传入名称对应的主机路径。 | [`wxbridge/files.go`](../wxbridge/files.go)、[`wxbridge/fileguard.go`](../wxbridge/fileguard.go)、[`wxbridge/files_test.go`](../wxbridge/files_test.go) |
| W3 出件保护 | 出件检查保留名、格式、大小、敏感文本、接收人、确认和内容摘要。只有明确排队后才有一次性领取 ID，错误接收人不能取走副本。 | [`wxbridge/outbound.go`](../wxbridge/outbound.go)、[`wxbridge/outbound_policy.go`](../wxbridge/outbound_policy.go)、[`wxbridge/outbound_test.go`](../wxbridge/outbound_test.go) |
| W3 未知送达 | `CheckDelivery` 的 `pending` 表示证据不足，`unsure` 表示输入被清空或画面改变但没有足够的气泡证据。站端会把 `unsure` 记为 `unconfirmed`，只推进到下一段，不重放已经不确定的段落。 | [`wxbridge/chat_delivery.go`](../wxbridge/chat_delivery.go)、[`cmd/station/zones_delivery.go`](../cmd/station/zones_delivery.go)、[`cmd/station/zones_delivery_test.go`](../cmd/station/zones_delivery_test.go) |
| W3 重复发送 | 带事件 ID 的入件保留最近 50 个 ID，重复 ID 直接丢弃。ID 为空时按原设计不按正文去重。非空 ID 与中断恢复记录共用标签、控制字符和敏感文本检查，避免把不可安全持久化的值加入去重窗口。中断恢复的旧 JSON 只接受唯一的 `t` 和可选 `text` 字段，拒绝未知、重复和尾随数据。待发段落、确认编号、文件领取和失败归档分别有一次性消费规则。 | [`wxbridge/bridge.go`](../wxbridge/bridge.go)、[`wxbridge/inflight.go`](../wxbridge/inflight.go)、[`wxbridge/seen.go`](../wxbridge/seen.go)、[`cmd/station/zones_delivery_test.go`](../cmd/station/zones_delivery_test.go) |

### 代际回调门卫

`Watch.Poll` 启动子循环时返回单调递增的 `Generation`。并发拥有 worker 的调用方应把这个值传给 `CompleteFor` 或 `ExitFor`。如果旧 worker 在新一代已经启动后才返回，门卫会返回 `phase=stale`、`ignored=true`，而且不修改当前 worker 的 `running`、退避、关闭或下一次唤醒时间。旧的 `Complete`、`Exit` 保留给同一事件循环内已串行化的调用方，兼容已有离线样本。

这项保护只覆盖状态机中的回调顺序。它没有替代真实桌面进程锁、进程退出通知或微信客户端的崩溃恢复。实机长期运行仍在 TODO 中。

`DesktopLease` 是给真实桌面适配器使用的内存所有权边界。适配器可以直接调用 `AcquireDesktopProcessLock`、`DesktopLease` 和 `Watch`，也可以使用 `AcquireDesktopSupervisor`。后者先取得 OS 句柄锁并启动逻辑 watcher，平台适配器在真实进程启动后把核验过的 PID 传给 `Attach`，退出时把 owner、generation、退出码和时间传给 `ExitFor`，最后调用 `Close` 释放锁。旧代际退出会同时被租约和 watcher 忽略。它不会自行查找进程、启动微信或把合成 PID 当成真实进程。Windows 互斥体、窗口枚举、退出回调和把这套锁接进真实 watcher 仍需要 W1、W2 的实机适配器完成。

## 送达状态的离线约束

`ChatDecision` 不是聊天客户端回执。它只分类一组观察数据。

| 状态 | 含义 | 允许的后续动作 |
| --- | --- | --- |
| `pending` | 观察次数不足，不能判断输入框或气泡 | 继续采样，不确认、不重发 |
| `sent` | 合成历史中出现符合规则的本人气泡，或附件出现足够的改变证据 | 由站端推进当前段并记录已发 |
| `failed` | 明确看见未粘贴、输入仍保留或聊天窗口错误 | 记录失败，可按队列策略重试 |
| `unsure` | 画面变化或输入清空，但没有可核对的本人气泡 | 保留未确认历史，不能自动重发同一段 |

站端的 `drain` 会检查收件人、队列编号和段索引。错误会话只返回 `switch` 或重试结果，不会消费队列。`unsure` 结束的段落不再出现在 `dispatch-peek`，但会进入未确认历史和失败提示。这个行为只保证离线状态机不重复派发，不能证明微信端已经收到消息。

## 当前不能宣称已完成的实机行为

以下项目仍应留在 [`TODO.md`](../TODO.md) 的 W1、W2、W3 中。

1. 微信账号登录、二维码、重登和登录失效检测没有真实客户端输入。
2. X11 命令适配器虽然已经有显式 argv 边界，但窗口枚举、前台激活、遮挡检测、系统缩放和字体主题仍没有真实桌面读数。
3. 剪贴板写入、回读、按键发送和聊天气泡滚动没有实机执行。当前适配器没有开放通用按键入口。
4. 通知栏、前后台切换、OS 锁接入真实 watcher、崩溃恢复和人工接管没有长期运行样本。
5. 附件下载中断、微信临时文件、复杂文档正文和压缩包成员安全性没有在真实客户端验证。
6. `sent` 只代表合成证据满足规则，`unsure` 只代表不确定性被保留下来。两者都不是微信服务器的送达回执。

## 复测命令

在仓库根目录执行以下命令可以复测本次审计引用的离线行为。

```powershell
go test -count=1 ./wxbridge
go test -count=1 ./cmd/station -run 'TestZonesDelivery|TestChat|TestCycle|TestWatch'
```

这些命令不需要微信账号、桌面会话、外部助手或网络。任何实机结论都应补充设备、账号、缩放、客户端版本、消息编号和脱敏截图，并且不能用合成 `sent` 结果替代。
