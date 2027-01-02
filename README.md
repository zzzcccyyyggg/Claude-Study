# Claude-Study · 三区离线复原版

**v0.1.77-offline**　[本轮变化](docs/RELEASE-0.1.77.md) · [源码来源](docs/ORIGINAL-DEPLOYMENT-ARCHIVE.md) · [复测记录](docs/VALIDATION-0.1.77.md) · [使用指南](docs/SCENARIOS.md) · [未完成事项](TODO.md)

这套程序把微信通信区、隔离区和算力站放在一起运行。可以从一条模拟私聊开始，让指定工作区把附件交给一台电脑打包，再以原联系人的身份领取 ZIP。文件会实际读写、打包和校验。微信收发与助手答复使用测试输入。

**当前适合本机演示和离线对照。** 真实微信、外部助手、跨机登记和整机安装还不能连续交付。完整范围和证据见[项目总览](docs/PROJECT-STATUS.md)，下一步先做 [P0 实机联调](TODO.md#p0-实机联调)。

完整的文件交付可看[第 85 组跨区取件](docs/WORKSPACE-FILES-DELIVERY.md)。乙区私聊提交一份 CSV，一号站打包，重启后仍由原会话领取。要看失败时各方能看到什么，可运行[第 86 组双助手查单](docs/PC-JOBS-DETAILS.md#第-86-组查单)。同站一项成功、一项失败，两次查询只显示各自任务的说明。

还可以从群里发起[一次自检](docs/PANEL-GROUP-TRIAL.md)，观察消息交给哪个工作区、在哪台电脑执行、回给谁。多个工作区需要[明确配属](docs/PANEL-COMM-CREATE.md)。若在另一个窗口切换了电脑，先切回原站，再点「待处理」继续原任务。

若想看任务为什么排队，运行[第 98 组](docs/STATION-VM-CAPACITY.md)。两位助手共用二号站，先启动的虚拟机占满额度，自检在关机后沿用原编号继续。若任务已经提交、回执还没拿到就重启，见[第 99 组](docs/ASSISTANT-LOST-JOBS.md)。原私聊只收到一次结果未知的提示。

**这一版可以复测两类故障。** [群里有人提及小号但原话已滚出画面](docs/WECHAT-GROUP-MENTION.md)时，只有原主控收到提醒。[工作区已启动、文件服务却不可用](docs/WORKSPACE-FILE-SERVICE.md)时，管理端保留两种状态。带历史恢复后可以接着确认先前排队的附件。

## 哪些来自原版

| 依据 | 如何使用 | 去哪里核对 |
| --- | --- | --- |
| 服务器保留的明文 | 归档的 129 个文件按原始字节保留，另写离线适配器和合成测试，可直接比对 Python 与 Go 输出 | [明文树](recovered/original-deployment/) · [隔离区](docs/ISOLATION-PARITY.md) · [微信与助手](docs/WECHAT-PARITY.md) |
| 开源站端 | 保留可对应的源码和移植差异，单独核验电脑端控制命令与 `pc` 入口 | [电脑端](docs/COMPUTE-STATION-LIVE.md) · [网关](docs/COMPUTE-GATE-LIVE.md) · [pc 对照](docs/PC-SOURCE-PARITY.md) |
| 仅有二进制的路径 | 用函数位置、常量、请求与回执复原可观察行为，能在隔离环境重放的部分再做双程序对照 | [样本索引](docs/ORIGINAL-BINARY-MANIFEST.md) · [VM 工具文件](docs/VM-TOOL-PROXIES.md) · [安装和更新](docs/VM-TOOL-ARCHIVES.md) |

明文归档与复原代码分目录存放。新写的实现保留了离线限制，不能据此断言已经取得供应方完整源码。`-live` 入口只在显式构建和运行时启用，未装入体验包。

## 打开本机面板

- **已有 Windows x64 体验包**　解压后双击 `demo.cmd`。想下次继续，改用 `resume.cmd`。记录以明文保存在 `%LOCALAPPDATA%\Claude-Study-Session`，请使用测试数据。
- **从源码启动**　在仓库根目录用 Go 1.26 或更高版本运行下面的命令。

```sh
go run ./cmd/station -offline-panel demo
```

打开终端显示的本机地址，选择「自检」，再试「打包示例文件」。下载 ZIP 检查内容，点击「模拟确认」，核实原会话已收到回执。按 Ctrl+C 结束临时面板。[保留会话、空白建区和五点校准](docs/SCENARIOS.md#打开本机面板)

**想看三个区域如何交接**，可以先选「群聊自检」，再选「合并两张表」。第一条只在原群回文字。第二条会在原私聊留下汇总 CSV，预览应是东区 15 件、西区 2 件。只有群聊时看不到私聊和文件按钮。

## 三个区域如何协作

```mermaid
flowchart LR
    W["微信通信区"] -->|核对联系人、合并附件| I["隔离区与助手队列"]
    I -->|选站、提交任务| S["算力站"]
    S -->|返回文件与任务状态| I
    I -->|原会话领取和确认| W
```

| 区域 | 当前可以验证 | 代码和对照 |
| --- | --- | --- |
| 微信通信区 | 合成消息和截图、私聊与群聊、名单、去重、附件和投递重试 | [wxbridge](wxbridge/) · [接收与投递](docs/WXBRIDGE.md) |
| 隔离区 | 分区配属、资源分配、会话排队、重启恢复、文件权限 | [workspace](workspace/) · [orca](orca/) · [文件传输](xfer/) · [Linux 客机安装](docs/HOST-INSTALL.md) |
| 算力站 | 本机配对与选站、固定任务、分块续传、回执与撤权。Linux 用户端还提供 [`pc`](docs/PC-CLI.md) 命令，并校验工具链终态回执的任务编号 | [compute-gate](cmd/compute-gate/) · [pc-agent](cmd/pc-agent/) · [station](cmd/station/) · [vm-agent](cmd/vm-agent/) |

[完整调用关系](docs/SCENARIOS.md#三个区域如何协作) · [站端四个程序](docs/ARCHITECTURE.md) · [跟踪一条消息](docs/ZONES.md) · [项目总览](docs/PROJECT-STATUS.md)

## 运行联调

在 Windows x64 或 Linux amd64 上准备 Go 1.26+ 和 Python 3.10+，在仓库根目录按需选择。Go 依赖已随源码提供。复测面板的 JavaScript 交互还要让命令行能找到 `node`，否则相应用例会跳过。使用 `python scripts/check.py --require-panel` 可在缺少 Node.js 时直接报错。运行体验包和三区联调无需 Node.js。

| 目的 | 命令 | 预期结果 |
| --- | --- | --- |
| 验证基础流程 | `python scripts/three_zones.py` | 9 组，799 次交互，47 个会话 |
| 跑完整的离线联调 | `python scripts/three_zones.py --all` | 105 组，8,333 次交互，516 个外层会话 |
| 旧群消息处理中断 | `python -I -B -X utf8 scripts/wechat_group_restart.py` | [第 101 组](docs/WECHAT-GROUP-NOTICE.md)，103 次交互，15 个会话 |
| 群提及已滚出屏幕 | `python -I -B -X utf8 scripts/wechat_group_mention.py` | [第 102 组](docs/WECHAT-GROUP-MENTION.md)，136 次交互，18 个会话 |
| 文件服务单独失败 | `python -I -B -X utf8 scripts/workspace_file_service_replay.py` | [第 103 组](docs/WORKSPACE-FILE-SERVICE.md)，93 次交互，8 个会话 |
| 群提醒投递失败 | `python -I -B -X utf8 scripts/wechat_group_delivery.py` | [第 104 组](docs/WECHAT-GROUP-DELIVERY.md)，185 次交互，23 个会话 |
| 表格统计的日期与布尔列 | `python -I -B -X utf8 scripts/assistant_table_calendar.py` | [第 105 组](docs/TABLE-CALENDAR.md)，33 次交互，3 个会话 |
| 查看有文字却没有附件的原因 | `python -I -B -X utf8 scripts/wechat_missing_channel.py` | [第 100 组](docs/WECHAT-MISSING-CHANNEL.md)，首次配属尚未开通文件时仅向原私聊解释一次 |
| 提交后中断，重开并核对私聊提示 | `python -I -B -X utf8 scripts/assistant_lost_jobs.py` | [第 99 组](docs/ASSISTANT-LOST-JOBS.md)，迁移、撤权或同文回复都不会自动重派 |
| 看虚拟机如何影响自检排队 | `python -I -B -X utf8 scripts/assistant_vm_capacity.py` | [第 98 组](docs/STATION-VM-CAPACITY.md)，降额、加额、关机、取消与撤权 |
| 查批次和日期范围，重启后领取 CSV | `python -I -B -X utf8 scripts/assistant_query_extrema.py` | [第 97 组](docs/QUERY-TEXT-EXTREMA.md)，二号站处理两次查询，原私聊取回两份文件 |
| 只读核对隔离区智能体状态 | `python -I -B -X utf8 scripts/workspace_agent_status_compare.py --json` | [25 次查询](docs/WORKSPACE-AGENT-STATUS.md)，其中 22 次与归档函数对照 |
| 核对管理面板的入口和回执 | `python -I -B -X utf8 scripts/panel_examples.py --json` | [40 条原版路由和 7 条扩展示例](docs/ORIGINAL-MANAGEMENT-API-AUDIT.md#如何复查) |
| 在同一台算力站核对两位助手的任务 | `python -I -B -X utf8 scripts/assistant_job_details.py` | [成功和失败各一次，重启后继续查单](docs/PC-JOBS-DETAILS.md#第-86-组查单) |
| 单独检查隔离区安装清单 | `python scripts/host_install.py` | 4 次预览，2 个工作区、2 个通信区、10 个身份 |
| 核对文件、关机与桌面命令 | `python -I -B -X utf8 scripts/pc_vm_compare.py` | [95 组原版 VM 命令](docs/PC-VM-FILE.md)与合成回复对照 |
| 核对多站连接与端口登记 | `python -I -B -X utf8 scripts/pc_routing_compare.py` | [115 组路由和回执](docs/PC-ROUTING.md)，其中两处纠正报错站号 |
| 查看隔离区的离线站点状态 | `python -I -B -X utf8 scripts/workspace_compute_status_compare.py --roundtrip --json` | [原版六组输入及目录往返](docs/ISOLATION-PARITY.md) |
| 核对隔离区选择和固定任务授权 | `python -I -B -X utf8 scripts/workspace_task_policy_compare.py --roundtrip --json` | [15 组原版输入和 5 轮导入导出](docs/ISOLATION-PARITY.md#停机组件和固定任务授权) |
| 刷新已保存的任务上限 | `python -I -B -X utf8 scripts/workspace_compute_limits_compare.py --roundtrip --json` | [9 轮刷新和两次已有站点的目录往返](docs/WORKSPACE-COMPUTE-LIMITS.md) |
| 检查附件和提示归属 | `python -I -B -X utf8 scripts/wechat_answer_compare.py` | [8 组原版答复对照](docs/WECHAT-ANSWER.md) |
| 复核旧答复 | `python -I -B -X utf8 scripts/assistant_review.py` | [八对中断记录](docs/ASSISTANT-REVIEW.md)，核对重启与逐段确认 |
| 检查中断与重启 | `python -I -B -X utf8 scripts/pc_transfer_scale.py --via-vm` | 合成文件通过共享目录和 VM 文件协议，测试 4 次中断与最终摘要 |
| 检查源码和跨平台构建 | `python scripts/check.py` | 单元测试、静态检查、Windows x64 与 Linux amd64 / arm64 构建 |
| 核对服务器明文 | `python -I -B -X utf8 scripts/verify_original_deployment.py --syntax` | 验证 129 个文件的清单及 84 份 Python 语法 |
| 检查断网 Linux 客机 | `python -I -B -X utf8 scripts/offline_lab.py --runtime "D:\lab\linux" --jobs 2` | [13 组验收与结果判读](docs/OFFLINE-LAB.md)。需自备运行时并替换示例路径 |

[全部场景与单项命令](docs/SCENARIOS.md#运行联调) · [完整复测说明](docs/VALIDATION.md) · [客机文件系统核验](docs/HOST-INSTALL.md)

## 如何看待覆盖范围

[隔离区与通信区](docs/ZONE-COVERAGE.md#按原模块盘点)共 82 个模块，34 个已对照主要离线规则，48 个部分覆盖。[算力站](docs/COVERAGE.md)另列 20 个一级命令、34 项固定任务、18 条设置路径。部分只验证了参数、状态或模拟回执，不能由此计算整套产品的完成率。

[当前状态](docs/STATUS-SNAPSHOT.md)把已做过的实测和仍依赖外部环境的步骤分开列出。主机目录的安装、核验和回退只在独立文件系统中演练，Windows 支持预览。

### 打包到另一台 Windows 电脑

运行 `python -B -X utf8 scripts/package_windows.py`，从 `dist/` 取得源码包、Windows x64 体验包及各自的 `.sha256`。再运行 `python -I -B -X utf8 scripts/verify_release.py --rebuild`，用干净目录重建两个包并比较字节。在 Windows 上还会检查 `station`、`compute-station`、`workspace-ctl` 和 `wxbridge` 四个程序，并用重建包内的 `station.exe` 运行第 95 至 105 组。体验包未签名，解压后可直接试用。[各个启动脚本的用途](docs/SCENARIOS.md#打包到另一台-windows-电脑)

`main` 分支维护复原源码、明文归档、合成样例和验证脚本。原版程序、安装包、完整反汇编、私有运行时、模型、真实聊天记录及凭据均不随包分发。
