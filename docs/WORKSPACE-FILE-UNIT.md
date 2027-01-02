# 用离线副本核对文件通道的服务文件

在普通工作区副本里，管理员可能已关闭文件组件，但服务文件仍在。反过来，刚给停机工作区记下开启选择，也可能还没有服务文件。先看清单，再查同一编号的保存状态。`ABS` 表示本地合成副本的绝对路径。

```text
workspace-ctl --offline-root ABS -- files-list
workspace-ctl --offline-root ABS -- status ws01
```

两个命令的 `data.scope` 均为 `offline-record-only`。如果副本提供 `etc/systemd/system` 目录，查询会在这个目录内核对由编号推导的 `ws01-files.service`。不读服务文件内容，也不执行其中的命令。

| 观察结果 | `files-list` 中该行的 `files.unit.present` | `status ws01` 的 `files` |
| --- | --- | --- |
| 文件是单一链接的普通文件，包括空文件 | `true` | 返回 `unit.name`、`unit.present: true`、`port`、`syncDir` |
| 目录可核实，但相应条目不存在、是目录或为末级符号链接 | `false` | 返回相同字段，`unit.present` 为 `false` |
| 目录未提供、父目录经过链接、文件有多个硬链接或无法核实 | 省略，保留 `unit.name` | 省略 `files`，保持原有查询结构 |

这里的 `false` 只说明副本指定目录下没有符合要求的普通文件。即使目录是空的，也不能据此推断原主机的安装情况。`status` 仍不显示用户名、内部地址、授权明细或服务在线状态。[文件清单](WORKSPACE-FILES-LIST.md)沿用原来的工作区用户等静态字段。清单按编号排序，跳过拆除中和已拆除记录。

## 开关和撤权怎样判断

- `components.files` 是保存的组件选择。`files.unit.present` 只描述该编号的服务文件。两者可以不同。`port` 和 `syncDir` 是固定配置值，不说明端口正在监听。
- 通信区的 `xfer` 是它与目标工作区的互传记录。检查目标的服务文件时使用目标工作区编号。通信区自己的服务文件属于通信区，不能证明目标已就绪。
- 换掉联系人后，已撤销的私聊失去原路由。关闭目标文件组件后，新传递被拒绝。明确撤销文件授权后，即使重新开启组件并保留服务文件，授权也不会恢复。这里验证的是[内存管理器与合成清单的组合](../workspace/offline_file_unit_test.go#L155)，没有执行真实投递或修改系统权限。

两项查询都不创建写锁，不更新清单、索引或历史，不读取用户文件或凭据。索引一致性仍由站端核验。`files-info` 和 `set-component ws01 files off` 在此入口仍返回 2。原版前者会准备专用账户和通道配置，后者会请求停止服务。离线查询不执行这些操作，也不代替 H4 的实际挂载、ACL 及撤权验收。

## 原文依据

| 留存明文 | 采用的规则 |
| --- | --- |
| [config.py 第 24 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/config.py#L24)、[state.py 第 164 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/state.py#L164) | 目录固定，单元名由工作区编号推导。忽略记录自带的路径及单元名。 |
| [files.py 第 327–348、362–367 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/files.py#L327)、[runner.py 第 106–108 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/runner.py#L106) | `present` 单独检查普通非符号链接文件。`ok` 需要运行和监听观测，离线省略。目录缺失时保留未知、多硬链接时省略观察是副本额外限制。 |
| [files.py 第 444–461 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/files.py#L444)、[lifecycle.py 第 704–705 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/lifecycle.py#L704) | 清单和单区状态均采用同一个文件通道快照。只有 `files-info` 会先准备通道。 |
| [components.py 第 74–105 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/components.py#L74)、[files.py 第 278–285 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/files.py#L278)、[filelink.py 第 139–152 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/filelink.py#L139) | 保存选择、停用服务、撤销互传分开处理。 |

## 复测

```sh
python -I -B -X utf8 scripts/workspace_file_unit_compare.py --json
go test -count=1 -run '^TestOfflineRootFileUnit' ./workspace
go test -count=1 -run '^Test(OfflineRoot(FileUnit|FilesList|Component|RetiredSummary|RecordStatus|CLI)|FilesListAndInfo|FilesObservation|RouteIsolationAndWithdrawal|FileLinkEnableChecksBindingAndComponent)' ./workspace ./cmd/workspace-ctl
go vet ./workspace ./cmd/workspace-ctl
```

[专项脚本](../scripts/workspace_file_unit_compare.py)禁用下载后编译本仓库的 `workspace-ctl`。它先核对留存摘要，再严格匹配并提取 `files.status` 中的 `present` 表达式与 `Files.is_regular_file` 的返回表达式，使用内存文件谓词与既有纯函数计算期望结果。没有导入整份原版模块或执行任何服务。每次查询均比较完整 JSON、查询前后的文件内容、路径和修改时间。

- Windows 本轮共 23 次 CLI 查询，全部只读。6 次清单累计 36 行，7 行存在、22 行不存在、7 行不可核实。前 29 行直接对照原文表达式，另 7 行核对离线省略规则。17 次单区状态中 14 次带样本。场景包括未提供目录、空目录、混合状态、撤销互传、多硬链接、解除硬链接后带合成索引标记的副本。索引标记只用于验证查询不会改写文件。
- 新增 6 个 Go 测试，Windows 通过 5 个，跳过 `TestOfflineRootFileUnitSymlinks`。扩大至上面的两包定向范围后，共通过 34 个测试函数和 28 个子项，含新增用例。`go vet` 通过。
- 两包范围内，Windows 跳过的 3 个函数为 `TestOfflineRootFileUnitSymlinks`、`TestOfflineRootRecordStatusAgentUnixLinks`、`TestOfflineRootRetiredSummaryLinkedMarkers`。另跳过 3 个子项 `TestOfflineRootComponentWriteGuards/symlink`、`TestOfflineRootFilesListRejectsLinks/linked-state`、`TestOfflineRootRecordStatusBlocksLinkedSamples/linked-tree`。
- 已交叉编译 Linux/amd64 的工作区测试和命令行程序。客机可用 `-test.run '^TestOfflineRootFileUnit' -test.v` 复核新增用例，尤其是父目录链接与末级链接的不同处理。上述 Windows 结果不包含 Linux 运行。
- 原有 `workspace_files_list_compare.py`、`workspace_record_status_compare.py`、`workspace_agent_status_compare.py` 的默认查询分别为 7、9、25 次，均通过。旧脚本本轮只使用 `--json`，未启用站端往返。
