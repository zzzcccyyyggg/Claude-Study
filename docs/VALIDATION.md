# 验证记录与复测步骤

[返回首页](../README.md) · [v0.1.80 复测结果](VALIDATION-0.1.80.md) · [场景索引](SCENARIOS.md) · [未完成事项](../TODO.md) · [按请求读源码](ARCHITECTURE.md) · [逐项对照](COVERAGE.md)

## 仓库内可复测

使用 64 位系统。检查脚本要求 Go 1.26+、Python 3.10+，不需要安装 Python 包。下列命令从仓库根目录执行。脚本指定本地 Go 工具链，不会下载缺少的版本。

**面板展示用例需要 Node.js。** 确认 `node --version` 能运行，再用 `go test -count=1 -v ./cmd/station -run "^TestPanel"` 查看详情。没有 Node.js 时，依赖它的用例显示 `SKIP`，`check.py` 仍可能整体通过。核对某一项时，查看对应行是否显示 `PASS`，例如 `TestPanelHostStorageUI`。启动体验包、运行三区场景和其他 Go 测试无需为此安装 Node.js。

在 Windows x64 或 Linux amd64 上，[联调入口](../scripts/three_zones.py)构建一次站端，各场景在独立临时目录运行。Linux arm64 只验证过交叉编译和版本清单。

| 命令 | 范围 | 交互 | 有效会话 |
|---|---|---:|---:|
| `python scripts/three_zones.py` | 九组基础流程 | 799 | 47 |
| `python scripts/three_zones.py --all` | [完整 110 组联调](../README.md#运行联调)，含九组基础流程、十二组测试助手配置和下表八十九组流程 | 9132 | 616 |
| `python scripts/four_process_smoke.py` | 默认在 Linux 构建并运行 `compute-gate`、`station`、`vm-agent` 和 `pc`，另用 `pc-agent` 测试对临时路径的拒绝。须看 `skipped=false` 且 `processes` 含 `pc`。Windows 返回 `skipped=true` 和退出码 0，属于跳过 | — | — |
| [单站五进程](PC-AGENT-LAB.md)与[三站常驻](PC-AGENT-KEEP.md) | 需要已有的无网 QEMU 运行时，在客机内实测独立 UID、晚加入、重连与锁释放 | — | — |
| [一条命令复测 13 组 Linux 实验](OFFLINE-LAB.md) | 在已有的无网 QEMU 运行时复测隔离区、微信、电脑端与五进程，检查同名程序构建摘要 | — | — |
| `python scripts/pc_vm_compare.py` | [95 组文件、关机和桌面请求](PC-VM-FILE.md)，使用归档函数和合成回执 | — | — |
| [本版完整复测](VALIDATION-0.1.80.md) | 项目文件增量发布、单站暂停与恢复、系统信息、微信提示、九版升级及 13 组断网实验 | — | — |
| `python -I -B -X utf8 scripts/upgrade_v79.py --v79-station PATH` | [群内等待和私聊重连](WECHAT-RECOVERY-HINTS.md)，核对 v0.1.79 历史前缀 | 82 | 16 |
| [新版记录交给旧版只读](WECHAT-MISSING-CHANNEL-OLD-READ.md) | 15 次旧程序读取，含 3 次预期拒绝。另计新版回读，不并入正向升级 | 168 | 47 |
| [v0.1.79 复测](VALIDATION-0.1.79.md) | 站端上传复用、提交回执、微信提醒和暂停、桌面与名单、八版升级与 13 组断网实验 | — | — |
| `python -I -B -X utf8 scripts/upgrade_v78.py --v78-station PATH` | [旧提醒与暂停扫描](VALIDATION-0.1.79.md#旧存档升级)，使用 v0.1.78 已核验的 Windows 程序 | 599 | 73 |
| [v0.1.78 复测](VALIDATION-0.1.78.md) | 电脑端浏览器、端口组、微信回显、表格任务、七版升级与 13 组断网实验 | — | — |
| [v0.1.77 复测](VALIDATION-0.1.77.md) | 群提醒与收件、桌面和文件服务、虚拟机资源、任务结果、日期统计、六版升级与 13 组断网实验 | — | — |
| [v0.1.76 复测](VALIDATION-0.1.76.md) | 虚拟机与任务队列、断线提示、看守重开、服务文件、面板配属、五版旧存档和 13 组断网实验 | — | — |
| [v0.1.75 复测](VALIDATION-0.1.75.md) | 智能体状态、微信看守、群聊与中断恢复、查询、四版旧存档和 13 组断网实验 | — | — |
| [v0.1.74 复测](VALIDATION-0.1.74.md) | 文件回执、通讯区配属和名单、群中断、三版旧存档和 13 组断网实验 | — | — |
| [v0.1.69 复测](VALIDATION-0.1.69.md) | 通道清单和跨区取件、进程中止、固定任务回执及排队数 | — | — |
| [源码与 VM 样本逐项对照](VALIDATION-2027-01-01.md) | 部署清单、微信与助手、pc、Windows 控制面、VM 配置文件和安装事务 | — | — |

`--all` 还会构建[本地测试助手](../scripts/testdata/orca/main.go)，用普通和分块附件各跑一次 `orca_tool`，再执行 `orca_worktree` 的七种配置与 `orca_targets` 的三种配置。助手按固定规则回复，算力站实际打包，原私聊领取后逐字节核对。会话数只统计有效的外层站端会话。内部工作进程、测试助手子进程、独立列表查询和被拒绝的启动都不计入。其他单项示例与 `check.py` 需另行执行。

用 `python -I -B -X utf8 scripts/verify_scenarios.py --json` 可[核对场景目录](../scripts/verify_scenarios.py)。检查读取实际运行器的声明顺序、组号、分项和计数，并复核本表、场景索引和首页。此命令不启动站端，不能单独证明程序通过联调。

两种命令都支持 `--json`。例如 `python scripts/three_zones.py --all --json` 将一份 JSON 写入标准输出，过程日志写入标准错误。顶层 `events` 和 `sessions` 分别是交互数和有效会话数。`cases` 按脚本调用列出分项，普通打包用 `orca_tool`，分块打包用 `orca_tool_large`。加 `--all` 后，顶层和各分项新增 `groups`。共 102 个分项，工作树和多目标分别包含 7 组和 3 组，其他分项各 1 组，合计 110 组。默认九组的 JSON 字段保持不变。

`--all` 按下表顺序运行第 22 至 110 组。管理进程原地重启不另计外层会话。

| 组号 | 分项 | 交互 | 有效会话 |
|---:|---|---:|---:|
| 22 | [reattach](REATTACH.md) | 56 | 2 |
| 23 | [connection](BRIDGE-CONNECTION.md) | 44 | 3 |
| 24 | [assistant_pc](ASSISTANT-PC.md) | 74 | 3 |
| 25 | [assistant_stations](ASSISTANT-STATIONS.md) | 57 | 3 |
| 26 | [assistant_folder](ASSISTANT-FOLDER.md) | 150 | 4 |
| 27 | [assistant_put](ASSISTANT-PUT.md) | 105 | 3 |
| 28 | [assistant_vm](ASSISTANT-VM.md) | 84 | 2 |
| 29 | [assistant_alias](ASSISTANT-ALIAS.md) | 75 | 2 |
| 30 | [assistant_sync](ASSISTANT-SYNC.md) | 81 | 1 |
| 31 | [assistant_toolchain](ASSISTANT-TOOLCHAIN.md) | 79 | 1 |
| 32 | [assistant_messages](ASSISTANT-MESSAGES.md) | 143 | 1 |
| 33 | [assistant_replies](ASSISTANT-REPLIES.md) | 138 | 10 |
| 34 | [assistant_multi_get](ASSISTANT-MULTI-GET.md) | 84 | 5 |
| 35 | [assistant_image_batch](ASSISTANT-IMAGE-BATCH.md) | 68 | 4 |
| 36 | [assistant_webp](ASSISTANT-WEBP.md) | 68 | 4 |
| 37 | [assistant_mode](ASSISTANT-MODE.md) | 62 | 4 |
| 38 | [assistant_components](ASSISTANT-COMPONENTS.md) | 116 | 5 |
| 39 | [assistant_policy](ASSISTANT-POLICY.md) | 94 | 4 |
| 40 | [assistant_handoff](ASSISTANT-HANDOFF.md) | 64 | 4 |
| 41 | [assistant_deferred](ASSISTANT-DEFERRED.md) | 75 | 4 |
| 42 | [assistant_completed](ASSISTANT-COMPLETED.md) | 115 | 7 |
| 43 | [assistant_ports](ASSISTANT-PORTS.md) | 74 | 4 |
| 44 | [assistant_outputs](ASSISTANT-OUTPUTS.md) | 141 | 4 |
| 45 | [assistant_vm_ports](ASSISTANT-VM-PORTS.md) | 82 | 3 |
| 46 | [workspace_resources](WORKSPACE-RESOURCES.md) | 47 | 2 |
| 47 | [assistant_scripts](ASSISTANT-SCRIPTS.md) | 85 | 2 |
| 48 | [bridge_watch](BRIDGE-WATCH.md) | 48 | 3 |
| 49 | [assistant_tail](ASSISTANT-TAIL.md) | 63 | 4 |
| 50 | [assistant_exec](ASSISTANT-EXEC.md) | 107 | 1 |
| 51 | [assistant_partial](ASSISTANT-PARTIAL.md) | 84 | 5 |
| 52 | [assistant_intake](ASSISTANT-INTAKE.md) | 39 | 4 |
| 53 | [assistant_tables](ASSISTANT-TABLES.md) | 74 | 5 |
| 54 | [native_targets](NATIVE-TARGETS.md) | 98 | 8 |
| 55 | [assistant_receipts](RETURNED-MENTIONS.md) | 64 | 6 |
| 56 | [assistant_desktop](STATION-PREFERENCES.md) | 61 | 4 |
| 57 | [assistant_join](ASSISTANT-JOIN.md) | 56 | 3 |
| 58 | [assistant_limits](ASSISTANT-LIMITS.md) | 56 | 4 |
| 59 | [assistant_directory](ASSISTANT-DIRECTORY.md) | 73 | 4 |
| 60 | [assistant_pending](ASSISTANT-PENDING.md) | 110 | 3 |
| 61 | [assistant_poll](ASSISTANT-POLL.md) | 64 | 3 |
| 62 | [assistant_refusal](ASSISTANT-REFUSAL.md) | 58 | 4 |
| 63 | [assistant_recipient](ASSISTANT-RECIPIENT.md) | 31 | 4 |
| 64 | [assistant_command_reply](ASSISTANT-COMMAND-REPLY.md) | 134 | 4 |
| 65 | [assistant_claim_retry](CLAIMS.md#站端附件如何补取) | 158 | 12 |
| 66 | [assistant_media_archive](ASSISTANT-MEDIA-ARCHIVE.md) | 50 | 3 |
| 67 | [assistant_get_series](ASSISTANT-GET-SERIES.md) | 74 | 3 |
| 68 | [assistant_get_tree](ASSISTANT-GET-TREE.md) | 57 | 3 |
| 69 | [assistant_put_tree](ASSISTANT-PUT-TREE.md) | 45 | 2 |
| 70 | [assistant_role](COMM-ROLE.md) | 80 | 4 |
| 71 | [assistant_filelink](ASSISTANT-FILELINK.md) | 83 | 4 |
| 72 | [assistant_orcalink](ASSISTANT-ORCALINK.md) | 101 | 4 |
| 73 | [assistant_heartbeats](ASSISTANT-HEARTBEATS.md) | 85 | 3 |
| 74 | [assistant_mode_tree](ASSISTANT-MODE-TREE.md) | 65 | 3 |
| 75 | [assistant_pair_cancel](ASSISTANT-PAIR-CANCEL.md) | 82 | 3 |
| 76 | [assistant_register](ASSISTANT-REGISTER.md) | 77 | 4 |
| 77 | [assistant_tree_resume](ASSISTANT-TREE-RESUME.md) | 73 | 3 |
| 78 | [assistant_host_refresh](ASSISTANT-HOST-REFRESH.md) | 72 | 3 |
| 79 | [host_two_pending](HOST-TWO-PENDING.md) | 71 | 6 |
| 80 | [assistant_resume_reply](ASSISTANT-RESUME-REPLY.md) | 99 | 8 |
| 81 | [assistant_review](ASSISTANT-REVIEW.md) | 192 | 24 |
| 82 | [wechat_failure_compare](ASSISTANT-REVIEW.md#待发正文连续失败) | 104 | 24 |
| 83 | [assistant_hidden_output](WECHAT-ANSWER.md#第-83-组明细复核) | 43 | 4 |
| 84 | [group_waiting_transfer](WECHAT-GROUP-WAITING.md#第-84-组群任务) | 65 | 9 |
| 85 | [workspace_files_delivery](WORKSPACE-FILES-DELIVERY.md) | 72 | 5 |
| 86 | [assistant_job_details](PC-JOBS-DETAILS.md#第-86-组查单) | 53 | 2 |
| 87 | [wechat_alignment_compare](WECHAT-ALIGNMENT.md) | 57 | 8 |
| 88 | [wechat_confirmation_clock](WECHAT-CONFIRMATION-CLOCK.md) | 84 | 16 |
| 89 | [wechat_group_clock](WECHAT-CONFIRMATION-CLOCK.md) | 45 | 8 |
| 90 | [wechat_notice_clock](WECHAT-CONFIRMATION-CLOCK.md) | 30 | 5 |
| 91 | [assistant_archive_budget](FIXED-ZIP-PARITY.md) | 57 | 5 |
| 92 | [wechat_missing_output](WECHAT-UNSENT-NOTICES.md) | 33 | 5 |
| 93 | [assistant_query_cells](QUERY-CELL-PARITY.md) | 47 | 2 |
| 94 | [wechat_hint_transfer](WECHAT-MODEL-HINTS.md) | 54 | 8 |
| 95 | [assistant_file_results](FIXED-FILE-MESSAGES.md) | 84 | 7 |
| 96 | [wechat_comm_profiles](PANEL-COMM-CREATE.md) | 77 | 5 |
| 97 | [assistant_query_extrema](QUERY-TEXT-EXTREMA.md) | 56 | 3 |
| 98 | [assistant_vm_capacity](STATION-VM-CAPACITY.md) | 247 | 6 |
| 99 | [assistant_lost_jobs](ASSISTANT-LOST-JOBS.md) | 184 | 10 |
| 100 | [wechat_missing_channel](WECHAT-MISSING-CHANNEL.md) | 109 | 6 |
| 101 | [wechat_group_restart](WECHAT-GROUP-NOTICE.md) | 103 | 15 |
| 102 | [wechat_group_mention](WECHAT-GROUP-MENTION.md) | 136 | 18 |
| 103 | [workspace_file_service_replay](WORKSPACE-FILE-SERVICE.md) | 93 | 8 |
| 104 | [wechat_group_delivery](WECHAT-GROUP-DELIVERY.md) | 185 | 23 |
| 105 | [assistant_table_calendar](TABLE-CALENDAR.md) | 33 | 3 |
| 106 | [wechat_echo_compare](WECHAT-ECHO.md) | 191 | 29 |
| 107 | [assistant_table_receipts](FIXED-TABLE-RECEIPTS.md) | 76 | 6 |
| 108 | [wechat_private_notices](WECHAT-PRIVATE-NOTICES.md) | 303 | 33 |
| 109 | [wechat_paused_outputs](WECHAT-PAUSED-OUTPUTS.md) | 138 | 14 |
| 110 | [wechat_recovery_hints](WECHAT-RECOVERY-HINTS.md) | 91 | 18 |

### 分别复测

```sh
python scripts/check.py
python scripts/orca_tool.py
python scripts/orca_tool.py --large
python scripts/orca_worktree.py
python scripts/orca_targets.py
python scripts/integrated_route.py
python scripts/zones.py
python scripts/bootstrap.py
python scripts/maintenance.py
python scripts/dispatch.py
python scripts/outputs.py
python scripts/assistant.py
python scripts/assistant_replies.py
python scripts/assistant_multi_get.py
python scripts/assistant_image_batch.py
python scripts/assistant_scripts.py
python scripts/bridge_watch.py
python scripts/assistant_tail.py
python scripts/assistant_exec.py
python scripts/assistant_partial.py
python scripts/assistant_intake.py
python scripts/assistant_tables.py
python scripts/assistant_receipts.py
python scripts/assistant_desktop.py
python scripts/assistant_join.py
python scripts/assistant_limits.py
python scripts/assistant_directory.py
python scripts/assistant_pending.py
python scripts/assistant_poll.py
python scripts/assistant_refusal.py
python scripts/assistant_recipient.py
python scripts/assistant_command_reply.py
python scripts/assistant_claim_retry.py
python scripts/assistant_media_archive.py
python scripts/assistant_get_series.py
python scripts/assistant_get_tree.py
python scripts/assistant_put_tree.py
python scripts/assistant_role.py
python scripts/assistant_filelink.py
python scripts/assistant_orcalink.py
python scripts/assistant_heartbeats.py
python scripts/assistant_mode_tree.py
python scripts/assistant_pair_cancel.py
python scripts/assistant_register.py
python scripts/assistant_tree_resume.py
python scripts/assistant_host_refresh.py
python scripts/host_two_pending.py
python scripts/inbound.py
python scripts/chunks.py
python scripts/resume.py
python scripts/upload_resume.py
python scripts/turns.py
python scripts/vm_files.py
python scripts/results.py
python scripts/staged_files.py
python scripts/offer_files.py
python scripts/pair_retry.py
python scripts/terminal.py
python scripts/jobs.py
python scripts/runtime.py
python scripts/workers.py
python scripts/bridge_files.py
python scripts/host_files.py
python scripts/archives.py
python scripts/calibration.py
python scripts/startup.py
python scripts/lifecycle.py
python scripts/cycle.py
python scripts/delivery.py
python -I -B -X utf8 scripts/panel_examples.py --json
python scripts/demo.py
python scripts/package_source.py
```

| 检查 | 预期 |
| --- | --- |
| [check.py](../scripts/check.py) | 格式检查、Orca 测试、微信与 pc 明文对照、`go test`、`go vet` 以及三个目标平台的构建，最后显示 `Checks passed.` |
| [station_guest_tests.py](../scripts/station_guest_tests.py) | 断网 Linux 客机运行工作区导入、设置页和答复恢复，验证 7 字节文件限制下的归档失败 |
| [workspace_compute_limits_compare.py](../scripts/workspace_compute_limits_compare.py) | 8 轮任务上限刷新，`--roundtrip` 另查关停与重新启用时普通站点副本的往返 |
| [wechat_answer_compare.py](../scripts/wechat_answer_compare.py) | 8 组原版答复对照，含私聊模型提示与群等待提示的收件人 |
| [zones.py](../scripts/zones.py) | 103 次交互，包括合成画面识别框、通道切换、回执重试、面板操作、专用目录自动保存、停止旧进程，在新进程恢复两个待处理回合，原会话取回 ZIP，群回复独立确认，变更名单后撤销请求 |
| [bootstrap.py](../scripts/bootstrap.py) | 从空白主机创建两个区域、登记站点，再恢复和拆除。共 94 次交互 |
| [panel_examples.py](../scripts/panel_examples.py) | 核对[原版 40 条和扩展 7 条路由](ORIGINAL-MANAGEMENT-API-AUDIT.md#如何复查)，逐个启动全新进程，检查状态码及步骤数 |
| [inbound.py](../scripts/inbound.py) | 50 次交互、3 次进程重启。核对下载边界、同名文件、助手取回结果与实际 ZIP 内容 |
| [archives.py](../scripts/archives.py) | 50 次交互、三次重启。核对未删节的原文、投递失败分段、过期和清理 |
| [workers.py](../scripts/workers.py) | 45 次交互、三次重启。已提交的私聊和群聊分别继续，未投给错误会话 |
| [host_files.py](../scripts/host_files.py) | 第 3 组，169 次交互、10 个会话进程。四个分区分别从普通目录和完整备份恢复。核对停机、配属、私聊确认提示、站点选择与任务回执 |
| [bridge_files.py](../scripts/bridge_files.py) | 98 次交互。迁移 29 个文件，核对主控换序后的群提示和成员归属，移除源目录后恢复待确认文字和附件批次。两份同名附件打包后仅原私聊可领取 |
| [runtime.py](../scripts/runtime.py) | 32 次交互、两次重启。核对历史去重、独立算力站进程和收发文件在磁盘上的内容 |
| [calibration.py](../scripts/calibration.py) | 12 次交互、两次重启，使用合成五点鼠标轨迹和 PNG 核对校准 |
| [startup.py](../scripts/startup.py) | 42 次交互，核对模拟助手启动、等待、重选和终端答复 |
| [jobs.py](../scripts/jobs.py) | 提交、查询、取消回执、换站领取、权限复查、压缩包逐字节对照。查询次数取决于完成时间 |
| [orca_tool.py](../scripts/orca_tool.py) | 助手提出 ZIP 请求，43 次交互。普通和 `--large` 两种输入分别核对小文件与分块传输。单独的 [13 项交接测试](../scripts/orca_tool_test.py) 已纳入 `check.py` |
| [orca_targets.py](../scripts/orca_targets.py) | 165 次交互，3 个有效站端会话，69 次测试 CLI 调用，另有 12 组启动拒绝。核对两位私聊联系人和群聊的隔离、换模型、ZIP 交付及名单撤销。[按目标配置](ORCA-TARGETS.md) |
| [orca_worktree.py](../scripts/orca_worktree.py) | 7 种有效启动，287 次交互和 154 次 CLI 调用。另核对 14 种错误启动及 7 份独立列表。[目录选择与复用](ORCA-WORKTREE.md) |
| [orca_cli.py](../scripts/orca_cli.py) | 43 次交互，13 次独立 CLI 调用。先建终端，再复用并自动读取测试程序画面，核对 ZIP 内容和原会话归属。[实测边界](ORCA-PROCESS.md) |
| [terminal.py](../scripts/terminal.py) | 19 次交互、两次重启。核对助手忙闲、停止排队和回执 |
| [lifecycle.py](../scripts/lifecycle.py) | 53 次交互、三次重启。核对启停故障与资源保留 |
| [staged_files.py](../scripts/staged_files.py) | 60 次交互、5 个会话进程。迁移后核对待发文件、同名替换、错区拒绝和摘要冲突 |
| [offer_files.py](../scripts/offer_files.py) | 77 次交互、5 个会话进程。两次无历史迁移后确认算力站 ZIP 的领取回执 |
| [pair_retry.py](../scripts/pair_retry.py) | 40 次交互、4 个会话进程。创建重试、冷启动、定时补配、撤销与编号重用 |
| [results.py](../scripts/results.py) | 60 次交互、4 个会话进程。隔离区取回分块 ZIP，整机备份恢复后拒绝跨区领取并核对解压内容 |
| [vm_files.py](../scripts/vm_files.py) | 57 次交互，两个会话进程。核验两个合成私聊的站点绑定、授权、客机启停、附件回传和确认 |
| [turns.py](../scripts/turns.py) | 206 次交互。两种目录迁移，核对延迟出件的时间边界和收件人，已撤权的联系人加回后不继承旧记录 |
| [upload_resume.py](../scripts/upload_resume.py) | 76 次交互。分别验证分块补传和文件全部上传后只补确认，打包只执行一次，原会话核对 ZIP 内容 |
| [resume.py](../scripts/resume.py) | 72 次交互。让接收进程中断后退出，用新进程完成两块和单块 ZIP 校验，原会话只能确认一次 |
| [chunks.py](../scripts/chunks.py) | 14 次交互。发送 8 MiB 加 137 字节的文本，核对两块输入和助手回传的摘要 |
| [integrated_route.py](../scripts/integrated_route.py) | 42 次交互。未读私聊的合成附件和说明合并派发，隔离区收回算力站成果。两次重启后只确认原私聊，群聊不能代领 |
| [assistant.py](../scripts/assistant.py) | 44 次交互及一次进程重启，含自动派发、拒绝重复自检、原结果回传、切换模型和关闭失败 |
| [assistant_command_reply.py](../scripts/assistant_command_reply.py) | 导出并恢复私聊命令回条和群提示，核对顺序、限流和错收件人，再通过原私聊领取二号站自检结果。见[第 64 组](ASSISTANT-COMMAND-REPLY.md) |
| [assistant_claim_retry.py](../scripts/assistant_claim_retry.py) | 二号站生成 ZIP，交付失败或状态不明后核对原联系人、明确补取、文件字节和回执。见[第 65 组](CLAIMS.md#站端附件如何补取) |
| [assistant_media_archive.py](../scripts/assistant_media_archive.py) | [微信桥恢复和同名打包](ASSISTANT-MEDIA-ARCHIVE.md)。结合开关故障、名单、图片复制重试、两次重启和原联系人的领取回执 |
| [assistant_get_series.py](../scripts/assistant_get_series.py) | [同名文件分次取回](ASSISTANT-GET-SERIES.md)。同屏说明只交出一个请求，取件跨工作区重启，普通主机迁移后逐项核对交付和缺件。 |
| [assistant_get_tree.py](../scripts/assistant_get_tree.py) | [解包后取整个目录](ASSISTANT-GET-TREE.md)。两种目标写法、保留或替换初稿、跳过空文件、普通主机迁移及顶层领取。 |
| [assistant_put_tree.py](../scripts/assistant_put_tree.py) | [按目录上传入件](ASSISTANT-PUT-TREE.md)。两站暂存，核对同内容免传、第二站换序打包、原联系人领取。 |
| [assistant_role.py](../scripts/assistant_role.py) | [通信区角色](COMM-ROLE.md)。核对两条配属、旧目录升级、错绑拒绝、重启后原联系人领取。 |
| [assistant_filelink.py](../scripts/assistant_filelink.py) | [文件授权和恢复](ASSISTANT-FILELINK.md)。核对撤销、重启、缺表回滚、文字独立回复及二号站单次交付。 |
| [assistant_orcalink.py](../scripts/assistant_orcalink.py) | [通信转发与配对](ASSISTANT-ORCALINK.md)。验证开通后启动失败、配对重试、换端口后原私聊领取。 |
| [assistant_heartbeats.py](../scripts/assistant_heartbeats.py) | [通信区心跳与管理面板](ASSISTANT-HEARTBEATS.md)。验证心跳状态变化、重启和二号站任务只执行一次。 |
| [assistant_mode_tree.py](../scripts/assistant_mode_tree.py) | [通信区模式文件](ASSISTANT-MODE-TREE.md)。管理请求、人工暂停、序号回执分步落盘。两次重启后确认待交付成果只执行一次。 |
| [assistant_pair_cancel.py](../scripts/assistant_pair_cancel.py) | [待配对与取消回执](ASSISTANT-PAIR-CANCEL.md)。旧机在换机申请期间继续处理附件，核对任务摘要、领取时机及权限。 |
| [assistant_register.py](../scripts/assistant_register.py) | [电脑登记和换机](ASSISTANT-REGISTER.md)。三号站换机时旧登记失效，登记成功和上线分开核对。工作区重启后取回成果，原私聊领取 ZIP。 |
| [assistant_tree_resume.py](../scripts/assistant_tree_resume.py) | [目录中断后继续](ASSISTANT-TREE-RESUME.md)。核对四轮下载的逐件状态、传输摘要、两次工作区重启和迁移后原私聊反向领取。 |
| [assistant_host_refresh.py](../scripts/assistant_host_refresh.py) | [运行中刷新安装选项](ASSISTANT-HOST-REFRESH.md)。失败重试、微信名单变化、算力站降额、原申请登记和重新授权后的私聊交付。 |
| [host_two_pending.py](../scripts/host_two_pending.py) | [两个工作区各有待交付附件](HOST-TWO-PENDING.md)。检查普通导出的拒绝条件、历史备份及原工作区接续，按 60 次会话操作与 11 次目录操作统计。 |
| [assistant_replies.py](../scripts/assistant_replies.py) | 138 次交互、10 个外层会话。重复开启保留文件授权，撤权再开启仍拒绝附件。[群自检与私聊打包](ASSISTANT-REPLIES.md)使用同一站。群内不能确认主控的私聊提示。群答复首段确认后，分别从无事件历史的通信区和整机目录恢复全文，核对剩余两段的顺序、收件群、发送间隔、成员撤权和私聊附件归属 |
| [assistant_scripts.py](../scripts/assistant_scripts.py) | 二号站解包两份合成 ZIP，校验一个前台样本和三个后台样本。逆序收取时一项失败，原私聊仍按提交顺序收到各项摘要。仅使用[固定字符串校验器](ASSISTANT-SCRIPTS.md) |
| [assistant_tables.py](../scripts/assistant_tables.py) | [表格交付](ASSISTANT-TABLES.md)核对助手终端与私聊收到的结果，检查 CSV 行和 Excel 单元格类型 |
| [assistant_receipts.py](../scripts/assistant_receipts.py) | [回复提及改名文件](RETURNED-MENTIONS.md)、[表格失败与大预览](ASSISTANT-TABLES.md)在重启后仍归原会话。|
| [assistant_desktop.py](../scripts/assistant_desktop.py) | [两次资源清点](INVENTORY.md)后绑定工作区与通信区。二号站暂停、设限、恢复、断开与重连，重启后核对 ZIP 原件。|
| [assistant_intake.py](../scripts/assistant_intake.py) | [收件清理和任务副本](ASSISTANT-INTAKE.md)两次迁移，按原时间清理过期附件，原私聊领取二号站打包的 ZIP |
| [assistant_partial.py](../scripts/assistant_partial.py) | [三段私聊回复](ASSISTANT-PARTIAL.md)在首段已确认后经历两次普通迁移。原私聊按序确认余文与提示，只领取一次二号站的 ZIP。撤权时正文和提示都不可见。 |
| [assistant_exec.py](../scripts/assistant_exec.py) | 同一私聊交给两名助手的附件同步到二号站。核对文件摘要、字节数、后台取消、撤权与任务归属。见[固定核验](ASSISTANT-EXEC.md) |
| [assistant_tail.py](../scripts/assistant_tail.py) | 二号站打包，正文确认后依次迁移普通主机和微信桥目录。核对新队列及原私聊的一次领取与回执。详见[迁移待发文件](ASSISTANT-TAIL.md) |
| [bridge_watch.py](../scripts/bridge_watch.py) | 微信桥让出桌面后检查主机和内存。两次重启分别验证诊断等待和重载期限，恢复后只将新附件送交一号站校验，确认原私聊只收到一次答复。详见[看守与重载](BRIDGE-WATCH.md) |
| [workspace_resources.py](../scripts/workspace_resources.py) | 复测内存不足、隔离区调额、桥端延迟重连和一号站附件校验 |
| [assistant_vm_ports.py](../scripts/assistant_vm_ports.py) | 通过临时客机和内存控制通道，检查跨站端口冲突、重复登记、关机和原私聊确认 |
| [assistant_outputs.py](../scripts/assistant_outputs.py) | 由二号站生成 ZIP，在独立工作区重用原字节，检查失败后手动领取及私聊回执 |
| [assistant_ports.py](../scripts/assistant_ports.py) | 核对自动换端口、重启后的巡检补配、手动换端口和原私聊的一次性确认 |
| [assistant_completed.py](../scripts/assistant_completed.py) | 对比三个导出时点。清理源目录后，核对答复、领取提示和 ZIP，拒绝另一位联系人的领取及确认 |
| [assistant_deferred.py](../scripts/assistant_deferred.py) | 保留自动取件兼容流程，显式等待后取件，拒绝错误站点、重复取件和未取件的普通导出 |
| [assistant_handoff.py](../scripts/assistant_handoff.py) | 取回二号站 ZIP 后迁移整机，核对原终端及收件人，拒绝过期回执和损坏文件 |
| [assistant_policy.py](../scripts/assistant_policy.py) | 空备注站点、续期、临时撤权和原站收取，重启后确认交付 |
| [assistant_components.py](../scripts/assistant_components.py) | 组件关闭时迁移 ZIP，重新打开后领取，携回执再次迁移并确认一次 |
| [assistant_mode.py](../scripts/assistant_mode.py) | 二号站打包后暂停，整机迁移、重试和冷启动后，原联系人领取并核对 ZIP 内容。检查回执只能确认一次 |
| [assistant_webp.py](../scripts/assistant_webp.py) | 两张合成 WebP 入件、二号站转 PNG、两次私聊领取。逐像素核对 18 个像素的颜色和透明度 |
| [assistant_image_batch.py](../scripts/assistant_image_batch.py) | 68 次交互、4 个外层会话。两张合成 PNG 在二号站分别生成 JPEG。核对任务归属、格式、尺寸和摘要。迁移通信区后先领竖图，重启后领横图，拒绝代领和重复确认。另见[图片批量](ASSISTANT-IMAGE-BATCH.md) |
| [assistant_multi_get.py](../scripts/assistant_multi_get.py) | 84 次交互、5 个外层会话。二号站解包三份文件，助手用一次 [`pc get` 选取两份](ASSISTANT-MULTI-GET.md)。通信区迁移后先领 300 KiB 明细，整机迁移后再领摘要。核对两份文件的原始字节、逆序确认回执、未选文件和其他私聊的拒领结果 |
| [cycle.py](../scripts/cycle.py) | 35 次交互，含私聊、群基线、算力站自检、进程重启、断线、窗口重试和故障退避 |
| [delivery.py](../scripts/delivery.py) | 50 次交互及 3 次进程重启，覆盖分段位置、等待、失败保留与不确定送达 |
| [outputs.py](../scripts/outputs.py) | 51 次交互及一次进程重启，含稳定扫描、领取、答复提及和多人歧义 |
| [dispatch.py](../scripts/dispatch.py) | 115 次交互，含群聊提醒、重复确认、真实自检与两次重启 |
| [maintenance.py](../scripts/maintenance.py) | 74 次交互，模拟更新失败，两次重启后确认旧回复、执行站端自检并核对区域 |
| [demo.py](../scripts/demo.py) | 上传 44 字节样本，SHA-256 为 `9f9c3c4f7c20f217677d725b71b74e88acea8c9ee6677f10da42fa5b7837a657`，核对下载包内唯一文件 `demo.txt` 的每个字节 |
| [package_source.py](../scripts/package_source.py) | 在 `dist/` 中生成 `Claude-Study-source.zip` 和同名 `.sha256` 文件。按路径排序并固定时间戳。只接受源文件、文档、指定脚本和目录清单 |

Windows amd64 构建 10 个入口，Linux amd64 与 arm64 各构建 11 个入口。清单见 [check.py](../scripts/check.py) 的 `TARGETS`。`pc-agent` 依赖 Linux 本地身份与文件锁。交叉编译只验证构建。如需确保面板脚本参与测试，使用 `python scripts/check.py --require-panel`。未找到 Node.js 时此命令会在开头报错，默认命令会提示跳过脚本测试。只想在当前平台检查时可用 `python scripts/check.py --quick`。

打包脚本会拒绝符号链接、Windows 重解析点和未列出的文件。遇到编辑器缓存或自有文件引起的错误，可在全新克隆中打包。校验压缩包可使用 PowerShell 的 `Get-FileHash dist/Claude-Study-source.zip` 或 Linux 的 `sha256sum dist/Claude-Study-source.zip`，与旁边的摘要文件比对。

### 核对收件、导入与恢复

```sh
go test -count=1 -run '^TestBridgeCollect' ./cmd/station
```

[重启测试](../cmd/station/zones_collect_recovery_test.go)检查主循环如何识别一条等候中的答复。测试先让两个独立导入的副本收到同文消息，并复用请求编号、线程与终端。甲的观察不能推进乙的队列。乙恢复完整备份后可以正常收取自己的答复。另一组保留旧版历史的格式，复测回放并拒绝格式无效的导入标识。字段和调用顺序见[助手收取流程](ASSISTANT.md#主循环收取已提交的答复)。

### 设置页回放

**图形界面**可用 `go run ./cmd/station -offline-owner` 或追加 `mac`。见[使用方法](STATION-OWNER.md)、[HTTP 复测](OWNER-HTTP-CHECK.md)与[交互脚本](../scripts/owner_browser.py)。两种平台的样例不需要真实账号。下面的标准输入协议继续可用。

执行 `go run ./cmd/station -offline-ui`，在同一个进程中逐行粘贴下列请求。查看每次返回的 `status` 和响应内容。结束标准输入即可退出，重新启动使用全新临时状态。

```jsonl
{"method":"GET","path":"/api/state"}
{"method":"POST","path":"/api/vm/start","body":{}}
{"method":"POST","path":"/api/vm/config","body":{"memory_mb":3072}}
{"method":"POST","path":"/api/vm/restart","body":{"confirm":true}}
{"method":"GET","path":"/api/vm/tools"}
{"method":"POST","path":"/api/vm/stop","body":{}}
```

核对运行内存在重启后更新。配置保存和实际生效有不同的时点。这里使用合成资源、临时工具记录和模拟配对状态，不会启动真实虚拟机或网页服务。

使用 `-offline-ui-mac` 可以额外回放 macOS 更新安装确认。它仍是同一个可执行程序的模拟模式。下列请求在一个新会话中依次检查更新、查询状态、确认收到的版本、导入合成归档并复核。

```jsonl
{"method":"POST","path":"/api/update/check","body":{}}
{"method":"GET","path":"/api/state"}
{"method":"POST","path":"/api/install-update","body":{"version":"1.6.8"}}
{"method":"POST","path":"/api/vm/import-package?name=qa-guest.zip","sample":"qa-guest.zip"}
{"method":"POST","path":"/api/vm/verify","body":{"local_only":true}}
```

更新签名只对本次生成的合成样本有效。查看器返回空白页面标识。配对仅接受标有 `offline-v1` 的合成记录，预览、提交、确认和过期分支见[配对测试](../station/pair_test.go)。

### 针对某条路径重复测试

```sh
go test -count=8 -shuffle=on ./...
go test -v ./mux -run TestMux
go test -v ./cmd/station -run TestStationFileRequest
go test -v ./vmagent -run 'TestGuestFile|TestStationFile|TestModel|TestESPCN'
```

重点观察窗口耗尽后是否恢复、拒绝与取消是否释放编号、已收到 FIN 的缓冲数据能否在断连后读完、错误摘要能否阻止文件发布。用例包含主动触发的失败，测试本身应通过。

## 可选的 Windows 文档工具检查

仅在已有与[固定摘要清单](../station/tool_catalog_gen.go)完全一致的 Windows x64 工具时执行。使用本机绝对路径，下面的目录名仅为示例。工具目录需同时包含 `ffmpeg.exe`、`MediaInfo.exe`、`mutool.exe`、`duckdb.exe`、`pandoc.exe` 和 `pandoc.wasm`。工具自检还会核对工具目录的上一级下的 `packages/duckdb-2.0.1-windows-amd64.bin`。

```powershell
$env:WSCOMPUTE_DOC_TOOLS = 'D:\offline-tools\windows-amd64'
$env:WSCOMPUTE_PDF_TEST_TOOLS = $env:WSCOMPUTE_DOC_TOOLS
go test -count=1 -tags=stationtools -run 'TestWindowsDocumentTools|TestPDF' ./vmagent
```

默认检查不需要这些文件。该组工具已在原验收目录实跑，覆盖 DOCX 和 PDF 的文字、图片说明、合并、倒序与重复页、图片长边限制、超限拒绝和坏文件拒绝。单独测试不会启动四进程联调。

### 可选的模型测试

已有固定工具目录、`super-resolution-10.onnx`、`chi_sim.traineddata` 和语音模型时可额外验证。语音优先校验原版单文件 CLI。本次使用 [whisper.cpp v1.8.2](https://github.com/ggml-org/whisper.cpp/releases/tag/v1.8.2) 的 Windows x64 官方发布包。包名、目录和摘要见[加载代码](../vmagent/model_speech.go)，未验证与原版构建的逐字一致性。

```powershell
$env:WSCOMPUTE_MODEL_TOOLS = $env:WSCOMPUTE_DOC_TOOLS
go test -count=1 -tags=stationmodels -run TestWindowsModel ./vmagent
```

以上 Go 测试覆盖放大结果抽样、OCR 和语音模型加载。逐像素对照以及英文合成语句转录来自下方本机验收。

## 本地样本验收快照

下表保留各次本机验收时的结果。脚本增加检查后，交互次数会变化。当前脚本的计数见[仓库内可复测](#仓库内可复测)。原始部署、原版客户端、Windows 安装包、虚拟机镜像、测试工具包和反汇编数据库不随仓库分发。独立克隆能复跑本仓库的 Go 测试与标准库演示，无法单靠仓库重放这些私有样本。

| 验收项目 | 结果 | 核对内容 |
| --- | ---: | --- |
| [管理命令本地调用](../cmd/station/zones_command_coverage_test.go) | 40 / 40 | 按主命令名去重，每项至少有一条成功示例。未穷尽子动作与实机分支 |
| Go 回归 | 1,516 项顶层测试通过 | Windows amd64。跳过三个需要目录链接的顶层测试及一个符号链接子测试。子测试不重复计数 |
| [大附件出件与目录迁移，断网 Linux 客机](ASSISTANT-DIRECTORY.md) | 382 项专项测试 | amd64 非特权用户，10 个包均通过，无跳过。含 Windows 跳过的链接检查 |
| [列表站点状态](../cmd/station/zones_collection.go) | 226,180 / 226,180 | 对照原部署的 `computeBadge` 和本地计算函数。覆盖 0 至 3 台、启用与禁用、在线与暂停组合、日期及空列表回退。未对照原版异步缓存 |
| [旧消息收件人](ASSISTANT-RECIPIENT.md) | 36 组 | 25 组同效，11 组从严拒绝。另测两种旧会话升级，明确收件人的通知各确认一次 |
| [工作区状态缓存](TELEMETRY.md#面板的两种时钟) | 286 步一致 | 37 组合成序列，核对列表值、刷新状态、失效时间和操作回填 |
| [排满后的派发顺序](ASSISTANT-REFUSAL.md) | 776 项一致 | 8 个会话中逐条核对待发顺序、状态、确认和独立业务队列，包含 24 次排满 |
| [拒收与换站升级](ASSISTANT-REFUSAL.md) | 55 次交互，10 个会话 | 另有 1 次整机导出。第 21 版旧事件不补发，新增配对不沿用先前观测 |
| [最近传输升级](ASSISTANT-POLL.md) | 107 次交互，6 个会话 | 另有 1 次整机导出。保留 `ffa84a1` 的 17 条第 20 版事件，追加 33 条第 21 版事件。两次打包、两次下载，分别核对 ZIP 和原私聊确认 |
| [单轮巡检](ASSISTANT-POLL.md) | 30 / 30 轮 | 合成网关输入对照原部署的记录函数，核对可见读数和管理命令回执。另测 6 组无效批次和 11 项集成检查。未将内部写入次数计入一致项 |
| [待发条数升级](ASSISTANT-PENDING.md) | 152 次交互，8 个会话 | 另有 4 次目录操作。保留第 19 版的 20 条旧事件，追加 7 条第 20 版事件。原私聊按段确认，领取后再确认文件 |
| [多台站的历史记录](TELEMETRY.md) | 3 项专项测试，另有 26 次升级交互 | 8 个会话、5 次目录操作。分批上报、普通目录与历史备份、解除配对和旧版事件重放。未连接实机网关 |
| [长文本筛查](../orca/screen_redact_long_test.go) | 3,202 / 3,202 | 与 `242e7f8` 的筛查结果对照，覆盖长前缀、分隔符、大小写和字节边界。67 项经预筛直接排除，未漏掉旧版命中。仅限合成样本 |
| [站点管理](STATIONS.md) | 344 项对照 | 10 个场景，核对 140 次操作、165 次状态、30 份目录文件及 9 次场景切换 |
| [站点策略升级](TELEMETRY.md) | 18 次交互，5 个会话 | 保留 2578a18 的 4 条旧记录，追加 14 条第 18 版记录，覆盖过期、离线、重启和解除配对 |
| [原版读取部分答复](ASSISTANT-PARTIAL.md) | 6 / 6 项，88 次交互 | 分别读取普通整机与通信区目录。每确认一段就再导出一次，逐项对照原版待发队列，核对收件人和最终空队列 |
| [收件过期与派单，断网 Linux 客机](ASSISTANT-INTAKE.md) | 263 项专项测试，35 次交互 | 第 52 组清理原件后依靠任务副本完成打包。|
| [终端回执与工作簿，断网 Linux 客机](ASSISTANT-TABLES.md) | 285 项专项测试，68 次交互 | 第 53 组在重启后取回带数值单元格的工作簿，核对确认人。第 36 至 53 组合计 1,318 次交互、69 个会话。客机补测四项链接检查 |
| [改名交付与预览，断网 Linux 客机](RETURNED-MENTIONS.md) | 296 项专项测试，58 次交互 | 第 55 组在重启后核对错误提示和完整结果。第 36 至 53 组与第 55 组合计 1,376 次交互、75 个会话，未在客机运行第 54 组。|
| [站端设置，断网 Linux 客机](STATION-PREFERENCES.md) | 332 项专项测试，57 次交互 | 第 36 至 53 组、第 55、56 组合计 1,433 次交互、79 个会话，客机不含第 54 组。|
| [按区域和门店合表](ASSISTANT-JOIN.md) | 52 次交互、3 个会话 | 内置实现和固定版 DuckDB 分别实跑。助手从两个不同回合提交，管理进程重启后继续等待。冷启动不带工具仍可取件。|
| [合表，断网 Linux 客机](ASSISTANT-JOIN.md) | 346 项专项测试 | 第 36 至 53 组和第 55 至 57 组合计 1,485 次交互、82 个会话。使用内置 Go 实现。|
| [表格命令参数](ASSISTANT-JOIN.md) | 327 / 343 | 16 个额外拒绝，含文件来源、当前回合归属、数量和名称限制。单独核对一至八个不同输入的请求格式。|
| [大表回执与文件授权，断网 Linux 客机](ASSISTANT-LIMITS.md) | 365 项专项测试 | 覆盖查询、传输摘要、授权失败和撤权后领取。含 Windows 跳过的目录链接与符号链接测试。|
| [查询限额与精度](ASSISTANT-LIMITS.md) | 36 / 36 | 两个站端分别核对整型、联表同名列、未引用文件和 CSV 长度。对 32 MiB 少一字节、正好达到上限和多一字节逐项验证。其中四个大文件通过站内分块接口读回。|
| [文件授权失败与恢复](ASSISTANT-LIMITS.md) | 18 / 18 | 306 次交互、54 个会话。三种授权状态、两种目标组件状态和三种故障。核对错误回执、重启状态及恢复，原部署侧使用隔离的函数和模拟存储。|
| [站端数据库工具](ASSISTANT-JOIN.md) | 24 / 24 | 实际读写 16 份输入和 10 份输出，分别核对有工具和无工具分支。含 12 组错误输入。|
| [面板合表](PANEL.md) | 6 次 CSV 下载 | 桌面和窄屏分别运行演示、启用数据库的持久面板及无工具重开。已复测自检和 ZIP 演示。|
| [ZIP 与表格类型检查](FILEGUARD.md) | 133 / 133 | 21 个旧会话另做 153 步升级检查。15 个正常恢复，6 个因旧记录曾接收或发出不合规提示而停在校验阶段。|
| [电脑端设置页](STATION-PREFERENCES.md) | 419 组模型与静态证据检查、88 项浏览器检查 | 33 组预期拒绝。两种视口分别重开 6 次本地面板，检查权限、暂停与重新上线。|
| [会话名称识别](BRIDGE-NAMES.md) | 1,770 / 1,775 | 兼容字重名和过长标题额外拒绝 5 组。既有快照按旧候选规则恢复。|
| [任务状态和文件回执](ASSISTANT-PC.md) | 37 / 37 | 9 个会话、139 次交互。35 项核对完整终端文字和退出码，两项取消只核对任务状态行和退出码。|
| [微信桥心跳与面板](BRIDGE-STATUS.md) | 208 / 208 | 26 条时间线，52 次重开，核对直接写入和启用看守两种路径。|
| [主机资源清单](INVENTORY.md) | 493 / 493 | 含 129 组内存目录。未读取真实宿主机账户、服务或目录。|
| [分段正文与附件接续](ASSISTANT-PARTIAL.md) | 80 次交互 | 第 51 组核对撤权、两次迁移及原私聊一次领取 |
| [组合答复迁移升级](ASSISTANT-PARTIAL.md) | 85 步、5 个会话 | 从上一版读取 21 条历史，旧程序在确认一段时拒绝普通导出。新程序接回同一份记录，两个剩余段落和一条领取提示只投递一次 |
| [算力站协议帧](COMPUTE-PROTO.md) | 298 / 298 | 内存流对照检查编码、拆包、读取和请求。另核实 19 个类型边界。没有实机网络往返 |
| [配对与启动记录](PAIRING-LOOP.md) | 2,802 / 2,820 | 90 个启动记录样例、72 个场景的 2,384 次定时观测均一致。配对链接中有 18 项采用更严格的拒绝规则 |
| [临时项目与私聊答复，断网 Linux 客机](ASSISTANT-EXEC.md) | 231 项专项测试，106 次交互 | 第 50 组在同一私聊中核对两个助手的项目和回复。第 36 至 50 组合计 1,135 次交互、55 个会话。客机补测了三项链接检查 |
| [消息和任务时间](TURNS.md) | 8,192 个时间值、81,920 个文件窗口判断一致 | 队列与任务来自同一时刻。旧版纳秒换算在其中 2,096 个时间值上有差异。另验证 5 个旧版迁移场景，239 步、32 个会话 |
| [临时项目的命令参数](ASSISTANT-EXEC-ARGS.md) | 1,471 / 1,471 | 原版解析函数和 Go 同意 734 项、共同拒绝 737 项。另对照全部 1,112,064 个 Unicode 标量作为单字项目名的结果 |
| [命令输出与退出状态](ASSISTANT-EXEC.md#输出与原客户端的差异) | 952 / 980 | 包含 96 项共同拒绝。另有 28 项差异，含终端中断和断点接续。使用合成输出帧 |
| [正文送达后迁移附件，断网 Linux 客机](ASSISTANT-TAIL.md) | 208 项专项测试，59 次交互 | 4 个会话。第 36 至 49 组合计 1,029 次交互、54 个会话。客机补测 Windows 跳过的三项链接检查 |
| [待领附件升级](ASSISTANT-TAIL.md) | 65 次交互、12 次会话启动、3 次目录操作 | 从 `f00efc6` 保存的 21 条事件接续。旧版普通导出被拒绝，新版只保留剩余提示，ZIP 内容一致。两份命中新增敏感特征的旧会话在新版被拒绝加载，源目录不变 |
| [群聊诊断](BRIDGE-GROUPDIAG.md) | 803 / 803 | 四项诊断和汇总，含 51 组共同拒绝。成员使用序号 |
| [通知服务](BRIDGE-NOTIFY.md) | 452 / 452 | 1,354 次模拟日志追加，1,183 次回调。使用内存总线和模拟时钟 |
| [敏感内容分类](BRIDGE-REDACT.md) | 1,485 / 1,485 分类一致 | 原版拦截的 675 项均暂缓。已有保护多拦 145 项，最终决定 1,340 项一致 |
| [看守让出与恢复，断网 Linux 客机](BRIDGE-WATCH.md) | 188 项专项测试，48 次交互 | 3 个会话。第 36 至 48 组合计 970 次交互、50 个会话。客机补测了 Windows 跳过的三项链接检查 |
| [看守循环](BRIDGE-WATCH.md) | 153 / 153 | 原看守函数与合成锁、时钟和退出观测。核对启动、等待、单次运行与重载 |
| [私聊批次，断网 Linux 客机](ASSISTANT-SCRIPTS.md) | 168 项专项测试，85 次交互 | 2 个会话。第 36 至 47 组合计 922 次交互、47 个会话。专项测试包含之前的用例，不能累加 |
| [调额和重连，断网 Linux 客机](WORKSPACE-RESOURCES.md) | 151 项专项测试，47 次交互 | 2 个会话。另跑下方十个流程的 790 次交互，合计 837 次交互、45 个会话。专项测试有重合，不累加 |
| [工作区分配](ALLOC.md) | 1,564 / 1,564 | 两次清点、编号、端口、用户名和通信区的目标检查。1,112 次成功，452 次按预期拒绝 |
| [资源配置和调额](WORKSPACE-RESOURCES.md) | 1,192 / 1,192 | 含 743 个调额分支，另测 10 个特殊空白与数字输入 |
| [窗口读回和补偿](WECHAT-LAYOUT.md) | 594 / 594 | 包括 197 个预期错误，窗口观测和时间均为合成输入 |
| [附件入件与出件](FILE-GUARD.md) | 171 / 171 | 同一批输入分别核对缓冲和出件决定。另有额外保护和图片编码差异，见[文件检查](FILEGUARD.md) |
| [受控程序参数与输出](ASSISTANT-SCRIPTS.md#与原客户端对照) | 544 / 548 | 488 项参数和 60 项回执摘要。站端额外拒绝 3 种路径名和 1 组目录冲突。队列和原私聊答复由第 47 组另测 |
| [双站客机端口，断网 Linux 客机](ASSISTANT-VM-PORTS.md) | 133 项专项测试，82 次交互 | 3 个会话。另跑下方九个流程的 708 次交互，合计 790 次交互、43 个会话。专项测试有重合，不累加 |
| [客机端口控制](ASSISTANT-VM-PORTS.md) | 142 个可比场景，1,153 项一致 | 120 个控制器场景和 22 个参数拒绝场景，核对 406 帧。13 个上游差异或边界单列。7 个类型异常的端口数组以空值代替，仅核对拒绝结果 |
| [工作区文件交付，断网 Linux 客机](ASSISTANT-OUTPUTS.md) | 119 项专项测试，123 次交互 | 4 个会话。另跑下方八个流程的 585 次交互，合计 708 次交互、40 个会话。专项测试有重合，不累加 |
| [自动出件、答复提及与手动领取](ASSISTANT-OUTPUTS.md) | 89 个可对照场景，640 项一致 | 共 91 个场景。空文件与保留名在入口拒绝。其余核对 241 步、98 条提示、55 份附件、42 次手动确认和 89 次目录导出 |
| [大附件领取](ASSISTANT-DIRECTORY.md) | 补充 3 个场景，22 项一致 | 40 次交互，9 个会话。核对 20 MiB 附件、冷启动、错聊拒绝和重复领取，单列统计 |
| [出件容量升级](ASSISTANT-DIRECTORY.md) | 76 次交互，6 个会话 | 保留第 18 版 15 条记录，追加第 19 版 28 条记录。10 次确认成功，11 次重复确认被拒 |
| [领取提示与失败计数升级](ASSISTANT-OUTPUTS.md) | 186 次交互，21 个会话 | 从 1fc4fc1 升级，第 17 版保留已生成的 3 条提示，新事件按第 18 版产生 3 条提示。6 个检查点分别完成交付，18 次核对旧历史，没有重新提交站端任务 |
| [换端口与重新配对，断网 Linux 客机](ASSISTANT-PORTS.md) | 103 项专项测试，68 次交互 | 4 个会话。另跑下方七个流程的 517 次交互。专项测试有重合，不累加 |
| [工作区换端口](PANEL.md#更换工作区端口) | 4,216 项一致 | 120 个路由请求与 4,096 种占用组合。10 项类型或主机查询边界单列，含 JSON 空值、类型损失和查询失败。另测 8 项本地保护 |
| [桌面与窄屏面板](PANEL.md#更换工作区端口) | 25 项本地检查 | 两个临时浏览器会话，22 次前端拒绝、9 次换端口请求。包括停用、自动选择、手动指定、占用和端口用尽 |
| [答复后的迁移，断网 Linux 客机](ASSISTANT-COMPLETED.md) | 92 项专项测试，99 次交互 | 7 个会话。另跑下方六个流程的 418 次交互。专项测试有重合，不累加 |
| [答复与文件对照](ASSISTANT-COMPLETED.md) | 120 项，4 个会话 | 54 次交互。原版函数读取 8 份通信区或整机目录，核对 ZIP、PNG、三段答复和空基线。含离线索引检查 |
| [答复后旧版备份升级](ASSISTANT-COMPLETED.md) | 79 次交互，7 个会话 | 另有 10 次目录操作。`d8fe2c6` 的两份备份在升级后保留原历史，转成普通目录后分别交付一次 |
| [分步取件，断网 Linux 客机](ASSISTANT-DEFERRED.md) | 80 项专项测试，69 次交互 | 4 个会话。客机另跑待答复迁移、续期、组件、模式和 WebP 共 349 次交互。专项测试有重合，不累加 |
| [等待与取件对照](ASSISTANT-DEFERRED.md) | 102 项，6 个会话 | 123 次交互。单站内联小文件，核对等待末尾、退出码、取件显示、文件字节和迁移，不包含活跃任务的跨设备恢复 |
| [自动取件旧版升级](ASSISTANT-DEFERRED.md) | 63 次交互，6 个会话 | `2e3403c` 写入的 12 条旧记录逐字节不变。追加 25 条记录，待取件副本冷启动不能取件，已取件副本冷启动可交付 |
| [待答复成果，断网 Linux 客机](ASSISTANT-HANDOFF.md) | 66 项专项测试，52 次交互 | 4 个会话。客机另跑续期、组件、模式和 WebP 共 297 次交互。各行专项测试有重合，不累加 |
| [待答复成果跨版本恢复](ASSISTANT-HANDOFF.md) | 50 次交互，5 个会话 | `6f10eb5` 的含历史备份恢复后，12 条原记录和 ZIP 保持一致，再用普通目录迁移，原私聊领取一次 |
| [续期与交付，断网 Linux 客机](ASSISTANT-POLICY.md) | 58 项专项测试，90 次交互 | 4 个会话。在同一客机另跑组件、模式和 WebP 的 207 次交互 |
| [整机安装选项](HOST-FEATURES.md) | 2,474 项对照 | 10 个函数，覆盖读取、解析、描述和档位写回。预览不会启动新任务 |
| [组件操作](COMPONENTS.md) | 627 项对照 | 22 个场景。验证先保存选择、执行失败后重试、停机时仅保存和延迟启用 |
| [组件记录升级](COMPONENTS.md) | 52 次交互，16 个会话 | 保留 a4dcf68 的 3 条开关记录，追加 7 条新记录。两种整机目录和混合存档均在失败后重试 |
| [组件恢复，断网 Linux 客机](ASSISTANT-COMPONENTS.md) | 47 项专项测试，103 次交互 | 普通用户，5 个会话。分别迁移待发 ZIP 和未确认回执，原有 54 次模式交互和 50 次 WebP 交互也通过 |
| [人工模式与自动模式](ASSISTANT-MODE.md) | 553 项对照 | 16 个场景共 25 个阶段。含 34 次管理操作、133 次桌面入口、32 轮微信桥调度和 8 次原生目录文件检查 |
| [控制请求跨版本恢复](NATIVE-CONTROL.md#模式与恢复) | 46 次交互，10 个会话 | 0b553c4 的旧控制请求按当时规则处理。同毫秒再写、控制文件未消费、两种失败及重试、三份种子均核验 |
| [断网 Linux 客机](ASSISTANT-MODE.md) | 35 项专项测试，104 次交互 | 普通用户运行第 36、37 组。核对 18 个像素，人工暂停与恢复后检查 ZIP 和唯一回执。包含 3 项文件链接测试 |
| [WebP 与文件规则升级](FILEGUARD.md#旧记录迁移) | 153 次交互，27 个会话 | 从 c5ae115 升级。原记录 20 条，新增 37 条。四份旧目录种子不变。另有两次直接导入不合规新目录被拒绝 |
| [文件规则对照](FILEGUARD.md) | 147 份样本，1,410 项检查 | 收件、自动发送、指定领取和图片处理。31 项额外拦截，另列静态图片重编码差异 |
| [图片批量，断网 Linux 客机](ASSISTANT-IMAGE-BATCH.md) | 17 项专项测试，56 次交互 | c5ae115 版，amd64 普通用户。3 项参数测试、11 项批量任务测试和 3 项链接测试。联调使用 4 个外层会话核对两份 JPEG 和逐件回执 |
| [助手调用固定任务](ASSISTANT-PC.md#原版对照范围) | 451 / 451 | 原客户端和助手均接受 255 条、拒绝 196 条。另列 13 条边界差异。这里只核对命令和参数 |
| [图片批量对照](ASSISTANT-IMAGE-BATCH.md#与原客户端核对) | 128 项 | 13 批、58 个语法拒绝、57 个本地边界。73 个任务中 2 个裁剪越界，65 张 PNG 和 6 张 JPEG 已逐件核对内容及归属 |
| [旧版会话接续](ASSISTANT-IMAGE-BATCH.md#与原客户端核对) | 62 次交互，6 个会话 | 保留 `4bd203d` 的 10 条旧记录，增加 18 条新记录。管理进程重启两次，待领任务由 2 项变为 1 项。仅提交一次批量请求 |
| [多件取回，断网 Linux 客机](ASSISTANT-MULTI-GET.md) | 11 项专项测试，66 次交互 | `4bd203d` 版，amd64 普通用户。8 项取件测试和 3 项链接测试。22 字节摘要直接下载，300 KiB 明细分块校验。冷启动后倒序领取、分别确认，二号站没有重复提交 |
| [批量取回与拒绝](ASSISTANT-MULTI-GET.md) | 94 项 | 对照原版选择、显示和退出码 22 项。另有 72 项本地边界。12 组共 742 次交互、24 次冷启动，98 次直接传输和 1 次分块传输。包含部分来源缺失、全缺失重试、64 件领取和 65 件拒绝，成功取得的 99 份文件逐字节一致 |
| [单件记录升级](ASSISTANT-MULTI-GET.md) | 200 次交互，12 个会话 | 保留 `4e1a528` 写入的 24 条记录和原回执。原仓与迁移副本分别按不同顺序领取，10 次确认成功，20 次重复确认被拒。旧事件为第 13 版，追加事件为第 18 版 |
| [断网 Linux 客机的文件通道专项](ASSISTANT-REPLIES.md#重复开启文件通道会怎样) | 30 项专项测试，107 次交互 | `4e1a528` 版的 amd64 普通用户验收，含 Windows 跳过的链接测试。核对重复开启、撤权再开启、两种目录迁移、5,049 字全文、群内已发段、私聊 ZIP 和成员撤权 |
| [私聊长回复](BRIDGE-FILES.md#私聊长回复迁移) | 57 次交互 | 原版读取逻辑核实普通目录只剩第 2、3 段，单区和整机导入均按原顺序投递。含历史备份另用 39 次交互验证旧版恢复 |
| [回复处理](ASSISTANT-REPLIES.md) | 1,106 / 1,106 | 对照原版 `reply.py` 的正文清洗 317 项、分段 710 项和发送节奏 79 项。清洗用例经过直接答复入口，核对待发正文与留存原文。计时用例中有 31 次还核对了实际投递器的等待时间 |
| [工作区出件](ASSISTANT-REPLIES.md) | 2,237 / 2,237，另有 6 个边界差异 | 用 20 组合成输入核对扫描、轮询、提及、领取和去重记录恢复。复原版拒绝同次列表重名，以及文件名带冒号、反斜杠、前导空格或 U+0085 的样本。另有 1 例独立扫描器在时钟回退后重新观察。未对照复杂内容检查和真实客户端送达 |
| [文件通道开启与移除](../workspace/filelink_enable_test.go) | 384 / 384 组 | 总计 1,152 次操作。四种初始授权状态、三种工作区文件组件状态、两区分别运行或停止，穷举三步开启和移除顺序。按原部署的文件通道、状态更新函数核对。宿主基线和对账固定为成功，未执行系统配置或凭据操作 |
| [文件通道记录升级](ASSISTANT-REPLIES.md#重复开启文件通道会怎样) | 63 次交互，6 个有效会话 | 用 `ef1c86e` 保存 4 条旧记录。升级后新增 16 条，原有结果摘要不变。核对 18 组授权状态，2 次接收、6 次拒绝入件。损坏校验和或版本改标的 3 个副本均被拒绝 |
| [回复记录升级](ASSISTANT-REPLIES.md) | 94 次交互，5 个有效会话 | 用 `9e307e9` 写入 11 条第 11 版记录，升级后旧记录及结果摘要保持不变，追加 39 条第 18 版记录。四次冷恢复中核对待发回复和 5,026 字符的原文，未重复投递。校验和损坏、旧事件改标新版的两份目录均被拒绝 |
| 无网卡 Linux 三区联调 | 36 次交互 | 以同一个普通用户运行会话和工作进程，经历两次会话重启，核对原私聊收到的 ZIP。仅证明应用层分发和进程恢复 |
| 两个用户的文件通道 | 2 组上传与下载 | 客机分别设置两组调用方和文件进程身份。各自首次上传 131,113 字节并读回 65,583 字节输出。第二次上传暂存 65,595 字节后撤权，两次被撤权的上传均未发布。下载数据已进入管道，复核失败后向上层返回 0 字节。恢复授权后仍能取到原件 |
| Linux amd64 客机 | 15 个测试包 | 在无网卡客机里以非特权身份运行各包测试，arm64 仅验证编译 |
| [工作区主机清单](WORKSPACE-STATE.md) | 287 / 287 | 版本 1 的公开字段与旧默认值，含 9 种状态、32 个失败阶段和 4 组端口 |
| [控制目录](NATIVE-CONTROL.md) | 480 / 480 | 过滤后的名单字节、目标用户、开关及模式请求 |
| [站点目录](NATIVE-STATIONS.md) | 384 / 384 | 登记与发布清单、授权、到期边界以及显式选站 |
| [多路传输与断点](STATION-CHUNKS.md#分块中断与续传) | 35 / 38 | 16 组调度、8 组上传、7 组下载和 7 组接手续传。块长、越界区间、截短文件三处不同 |
| [原版协议帧互读](STATION-CHUNKS.md#与留存客户端的对照) | 6 / 6 | 用原客户端产生的 28 个请求帧和上传数据块经过网关，原客户端读取实际响应 |
| [主循环收取助手回执](ASSISTANT.md#主循环收取已提交的答复) | 382 / 382 | 12 个独立会话、530 次交互。对照队首、原终端、私聊和群聊归属、失联重试、空白画面、重连提醒与退出 |
| [处理时间与归属对照](TURNS.md) | 330 / 330 | 双向读写 880 组记录，核对 25,810 个时间点。另有 15 组异常输入被拒绝，不计入对照总数 |
| [会话处理记录迁移](TURNS.md) | 186 次交互 | 完成站端自检，确认回复后分别迁移通信区与整机。验证延迟出件与未稳定文件、名单换序、重叠提醒、撤权和重启 |
| [上传续传](STATION-CHUNKS.md#从上传中断继续打包) | 64 次交互 | 私聊附件上传断线，同一站点补传缺块或只确认文件，再打包、断点下载并交还原会话 |
| [接收进程重启](STATION-CHUNKS.md#一次中断经过哪些进程) | 60 次交互 | 三路上传、两路取回，缺块续传和只补整文件确认，提前领取与重复确认被拒绝 |
| [创建重试与巡检补配](PAIR-RETRY.md) | 1,666 / 1,666 | 对照原版定时函数的 49 组场景，每组 34 个时点。含占用、五分钟冷却和撤权 |
| [待发附件与出件记录](STAGED-FILES.md) | 72 / 72 | 原版文件读写对照，核对收件人、摘要、顺序及记录条数 |
| [附件目录双向互读](STAGED-FILES.md) | 41 次交互、4 次迁移 | 原版读写与复原版互认暂存副本、文件队列和去重记录。两次异常导入均被拒绝 |
| [完整备份升级](STAGED-FILES.md) | 88 次交互、10 个进程 | 从 `b1f51e6` 恢复待发及已确认的文件，拒绝两份与事件历史冲突的目录 |
| [安装配置](HOST-FILES.md) | 1,122 / 1,122 | 通信开关、固定任务档位和站点上限的读取、规范输出与再次读取 |
| [整机目录互读](HOST-FILES.md) | 98 次交互、12 次迁移 | 原版函数核对四类通信配置、非连续编号、停机区与三次二号站自检 |
| [双页面切换](HOST-FILES.md) | 4 个分区、2 个页面 | 旧请求收到 409，新增任务与新增记录均为 0，重启后选区正确 |
| [会话槽号](PEER-SLOTS.md) | 157 / 157 | 在 1,430 次名单变更中核对私聊与群的编号、目录及目标 |
| [待确认消息和附件批次](PEER-BATCH.md) | 288 / 288 | 核对文件表示、会话归属、到期及重新载入 |
| [通信区状态文件](BRIDGE-STATUS-FILE.md) | 293 / 293 | 核对离线状态、队列计数、联系人和延迟字段 |
| [桌面状态与启动等待](BRIDGE-STATUS.md) | 1,144 / 1,144 | 核对近期记录、等待边界、校准收尾、桌面提示与退出状态 |
| [站点清单和发布](STATION-STATE.md) | 435 / 435 | 元数据恢复、发布顺序、续期和超过上限的待配对编号 |
| [微信调度与收集](DISPATCH-COMPARE.md) | 661 / 664 | 共 39 个会话、1,016 次事件，3 项未知阻塞原因保留脱敏 |
| [表格任务](TABLE-TASKS.md) | 115 组 | 68 组写表、9 组表头、38 组本地推断。未执行原版数据库 |
| [表格终端回执](ASSISTANT-TABLES.md) | 273 / 273 | 108 组多步变化，62 组双方拒绝。使用有类型的合成记录 |
| [收件读取与批次](INBOUND-RECEIVE.md) | 207 条时间线一致 | 共 588 次事件。另 6 项标签与图片边界由本地拒绝 |
| [传输客户端](XFER-CLIENT.md) | 355 / 366 | 含上传、下载、列表和清理。11 项本地边界全部归类 |
| [微信桥状态文件](BRIDGE-STORE.md) | 341 / 346 | 含排他创建、原子替换、异常回退和时间戳。5 项本地路径或内容限制 |
| [微信内存诊断](BRIDGE-MEMORY.md) | 200 / 204 | 171 份报告一致，29 项双方拒绝，另 4 项因本地数值限制而拒绝。核对进程归属、组件内存、控制组采样、峰值与提示 |
| [原格式互读](BRIDGE-FILES.md) | 31 次交互、6 次迁移 | 留存部署的原函数重写合成文件后，无附加索引也能继续两条已提交请求，重复提交为零 |
| [面板重启](PANEL-STORE.md) | 2 次刷新、2 个浏览器上下文 | 五点布局、两名联系人、一组群聊和自检结果保留。第 512 条后拒写且可读 |
| 工作区及通信规则 | 1,352 例一致 | 其中 1,024 例是不同健康状态的组合 |
| 微信细项对照 | 543 / 543 | 多行标题候选和 GB18030 的四例差异均已解决，详见[分区覆盖](ZONE-COVERAGE.md) |
|[分块传输](STATION-CHUNKS.md)|36 次交互、5 个进程|20 MiB 分三块核对完整摘要。超出 1 字节时不上传。另验证 3 次持久化重启|
|[旧批次升级](INBOUND.md)|32 次交互、6 个进程|从 `5d740f7` 恢复尚未送交的文件，补入两份同名文件，检查重命名、三份解包内容及领取回执|
|[附件下载](INBOUND.md)|237 / 237|下载轮询、超时、重名候选和失败提示|
|[入件检查](FILEGUARD.md)|8,960 / 8,960|类型、编码、扩展名、文件名规范化和容量|
|[图片处理](PICTURE.md)|105 / 105|共同判定项和动画保留。静态图片可能与原版像素或字节不同|
|[附件与说明的合并](INBOUND.md)|110 / 110 条时间线|685 个事件、141 次转发。逐步比较转发顺序、助手、正文与截止时间|
|[区域与桌面](LOCALE.md)|687 / 687|语言、时区、屏幕尺寸、字体和回滚|
|[受管目录与进程](MANAGED.md)|846 / 846|权限记录、进程结果、渲染和残留判断|
|[开放端口](OPENPORTS.md)|366 / 366|预留、占用、别名、准入和回滚|
|[目录状态](CATALOG.md)|247 / 247|合成来源、引用、更新与影响范围|
|[工作区出口](EGRESS.md)|683 / 683|合成状态、健康文本、选择变更和清除|
|[主机准备检查](HOST-STATUS.md)|719 / 719|含九项检查的 512 种组合。按完整报告核对缺项顺序、容量、功能档位、依赖与磁盘观测|
|[宿主诊断](HOSTCHECKS.md)|891 / 891|兼容性、解析器状态和宿主代理提示|
|[访问预览与登记](LOCALACCESS.md)|135 / 135|按留存代码静态分支生成独立预期，389 项检查。未执行原程序|
|[主机清理](HOSTCLEAN.md)|297 / 297|合成磁盘、缓存、临时目录、日志和保留版本|
|[Orca 运行时](ORCA-RUNTIME.md)|752 / 752|升级、缓存、锁、恢复失败及重启|
|[配对与启动入口](ACCESS.md)|328 / 346|18 例本地拒绝条件更严格，未分类差异为 0|
|[批次、编号和历史](BATCH.md)|444 / 444|合并时机、未读等待、名单淘汰、历史截断和对齐|
|[文件记录与待领列表](CLAIMS.md)|285 / 285|元数据、保留上限、大小和时间显示|
|[跨区文件批次与传输恢复](XFER.md)|116 / 116|480 次合成请求，含中断、重试和元数据复查|
|[端口组迁移](PORTGROUP.md)|380 / 380|分配、保留端口、冲突、部分失败及重试|
|[气泡历史](SEEN.md)|172 / 172|对齐、部分提交、旧记录过滤、已读上限、损坏文件和已知空屏|
|[微信五点校准](CALIBRATION.md)|215 / 215|模拟鼠标停稳、校验、窗口平移和尺寸变化|
|[助手启动与回执](ORCA-START.md)|701 / 701|会话重选、启动计时、等待处理、空闲和回复分段|
|[磁盘文件通道](XFER-DISK.md)|139 / 139|573 次请求，含真实临时目录写入、重名、列举、下载和过期清理|
|[通信区存档](ARCHIVES.md)|41 / 41|471 步。临时目录、写入、读取、重名、隔离和清理。撤权另做集成测试|
|[跨区文件清理](XFER-SWEEP.md)|309 / 309|发送暂存与收件按天清理，区分严格过期和临界时间|
|[助手参数](ORCA-CLI.md)|2,304 / 2,304|192 组流程，逐项核对参数次序、工作区、模型、提及文字、重试编号与超时|
|[多进程交接](WORKERS.md)|45 次交互，3 次重启|合成私聊和群聊各自恢复，错误目标的回执被拒绝，算力站校验一次|
|[助手和文件升级](WORKERS.md)|58 次交互，6 个主进程|从 `41158de` 的第 7 版记录继续，旧回合未重复提交，新回合仅提交一次|
|[面板识别](PANEL-OCR.md)|2 张 PNG，9 行|本机模型、浏览器预览、基线去重和编号复用后的旧页面保护。仅使用合成输入|
|[存档升级](ARCHIVES.md)|90 次交互、7 个进程|第 6 版到第 9 版。保留 11 条旧记录，失败分段和长文可恢复，撤权后再次重启也不可读取|
|[跨进程升级](RUNTIME.md)|66 次交互、6 个主进程|第 5 版到第 9 版。保留 7 条旧记录、2 个附件和新校准值，中断任务只提示一次|
|[助手终端](TERMINAL.md)|80 / 80|544 个事件。核对忙闲、句柄失效、群聊隔离和中断回执|
|[分区启停](LIFECYCLE.md)|349 / 349 条时间线|1,511 次操作。注入服务启停回执，核对失败后的资源和重试|
|[单站切换](STATION-JOBS.md)|2,304 / 2,304|对照原客户端选择逻辑。另在本地站端占满四个执行名额，验证拒绝切换|
|[后台任务重启与撤权](JOBS.md)|9 / 9 个场景|297 个事件、19 次重启。核对跨通信区归属、站点移除、授权撤回及重启后结果|
|[旧会话升级](JOBS.md)|45 次交互、5 个进程|从 `459a8a1` 读取旧记录，按第 9 版保存后续操作|
|[消息调度](DISPATCH.md)|955 / 955|1,302 次合成交互，含取消后的提示、重试时钟和状态文字|
|[文字比较](UNICODE.md)|21,439 / 21,439|包括按批比较全部 Unicode 标量值、组合、大小写和历史对齐|
|[准备与拆除](PROVISION.md)|360 / 360|970 项检查，含部分失败、重试与撤权|
|[模型设置与提示](MODEL.md)|430 / 430|180 个启动参数样例、126 个命令回复、116 个故障提示、8 个解析样例|
|[终端更换](RELAUNCH.md)|452 / 452|选择、同名旧终端、创建冷却和重查。另验证离线版拒绝复用旧句柄|
|[微信桥主循环](CYCLE.md)|132 / 132|695 轮，含准备窗口、让出、失联重查、状态和退避|
|[会话选择](VISITS.md)|206 / 206|294 轮，含私聊回访、首屏、群提及和回切|
|[存档和磁盘告警](HOUSEKEEPING.md)|215 / 215|471 次检查，涉及 11,371 条合成记录|
|[投递节奏与故障](DRAIN.md)|131 / 131|356 步，覆盖已发、未确定、错误、暂存丢失和限速|
|[接收中断](INFLIGHT.md)|416 / 416|摘要、标记、重启提醒、群转主控与过期|
|[消息耗时](TIMING.md)|564 / 564|早回执、发送起点、整数舍入、桥状态摘要|
|[活动时段与收件人](ACTIVITY.md)|375 / 375|2,865 次观察，覆盖发送、结束、重叠、重启和撤销|
|[工作区目录轮询](POLLING.md)|283 / 283|初始目录、稳定性检查、退避、重试和去重|
|[答复提及和主动领取](MENTIONS.md)|210 / 210|文件名边界、换行、编码、优先级与重名歧义|
|[站点观测](TELEMETRY.md)|718 / 718|帧、版本、传输、在线时间、工作负载和槽位合并|
| 维护与历史升级 | 74 次交互及旧版升级 | 从 `a1731e2` 保存的状态恢复已选站点和待确认回复，旧任务不重跑。另用 `70f181a` 的旧指令记录和未完成队列验证新调度流程。`64375bd` 的 17 次跨版本交互另核对回执、站点模式、来源引用与两类文件登记。`0f0805b` 的 30 次交互覆盖混合版本的文字比较、通知及编号复用。`fa141a8` 的 49 次交互验证旧 ZIP 单次领取、新目录扫描和回执恢复。`d3b55ed` 的 58 次交互覆盖 `/桥`、普通回执、未确认附件及旧 ZIP 的混合升级。`4d93309` 的 41 次交互覆盖历史基线、未确认回复、重试次数、失败文字和只读状态。`1cb5b22` 的 56 次交互验证 6 条旧历史和结果哈希不变、新旧回合衔接、模型恢复与提示 |
| 主机与通信区依赖 | 183 / 183 | 合成版本、缓存、摘要和补齐规则 |
| 环境准备与智能体 | 653 / 653 | 状态、故障注入、重试和维护 |
| 文件通道和用户目录 | 360 / 360 | 列表、授权、通信桥状态及合成目录 |
| 文件诊断和样本 | 372 / 372 | 气泡、回执、菜单、选择、样本和快照 |
| 空白主机联调 | 旧版 85 次交互 | [从创建到拆除](BOOTSTRAP.md)，两次重启分别核对待办恢复和确认后不重投 |
| 预置三区联调 | 旧版 93 次交互 | [画面与对话](ZONES.md)、任务、下载和恢复 |
| 浏览器界面 | 2 种初始状态 | 空白和预置环境各自连续两次自检和两次下载，逐字节核对 ZIP 内两份文件。另查调度命令、开始回执、领取确认、收发记录、停机、配额回填、切换模式、更改联系人和拆除 |
| 宿主清单 | 456 / 456 | 角色与容量、内存、占用状态、编号和端口预览 |
| 会话观察 | 464 / 464 | 选窗、布局、未读及回复前后画面条件 |
| 微信诊断 | 939 / 939 | 菜单 229、窗口 288、群提及 248、内存 146、通知 28 |
| 管理命令参数 | 11,706 / 11,706 | 对照 40 个子命令的格式、选项与错误报告，包含 9,968 个四位数字枚举样本 |
| 终端回执与答复 | 693 / 693 和 439 / 439 | 分别核对请求结果解析和终端文字提取 |
| 消息气泡与跨区文件 | 440 / 440 和 290 / 290 | 分别核对区域识别和文件交互规则 |
| 中文识别 | 6 张图，8 个区域，18 行 | [可选 OCR](OCR.md) 使用本地模型，识别框、文本和分数的处理与参考函数一致 |
| 上游协议 | 5 项 | 独立核对公开实现的协议测试 |
| 断网 Linux 客机 | 133 条命令 | 原版 pc 连接复原网关，核对代理、同步、任务及复制路径 |
| Windows 与 Linux 四进程 | 44 条命令 | 38 条正常返回，6 条预期拒绝或取消，核对权限回收、地区切换、重连和文件往返 |
| 可选工具 | 49 条命令 | 检查 14 个音视频相关输出、6 个文档和 3 个模型输出，含下载后的摘要对照 |
| 设置回放 | 57 次交互 | 18 条路径成功，含 2 次额外的合成配对回调，兼测状态冲突、参数错误和方法拒绝 |

Windows 下跳过了 `TestStoreSymlinks` 和 `TestBridgeTreeDirectoryLinks`，硬链接用例通过。两个跳过的用例均在无网卡 Linux 客机中通过。上述分项结果仅适用于各自的对照样本。管理参数映射、[47 条面板路径](PANEL.md)和站端设置回放属于不同接口。

四进程环境的外侧和内侧使用两条虚拟串口，Linux 客机不配置网卡。站端和 VM 分开持有各自的目录。文件样本为 537,865 字节，超过初始窗口。放入后从客机核对内容，反转字节再取回，接着测试重名和空文件。7 次开流中 5 次接受、2 次拒绝，拒绝后再次操作成功。两端均观测到非控制流的窗口更新。没有把文件正文写入流量统计。

文件通道试验中，测试环境为客机进程指定合成 UID、GID 并设置目录权限。另用合成目录检查默认 ACL 的继承和移入文件的权限修复。本版另有[独立安装验收](HOST-INSTALL.md)。运行 `python scripts/host_install.py` 预览四份清单。在隔离 Linux 客机中，增加 `--install-in-guest` 可验证新目录内的账号文件、属主与 ACL、拒绝覆盖及篡改检测。此项不计入 90 组。尚未验证宿主机账号、服务全生命周期和持续权限维护。

[网关套接字的分组和关闭](GATE-SOCKET.md)使用两个角色的独立主组。附加组实验单独核对挂载目录、站点文件和状态连接，不计入双区附件演练的交互数。

## 样本来源与判定方法

- 网关与 PC 代理参照 `5.3.30-compute55`，站端参照 Windows `1.6.7`，内置 VM 参照 `linux-v20261127.11`。
- 公开对照版本为 [Arras9005/wscompute-vm 的固定提交](https://github.com/Arras9005/wscompute-vm/tree/6a4c7a666f7a0ce7bb97506e948092b5bfd66ac0)。本地对照中，VM 两份 amd64 样本的 448 个同名入口里，446 个在消除外部相对位移后指令和可解析代码引用一致。两处差异位于程序入口与启动配置读取。这一结果只支持所比较版本之间的代码关联，无法据此判定作者身份或其他组件的来源。
- 字段、结构布局和固定版本来自样本元数据。函数级行为由调用关系、常量、回包与测试共同约束。临时目录、测试进程间适配、排队上限和故障注入属于复原工程的选择。
- 原始源码、构建环境与完整生产配置未取得。各功能以[成功条件及未覆盖范围](COVERAGE.md)为准。
