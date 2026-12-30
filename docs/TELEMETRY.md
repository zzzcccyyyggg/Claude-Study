# 算力站运行状态

用 `go run ./cmd/station -offline-zones` 启动预置的合成工作区。逐行输入以下事件可看到一号站的版本和延迟、二号站的离线记录，以及一号站随后断线时保留的传输摘要。

```jsonl
{"op":"admin","admin":{"argv":["compute","status","ws01"],"payload":{"windowsVersion":"0.39.0","slots":[{"slot":1,"body":{"online":true,"version":"0.38.0","rtt_ms":30,"vm_web_sharing":false,"last_xfer":{"kind":"get","bytes":17,"ms":2,"at":"2023-11-14T22:12:00Z"}}},{"slot":2,"unavailable":true,"seen":{"lastOnline":"2023-11-14T22:00:00Z"}}]}}}
{"op":"panel-api","api":{"method":"GET","path":"/api/workspaces/ws01/compute"}}
{"op":"advance","seconds":60}
{"op":"admin","admin":{"argv":["compute","status","ws01"],"payload":{"slots":[{"slot":1,"unavailable":true}]}}}
{"op":"panel-api","api":{"method":"GET","path":"/api/workspaces/ws01/compute"}}
{"op":"admin","admin":{"argv":["compute","status","ws01"],"payload":{}}}
```

省略 `payload` 读取现有状态。提供新对象会替换这个工作区的实时观测，同槽位未提供 `seen` 时沿用上次的有效历史。第 20 版起，若新批次只报告一号站，已配对二号站的上次在线和最近传输也会保留。`{}` 清空观测，断开某台电脑会移除相应槽位的观测。没有上报的在线槽位不会凭空产生时间戳。

## 合并与时间

- `Manager.ComputeTelemetry` 在 `ComputeStatus` 副本上合并状态。顶层始终对应一号站。`maxStations` 可取 1 至 3，已配对或正在等待的槽位即使超出该范围也保留。选择哪台电脑执行任务仍由[站点配置](STATIONS.md)决定。
- `pending` 仅存合成的匹配结果 `matched`、截止时间 `expires` 和可选的 `stationDays`。时间使用 UTC 整秒，到达截止时刻即停止等待。面板隐藏过期的等待提示。
- 读取在线记录时，`lastOnline` 显示查询时刻。`NextTelemetrySeen` 对同一传输每 60 秒才刷新一次历史，传输变化或时钟回拨可立即刷新。仅在接收到新观测时更新历史，查询和推进时钟均不会写入。离线后已配对的槽位可使用有效历史，延迟和负载等实时字段不沿用。
- `ParseTelemetryFixture` 拒绝重复槽位、未知外层字段、权限字段和同时给出 `body` 与 `unavailable:true`。错误的可选指标各自被忽略。观测不能授予能力、配对、改变限额或撤销真实任务。请只输入合成数据，启用恢复时输入事件会进入本地日志。

## 重启、换机和解除配对

[普通整机目录](HOST-FILES.md)按工作区把历史放在 `var/lib/workspace-compute/<工作区>/` 下，一至三号站依次使用 `seen.json`、`seen-2.json` 和 `seen-3.json`。只投影有效的 `lastOnline` 和 `lastXfer`，没有历史的槽位不产生文件。带历史的整机备份仍从事件恢复。

导入先核对工作区和已配对站点，再分别读取两个字段。实时负载、版本、延迟和权限不从这些文件恢复。未配对槽位的文件会使整机导入失败。解除二号站配对时只清除它自己的历史。第 19 版及更早的记录按旧规则重放，当时丢失的历史无法补回。

用 `go test ./cmd/station -run '^TestStationSeen'` 复核部分上报、目录往返和混合版本。第 21 版开始可单独检查在线网关，未启动宿主机定时服务。

## 单轮巡检

[第 61 组](ASSISTANT-POLL.md)用已启动的二号站测试。在主机管理入口执行一次 `fw-compat` 会向现有的本地站端读取状态。没有连接时不会创建新进程。巡检分别检查工作区与站号，不改变档位、默认站点、配对或任务授权。暂存上传结束后，直接查询就能看到当前传输。只有巡检写下的最近状态可以随目录迁移，暂存文件本身不会因此持久化。

也可明确提供一批合成观测，检查临界时间和故障。下列例子在默认会话中运行。

```jsonl
{"op":"admin","admin":{"argv":["fw-compat"],"payload":{"computeSeen":[{"id":"ws01","slot":2,"body":{"online":true,"last_xfer":{"kind":"put","bytes":19,"ms":2,"at":"2023-11-14T22:13:20Z"}}}]}}}
{"op":"advance","seconds":59}
{"op":"admin","admin":{"argv":["fw-compat"],"payload":{"computeSeen":[{"id":"ws01","slot":2,"body":{"online":true}}]}}}
{"op":"advance","seconds":1}
{"op":"admin","admin":{"argv":["fw-compat"],"payload":{"computeSeen":[{"id":"ws01","slot":2,"body":{"online":true}}]}}}
```

- 显式数组替代当轮实时探测，包括空数组。支持每个工作区 1 至 3 号站。同一批中编号重复或超限时整批拒绝。
- 离线、无响应或 `writeFailed: true` 跳过对应站。传输字段不合规时沿用上一次有效传输。一个站的故障不会阻断其他站。
- 只持久化确实变动的记录。管理命令不输出巡检写入数。普通整机迁移只导出已配对槽位的历史。
- 原部署由宿主机按 30 秒间隔触发。本地每次调用只执行一轮。`advance` 移动模拟时钟，不会把旧的在线读数当成新心跳。

[新配对的站号](ASSISTANT-REFUSAL.md)会删除配对前的临时观测、等待和最近传输。已登记的其他电脑保留各自的观测。

工作区列表按已配对站点计算在线比例，不把未配对的临时观测计入总数。只有在线站全部暂停才显示暂停。仅一台电脑且已离线时，按最近在线时间显示离线时长。原部署的列表有短时缓存，本机列表直接按本地观测汇总。

## 协议和显示范围

`DecodeTelemetryFrame` 逐帧处理内存中的协议字节。四字节大端长度后是最多 1 MiB 的 JSON 消息。半帧消耗零字节，非法帧返回协议错误，非应答或缺少对象正文的消息消耗一帧并返回空观测。它不打开连接或发起请求。

| 指标 | 接受范围 |
|---|---|
| `rtt_ms`、`since` | 1 至 10000000 毫秒，UTC 整秒时间 |
| `last_xfer` | `put` 或 `get`，正整数字节数和毫秒数，UTC 时间。面板只显示两个数均不超过 2⁵³−1 的记录 |
| `workload` | 1 至 16 个并发任务、10 至 100 的 CPU 百分比、512 至 1048576 MiB 内存，以及不超过 24 项的 `running` 数组。逐条筛选标识、短任务名和运行或取消中状态 |
| 版本提示 | 三段非负整数版本。仅显示高于当前版本的候选。Windows 读取 `windowsVersion`，macOS 需同时提供 `macVersion` 和 `macBytes`，大小至少 1 字节且不超过 64 MiB |

优先使用明确上报的 `update_target`。缺少目标时，低于 0.37.7 且上报虚拟机文件支持的版本按 macOS 处理，其余高于 0.6.0 的版本按 Windows 处理。未知目标不提示。这里使用已提取的合成版本和大小，不读取安装包，也不执行更新。

可用 `go test -run 'TestTelemetry|TestZoneTelemetry' ./workspace ./cmd/station` 复核分帧、历史、状态合并、权限隔离、面板字段和恢复。

## 过期和暂时离线

同一工作区通过 `stations` 标记某台电脑离线、上线或暂停时，丢弃该站旧的实时读数。原配对的最近在线时间和上次传输仍然可查。另一台电脑完成任务不会刷新这一台的时间。解除配对才移除对应槽位的历史。用空观测对象显式清除整批数据的行为不变。

第 17 版起，截止时刻到达时撤下之前缓存的在线回报。此后如果模拟网关新报在线，管理端和助手可以同时显示在线且已过期。过期期间有效任务档位仍为空，新的任务不会获准。成功续期消除到期限制，工作区授权仍需单独检查。

用 `go test ./workspace ./cmd/station -run '^TestStationPolicy'` 复测。用 `2578a18` 生成的历史存档测试还核对了 4 条原记录保持不变、追加 14 条第 18 版记录、5 个会话中重启后的观测和解除配对后的清理。完整复现该升级测试需要旧程序。
