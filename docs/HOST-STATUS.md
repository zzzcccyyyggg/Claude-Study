# 主机准备检查

`host-status` 汇总隔离区和微信通信区共用的宿主条件。结果中的 `prepared` 只表示九项检查是否通过。默认值来自离线样例，不能证明运行程序的电脑具备这些条件。检查过程中不访问宿主配置、不启动命令、不联网，也不会修改工作区。

需要读取现有根目录时，可以运行 `workspace-ctl --observe ABSOLUTE_ROOT`。该入口只读调用方明确指定的根目录，逐级拒绝 symlink，不默认读取当前系统根目录，也不执行服务、账号、网络或挂载操作。缺失项会按观察结果进入 `missing`，不能替代真实安装和 systemd 验收。

## 在三区入口复测

向 `station -offline-zones` 逐行输入以下两条事件。

```jsonl
{"op":"admin","admin":{"argv":["host-status"]}}
{"op":"admin","admin":{"argv":["host-status"],"payload":{"cpuCores":8,"meminfo":"MemTotal: 8388608 kB\nMemAvailable: 1048576 kB","limits":"MAX_RUNNING=2\nCOMM=private\nCOMPUTE=task","running":"ws02.service\n","catalogError":true,"disk":{"freeMB":3500,"totalMB":10000}}}}
```

- 首条调用 `Manager.HostStatus()`。`data.capacity` 和 `data.occupied` 沿用 `HostInventory()` 的工作区清单。`features` 取管理器当前设置，普通环境和专用临时 VM 环境可用的计算档位不同。九项检查来自 `ReadyHostStatusSnapshot()`。默认没有软件包缓存、磁盘统计或外部出口观察，清单报告缺包、磁盘容量为 `null`、默认出口为 `false`。
- 第二条使用显式快照，省略项按空观察处理，整份快照只用于这次查询。结果应包含 `memAvailableMB=1024`、`mihomoDefault=null` 和 `disk.freeMB=3500`。九项检查中只有 `userns` 通过，`prepared=false`，管理命令本身仍可成功。

Go 调用方也可以从就绪样例出发，单独验证一个故障。

```go
s := workspace.ReadyHostStatusSnapshot()
s.FirewallOK = false
report, err := workspace.SummarizeHostStatus(s, []workspace.Record{})
// err == nil，report.Prepared == false，report.Missing 只有 "firewall"
```

## 阅读报告

`checks` 的每项含 `ok` 和 `detail`。`missing` 按下表顺序列出所有失败项。命令失败与读取成功但内容不符采用不同提示。输入中的原始配置或命令输出不会作为诊断正文回显。

| 检查键 | 合成观察字段 | 判定范围 |
| --- | --- | --- |
| `os` | `osRelease`、`machine` | Ubuntu 22.04、24.04、26.04 和 x86_64，后两个版本标记实验性。系统版本先于架构判断。 |
| `pam` | `pamInstalled`、`pamSSHD` | 模块是否存在，忽略注释后比较首个匹配项及公共会话包含行。 |
| `sshQuiet` | `sshdOK`、`sshd` | 按首个普通空格分隔键值，保留重复行，核对记录策略。读取成功时另汇总数字端口并去重排序。 |
| `ipForward` | `ipForward` | 去掉两端空白后应为 `1`。 |
| `routeLocalnet` | `routeLocalnetAll`、`routeLocalnetDefault` | 两项都应为 `0`。 |
| `userns` | `userns` | 空值和 `0` 均通过。 |
| `dnsFile` | `dnsFile` | 缺失、格式错误、地址范围错误和行数错误分别提示。保留 1 至 3 条有效地址的原顺序和重复行。 |
| `runtime` | `runtime` | 是否观察到可执行的运行时。 |
| `firewall` | `firewallOK`、`firewall` | 观察成功后按四个固定标记检查基线。不解释或执行规则。 |

其他字段提供上下文，不参与 `prepared` 的判断。

- `capacity`、`occupied` 复用 `InventorySnapshot`。`running` 与 `sharedRunning` 分开统计。`storeError=true` 或 Go 传入 `nil` 记录时把运行中的服务计为工作区，`memCommittedMB` 为 `null`。传入已知的空切片则已占用内存为零。
- `features` 的 `comm`、`private`、`group`、`valid` 和 `compute` 来自同一份 `limits`。`compute` 另含 `enabled`、`tiers`、`valid`、`stations`，详见[安装功能](HOST-FEATURES.md)。
- `desktopPackages` 从 `installed` 的制表符分隔记录和 `chromeFiles` 判断，版本问题单列。`commPackages` 从清单文本 `commSpec`、已缓存的文件名 `cached` 和 `bridgeInstalled` 判断。缺失或损坏的清单返回不同的 `problem`，不会尝试安装。
- `diskQuota` 固定为“未限制”。`disk` 使用给定的 `freeMB`、`totalMB` 和固定的 4000 MB 提示门槛。未观察时前两项为 `null`。负数或可用量大于总量的合成数据会被拒绝。
- `mihomoDefault` 表示 `defaultEgress` 或 `defaultWasSet` 至少一项为真。目录不可读用 `catalogError=true` 表示，此时返回 `null`。`hostProxy.files` 最多列出五个合成标签。

## 验证范围

```sh
go test ./workspace -run '^TestHostStatus' -count=1
```

[四个公开测试](../workspace/hoststatus_test.go)覆盖全部 512 种检查组合、固定诊断文字、不可读状态和管理器投影。私有验收另对照了留存的 `hoststatus.run` 与相关函数，719 份合成输入的完整 JSON 结果一致，其中包含上述 512 种组合。系统调用、状态目录、默认出口清单和磁盘计数均由测试提供。DNS 和代理沿用离线的 `lab-public4-a`、`lab-private4` 等地址分类标签，不解析真实地址。端口汇总只保留可用 Go `int` 表示的非负十进制整数。该对照未覆盖真实主机探测、真实软件版本验证或启动服务。
