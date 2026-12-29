# Orca 运行时与更新回放

`workspace.OrcaRuntime` 是一台合成主机共享的内存状态。它不查询系统、网络、日志或进程，也不执行下载、安装和服务操作。保留同一个实例调用 `Apply(action, input, manager.List())`。零值表示没有已知版本、版本缓存或更新任务，默认模拟更新脚本可用。

## 回放

以下为标准输入中的四条独立合成事件。摘要字符串仅供格式校验，不对应真实软件包。

```jsonl
{"op":"admin","admin":{"argv":["orca-runtime","status"],"payload":{"installed":"1.4.249","latest":"1.4.297","sha256":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa","units":{"ws01":{"mainPid":21,"exe":"/opt/Orca/app (deleted)"}}}}}
{"op":"admin","admin":{"argv":["orca-runtime","update"]}}
{"op":"admin","admin":{"argv":["orca-runtime","run"]}}
{"op":"admin","admin":{"argv":["orca-runtime","status"]}}
```

| 操作 | 结果 |
| --- | --- |
| `status` | 返回 `installed`、`latest`、`checkedAt`、`newer`、`ready`、`running`、`stale` 和 `job`。无观测输入时保持只读，时间推进不会触发查询。 |
| `update` | 强制从上次提供的合成发布信息重新判断版本，记录提交时运行的编号，返回 `started`、`from`、`to` 和 `restart`。后续 `run` 只使用该任务已记录的目标。 |
| `run` | 按获取校验、暂停、安装、恢复四步推进。实际暂停名单按本次传入的工作区与通讯区状态重新确定。成功返回 `ok`、`installed` 和 `restarted`。 |
| `restart-stale` | 检查处于运行、停止、失败状态的单元，批量更新有差异的合成单元文本，再逐个暂停和恢复旧进程。返回 `restarted` 和 `rewritten`。 |

## 观测与状态

- `Now` 使用会话提供的 Unix 秒数。显式观测会检查缓存，成功缓存 1800 秒，失败缓存 300 秒。时钟回退或到达期限时使用当前合成源。任务运行期间只展示已缓存的版本信息，暂不判断旧进程。
- 发布版本必须有 2 至 4 个数字段，每段 1 至 6 位，`sha256` 须为 64 位小写十六进制字符串。`OrcaNewer` 比较版本开头最多四个数字段，短版本补零，忽略软件包后缀。这里没有实际载荷或签名验证。
- `installed`、`latest` 与 `sha256`、`scriptMissing`、`job`、`activeState`、`result`、`lines` 和 `units` 可提供合成事实。`running` 可为单次观测显式指定活动编号。默认使用传入的运行中记录，并剔除未能恢复的主服务。`job` 的目标、摘要或时间无效时不展示任务。仅保留指定前缀的最近 12 行，每行最多 300 个可打印字符。
- `units` 按 `ws01` 至 `ws08` 索引。仅当记录为运行中、`mainPid` 大于 1，且 `exe` 以 `/opt/Orca/` 开头并以 ` (deleted)` 结尾，或显式的 `path` 与 `template` 中的 `Environment=PATH=...` 不匹配时，才判为旧进程。`current` 表示合成的现有单元文本，缺失时不重写。禁止传入真实进程环境、凭据或用户资料。
- `Revision()` 用于识别有副作用的失败事件。`Trace()` 返回最近一次执行或旧进程重启的合成步骤。`Down(id)` 显示入口不可用，`Forget(id)` 清除对应编号的现场观测，供重新分配或明确完成服务重启时调用。管理器的工作区记录不由本模块修改。

## 故障与恢复

`fetchFailed` 使获取阶段失败，所有区保持运行。`installFailed` 会保留上一次已知版本，并依次恢复已经暂停的区。遇到 `pauseFailed` 会尝试恢复转发、核对入口并继续处理其余各区。即便整体返回失败，成功安装的新版本仍然保留。`proxyStartFailed`、`entryFailed` 和 `resumeFailed` 可模拟入口未恢复。入口不可用时进程可能依然活跃，消息投递需另行检查 `Down`。

更新任务占用时，新的更新或重启旧进程请求返回忙碌。控制错误复用 `SetupError` 的固定代码、步骤和提示。模块不读取真实包安装后状态，部分安装的细节须由后续合成观测提供。

在仓库根目录运行 `go test -count=1 ./workspace -run '^TestOrcaRuntime'` 可检查版本、缓存、任务校验、旧进程筛选、暂停与恢复顺序及失败处理。
