# 查看工作区副本的整机容量和功能设置

若目标工作区已经拆除，先核对[历史配属的有限例外](WORKSPACE-RETIRED-SUMMARY.md)。这里只读取静态汇总，不能恢复绑定或授权。

在导入前用 `workspace-ctl --offline-root ABS -- host-status` 检查普通目录或带索引导出。把 `ABS` 换成已有合成目录的本地绝对路径。命令无参数，返回一行 JSON。`data.scope` 固定为 `offline-record-only`。

例如，副本只有一个运行中的工作区和一个通信区，工作区保存了 6144 MiB 的配额。同时设置 `MAX_RUNNING=0`、`COMM=private`、`COMPUTE=task` 和 `COMPUTE_STATIONS=2`，不提供处理器和内存样本，可得到以下结果。

```json
{"ok":true,"data":{"scope":"offline-record-only","capacity":{"memAvailableMB":null,"maxRunning":0,"maxShared":1,"reservedPorts":[],"cpuCores":null,"memTotalMB":null,"memReserveMB":768,"memAllocatableMB":null,"memCommittedMB":6144,"defaultCpus":2,"defaultMemoryMB":3072,"minMemoryMB":1024},"features":{"comm":true,"private":true,"group":false,"valid":true,"compute":{"enabled":true,"tiers":["task"],"valid":true,"stations":2}}}}
```

如果已有[通信软件清单](WORKSPACE-COMM-STATUS.md)，还会返回 `data.commPackages`，指出缺哪些文件和能否确认桥程序具备执行位。缺少清单时沿用原有输出。

## 如何读容量

| `data.capacity` 字段 | 来源与含义 |
| --- | --- |
| `memCommittedMB` | [原版 resources.py 第 165–194 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/resources.py#L165)按 `committed_mb(records, running=())` 汇总。普通工作区只有 `starting`、`running`、`stopping` 占用配额。通信区、已停止、失败、拆除中和已拆除的记录都不计入。旧记录缺少大小时按 3072 MiB。空清单为 0。 |
| `maxRunning`、`maxShared`、`reservedPorts` | [原版 hoststatus.py 第 123–173、256–264 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/hoststatus.py#L123)读取 `etc/workspace-mgr/limits.conf`。省略两项上限时分别为 `null`、1，显式 0 保留。多行预留端口取并集并排序，空值或无效端口列表在原版状态中均显示 `[]`。 |
| `memReserveMB`、`memAllocatableMB` | [原版 resources.py 第 124–143、229–252 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/resources.py#L229)缺省预留 768 MiB，非法值为 `null`。可分配量为总量减预留，最低为 0。任一输入缺失时为 `null`。 |
| `cpuCores`、`memTotalMB`、`memAvailableMB` | 只用副本中的可选合成样本 `proc/cpuinfo` 和 `proc/meminfo`。核数沿用[离线调额](../workspace/offline_resize.go)的独立处理器编号计数。原版读取主机核数，这里省去该调用。内存按 kB 除以 1024 取整。缺少可用样本时相应值为 `null`。 |
| `defaultCpus`、`defaultMemoryMB`、`minMemoryMB` | [原版 config.py 第 18–23 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/config.py#L18)给出的默认 2 核、3072 MiB 和最低 1024 MiB。 |

已分配量只用于核对清单。原版还可以把实际运行的服务编号并入计算，副本无法确认这些服务。这里不报告 `running`、`sharedRunning`、准备检查、安装状态、占用现场、磁盘或 SSH 信息，也不根据这些数值批准启动或分配。

## 功能和端口范围

`data.features` 沿用 [features.py 第 16–42、65–112 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/features.py#L16)。`comm/private/group/valid` 描述通信功能，`compute.enabled/tiers/valid/stations` 描述算力档位和站数。缺省允许私聊和群聊、关闭算力、站数为 3。站数写错时显示 1。展示 `script` 或 `native` 配置不会开放权限，也不放宽普通导入和编辑校验。

原版的[端口组](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/portgroup.py#L16)来自管理服务配置。`--offline-root` 会先核对[副本中的可选管理配置](WORKSPACE-PORT-GROUP.md)。有配置时按 `portGroup` 读取预留项。缺少该文件时沿用[普通导入规则](../cmd/station/zones_host_files.go#L125)，按清单中未拆除记录的端口确定组，忽略已拆除记录的旧端口。没有此类记录且出现 `RESERVED_PORTS` 时，读取副本内可选的 `study/host.json` v1 索引的 `empty_port_group`。没有组号时按第 0 组。跨组未完成迁移或所需组号无效时返回 3。整份索引校验由 `station -offline-host-import` 负责。

## 只读边界和复测

[入口](../workspace/offline_host_status.go)只使用显式目录，不读标准输入、不取主机时钟、不接入账户、密钥或系统服务、不创建锁。清单上限为 512 KiB，配置和样本各 1 MiB。额外参数返回 2，状态目录不可用或功能文件不能安全读取返回 3，清单缺失或损坏返回 6。空目录不等于包含空 `workspaces` 对象的合法 v1 清单。

`python -I -B -X utf8 scripts/workspace_host_status_compare.py --roundtrip --json` 在临时目录禁下载构建两个程序。[对照脚本](../scripts/workspace_host_status_compare.py)校验归档摘要，执行原版容量、功能及预留读取函数，数据由内存中的合成清单和文件提供。未执行完整的原版主机检查。

实测 39 次离线 CLI 调用，其中 35 次对照原函数，4 次预期拒绝。28 次站端离线调用验证 6 份双区目录和 1 份保留非零端口组的空清单。复核导入、导出、索引重开前后的文件内容、时间与容量字段。站端模拟环境在未配置 `MAX_RUNNING` 时显示 4，普通副本查询保留原版的 `null`。站端实验机的处理器和内存默认值不回填副本。

`go test -count=1 ./workspace -run '^TestOfflineRootHostStatus'` 另测跨组清单、显式零值、损坏输入修复、只读锁以及硬链接和符号链接。

Windows 定向测试通过，符号链接子项只在 Unix 上运行。另在无网卡的一次性 Linux 内存客机中以 UID 1000 运行这 4 个测试，含硬链接和符号链接两个子项，全部通过。`--roundtrip` 本身不启动客机。
