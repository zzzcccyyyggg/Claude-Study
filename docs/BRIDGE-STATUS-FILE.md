# 通讯区 status.json

[通信区心跳与管理面板](ASSISTANT-HEARTBEATS.md)说明怎样把主循环最近一次实际写出的状态保存到独立的离线目录，供管理命令与面板读取。

站端用 `(*zoneSession).bridgeStatusFile()` 提取当前通讯区的强制快照，调用方可以将返回值直接交给 `wxbridge.Store.Save("status.json", value)`。只在已确定当前配属的事件循环内读取。快照不会推进时钟、切换会话、确认回执、修改名单或刷新 `bridge-status` 的缓存。[主循环](CYCLE.md)仍负责普通状态写入的十秒间隔和状态变化时的强制写入。写出位置和时机由上层管理。

## 字段和取值

单人会话刚开始时可以得到以下内容。时间来自离线场景的时钟。

```json
{
  "version": "D5",
  "state": "starting",
  "updatedAt": 1700000000,
  "why": null,
  "lastIn": null,
  "lastOut": null,
  "current": "claude",
  "queued": {"claude": 0, "codex": 0},
  "sendq": 0,
  "notes": [],
  "contacts": 1,
  "groups": 0,
  "contactsBad": false,
  "manual": false,
  "timing": null
}
```

- `updatedAt` 取本次写出时的 Unix 秒数。未收到或发过消息时，`lastIn`、`lastOut` 为 `null`。实际时间为 Unix 纪元时保留数字 `0`。
- `manual` 表示人工模式开关。窗口丢失、下线、需校准、会话不符或诊断期间，`state` 可以显示相应状态，同时保留 `manual: true`。
- `current` 只写当前会话的智能体名。没有选中会话时取首个会话的当前目标。多会话的 `queued` 用名单顺序从 1 编号，例如 `1-claude` 和 `2-codex`。编号跟随本轮名单顺序，独立于持久化会话槽号。每个群默认也有两个计数键，未启用目标的计数保持零，不授予任何额外派发权限。
- `contacts` 和 `groups` 是当前私聊和群聊的数量。状态中不含姓名、群名、群成员、工作区编号、路径、任务正文或文件信息。
- `sendq` 统计待发通知、领取项和已完成待确认的答复。`notes` 保留最近三条固定问题代码，允许重复。`timing` 取上次已确认的[回执计时](TIMING.md)。没有记录时为 `null`，有记录时保留 `ack`、`at` 和实际测到的 `read`、`send`，缺测字段省略，实测零秒保留。

## 空名单和配属

| 场景 | `state` | `why` | `current` | `queued` |
|---|---|---|---|---|
| 已配属、可运行 | `running` | `null` | 当前智能体 | 按目标计数 |
| 有名单，工作区配属不可用 | 通常为 `not-ready`，人工模式或窗口状态可优先显示 | `no-orca` | `null` | `{}` |
| 已启用但无任何联系人和群 | `not-ready` | `no-peers` | `null` | 数字 `0` |

空名单时按独立的空闲分支写零计数、空问题列表和空时间记录，仍保留人工开关。空宿主尚未选择通讯区时，站端可返回 `off` 空快照，上层可以跳过写入。工作区配属受阻时隐藏目标计数，原有待处理项仍归原配属。若主循环已判定阻塞，重新连接后要等主循环重新载入才能恢复目标显示。

用 `{"op":"bridge-status-file"}` 获取即时快照。响应额外包含 `action`，磁盘文件不含这个字段。离线宿主默认将受管配属不可用映射为 `no-orca`。提供[连接观察](BRIDGE-CONNECTION.md)后还可区分多环境、工作树错误、目标表错误和配置错误。站端会拒绝不合法的名单，不采用错误名单回退，因此正常接入时 `contactsBad` 为 `false`。这些差异只影响状态来源。文件的空值和字段完整性与同一输入下的原版输出按 JSON 语义核对，无需匹配空白和字段排列。

## 验证

```sh
go test -count=3 -shuffle=on -run '^TestBridgeStatusFile|^TestBridgeTickStatus' ./cmd/station
```

测试覆盖单人、群聊、掉线与人工模式并存、配属重连、切换通讯区、重放、临时目录读写和主机端状态解析。另以 293 组合成输入比对原版强制写出、队列展开、空名单写出和管理端读取，结果全部一致。这组对照使用内存中的时钟和文件替身，不启动原服务，不读取真实账号。原版定时轮询和真实客户端行为不在该组对照范围内。
