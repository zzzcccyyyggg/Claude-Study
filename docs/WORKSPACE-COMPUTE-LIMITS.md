# 离线刷新工作区算力上限

在已有的普通合成副本上运行 `workspace-ctl --offline-root ABS -- fw-compat`。`ABS` 代表副本的本地绝对路径。命令继续刷新通信区名单，并按副本内的 `etc/workspace-mgr/limits.conf` 核对已保存的固定任务策略。

## 文件变化

| 输入 | 刷新结果 |
| --- | --- |
| `COMPUTE=off` 或未提供 `COMPUTE` 行 | 将已有 `policy.json` 的 `server` 和 `set` 都置为空数组。缺少整个配置文件也按关闭处理。 |
| `COMPUTE=task` | `server` 为 `["task"]`。保留已有的有效固定任务选择，已清空的 `set` 仍为空。重新授权需要显式执行 `compute set`。 |
| `COMPUTE_STATIONS=1`、`2` 或 `3` | 更新已有发布清单的 `max`，不删减原有高号槽位。省略该行时上限为 3。 |
| 已到期 | 将原有槽位的 `expired` 改为 `true`。保留原先已标记过期的槽位。 |

按编号遍历，跳过通信区、拆除中、已拆除或从未保存策略的工作区。只修改 `var/lib/workspace-compute/wsNN/policy.json` 与已经存在的 `run/workspace-compute/wsNN/stations.json`。私有注册表、首选站号、本地偏好、配对、历史和工作区清单保持不变。仅有预留标签的槽位不会变成已配对电脑。

`data.computeLimits` 按实际改动的工作区计数。同一套同时发生策略裁剪和清单更新时只计一次。与 `commControl` 一样，零值省略。存在可处理的策略或检查策略文件出错时，`scope` 为 `offline-contact-and-compute-files-only`。只有名单检查时沿用 `offline-contact-files-only`。

## 拒绝与恢复

如果只有[已保存的站点模式或备注](WORKSPACE-REPUBLISH.md)尚未发布，可以按原有配对和截止时间补发。缺失的配对、期限不符和待处理的本地状态不能据此修复。配置可包含[四项主机资源](WORKSPACE-INSTALLED-PROFILE.md)。

带索引或历史的副本在写入前整体拒绝。某一套出现配置歧义、超出固定任务上限、注册表冲突、未处理的 `limitsPending`、不安全的链接或写入失败时，其编号进入 `data.failed`，其他编号继续处理。处理完后核对该数组，修复出错的合成文件再运行即可。更新两份文件时先写公开清单，若保存策略遇到冲突，只回滚仍与本次写入相同的清单。该保护针对命令捕获的写入失败，不保证跨文件断电原子性。

只有策略、尚未配对的普通副本可以[首次导入](../cmd/station/zones_host_policy.go)。配置必须明确声明 `COMPUTE=task`，或明确声明 `COMPUTE=off` 且策略的 `server` 和 `set` 同时为空。导入只在内存中补空登记表，源目录不变。刷新时缺少配置按关闭处理，首次导入仍要求有且只有一条明确的声明。再次启用并刷新后，授权仍为空。

## 原版依据与差异

[compat.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/compat.py) 第 185–206、236–244 行调用限额刷新并汇总非零计数。[compute.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/compute.py) 第 259–283 行按编号取原选择与安装上限的交集，第 553–580 行生成公开清单。

离线实现只采用现有公开清单中的槽位，缺清单时不会从密钥或注册表推断配对。它也不会恢复已经标记过期的槽位，或用缺省值覆盖损坏的策略。跳过原版依赖账号、密钥、系统服务或网络的步骤，包括地区投影、属组设置、网关通知、在线探测及防火墙操作。

## 复测

`python -I -B scripts/workspace_compute_limits_compare.py --roundtrip --json` 校验归档摘要，提取原版策略与清单函数，并把文件和受阻编号放在内存中对照。实测 9 次刷新计数为 `[2,0,1,4,1,0,1,0,1]`。其中前两次有一个工作区受阻，解除后仅重试该编号。清单补发后再跑一次没有重复计数。关闭与重新启用分别进行一次站端导入、导出和再次导入，两轮文件数均为 `8→21→21`。二号、三号槽位及首选三号均保留。

`go test -count=1 ./workspace -run '^TestOfflineRootComputeLimits'` 覆盖多区隔离、上限切换、过期保护、冲突回滚、索引及链接检查。符号链接子项仅在 Unix 运行。
