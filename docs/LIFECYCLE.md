# 工作区启停、容量与故障重试

在仓库根目录运行 `python scripts/lifecycle.py`。脚本构建本地站端，在临时专用目录中进行 53 次交互，跨 3 次进程重启核对管理命令、面板详情、容量和通讯区配属。所有服务和阶段回执均为合成数据。测试不会调用宿主服务、探测网络、操作账户或配置桌面。

## 如何读状态

`state` 表示最近一次管理操作留下的记录。`derivedState` 由主服务、监听状态和已启用的桌面组件共同判定。`serviceLive` 单独记录主服务是否在运行。再看 `failedStep` 和 `lifecycle.trace` 可以定位哪一步留下了这个状态。

| 模拟故障 | 记录 | 现场 | 主服务占用容量 |
| --- | --- | --- | --- |
| 从停止状态启动，整机准入未通过 | 保持原值 | 保持原值 | 否 |
| 桌面没能启动 | failed | failed | 是 |
| 全部服务已启动，最后的启用操作失败 | failed | running | 是 |
| 停机时转发已停，主服务未能停止 | failed | failed | 是 |
| 服务均已停止，最后的停用操作失败 | failed | stopped | 否 |

当记录为 `failed` 时，现有的通信和任务授权检查仍会拒绝新分派。关联的旧任务及回执保留，修复后按原会话继续。健康查询不会改变记录或确认回执。

## 本地回放

用 `go run ./cmd/station -offline-zones` 启动预置环境，逐行输入下列事件。

```jsonl
{"op":"admin","admin":{"argv":["stop","ws01"]}}
{"op":"admin","admin":{"argv":["start","ws01"],"payload":{"failAt":"desktop"}}}
{"op":"admin","admin":{"argv":["status","ws01"]}}
{"op":"panel-api","api":{"method":"GET","path":"/api/workspaces/ws01"}}
{"op":"admin","admin":{"argv":["host-status"]}}
{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces/ws01/start"}}
{"op":"admin","admin":{"argv":["status","ws01"]}}
```

模拟故障只通过管理命令的 `payload` 提供。面板沿用原来的启停请求。详情和列表增加独立的健康字段。对于从未产生阶段回执、主服务未运行且无失败步骤的记录，管理命令 `status` 保留原来的基础记录形状。Go 调用方用 `Manager.LifecycleStatus(id)` 始终可读完整视图。

- `Manager.StartObserved(id, raw)` 与 `Manager.StopObserved(id, raw)` 每次处理一个完整尝试。省略回执表示各阶段均成功。未知字段、重复键、无效阶段和不适用的失败点会被拒绝。
- `failAt` 指定首次失败的位置。`exitCode` 仅在指定失败点时可用，范围 1 到 255，默认 1。停止时接受 5，表示对应单元已不存在。
- `firewallFailed` 模拟启动前的整机检查失败。检查在写入 `starting` 之前完成，先前的失败现场也会保留。启动已占用容量的同一个实例不会重复计算名额。其他工作区仍须通过数量及已分配内存检查。通讯区单独计数，检查可用内存能否覆盖软上限和余量。
- 启动阶段按顺序为 `network`、`isolation`、`service`、`environment`、`port`、`forward`，接着根据安装及开关进入 `desktop`、`rdp`、`rdp-port`、`rdp-forward`、`browser`，最后是 `enable`。通讯区在最前面多一步 `control`，`controlChanged=true` 时再执行 `reload`。`browserReady=true` 表示可用的浏览器桌面组件，未部署时不要求它运行。已部署的组件在重试时默认仍可用。
- 停止按 `browser`、`rdp-forward`、`rdp`、`desktop`、`forward`、`service`、`disable` 推进。未准备桌面环境时跳过前四步。已准备的桌面即使关闭开关也检查残留，停止后保留网络阶段的就绪信息。
- 进入启停流程后发生阶段失败会返回 `changed=true`，已完成的部分继续生效。使用专用目录保存回放时，这种失败也会写入历史。原有历史按各自版本回放，旧记录未描述的服务细节从已知状态推导。

## 验证边界

合成回执覆盖阶段顺序、拒绝、重试、组件状态、服务残留和容量。不模拟真实连接、系统服务的等待时长、可选附属服务内部故障或断电后的落盘完整性。管理操作中的失败步骤只使用固定分类。例如通讯区控制同步失败向调用方说明微信桥开关错误，保存的失败步骤沿用原状态表中的「内部错误」。

运行 `go test ./workspace ./cmd/station -run 'TestLifecycle|TestObservedLifecycle'` 可复查投影、准入、旧记录兼容及失败后的重放。
