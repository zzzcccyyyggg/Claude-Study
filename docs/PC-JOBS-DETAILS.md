# pc jobs 的任务步骤和提示

四类表格任务的最新提示和拒绝条件见[入队与领取](FIXED-TABLE-RECEIPTS.md)。旧记录的状态和正文仍以原任务为准。

[命令入口](PC-CLI.md) · [原版明文对照](PC-SOURCE-PARITY.md) · [任务列表字段](../station/job_summary.go) · [排队数](VM-AGENT-QUEUE.md)

同一项后台任务在运行中和失败后，各查一次 `pc jobs`，可以看到以下两种输出。编号和路径均为示例。

```text
a  ZIP打包  运行中  处理中
a  ZIP打包  失败  找不到输入文件
```

旧版离线队列保留了这两条提示，生成列表时却只转交编号、任务名和状态。修正后，`jobs` 回复的每项包含 `id`、`task`、`state`，以及非空时的 `step` 和 `message`。空列表返回 `{"jobs":[]}`。查询只读取当前清单，不逐项调用 `wait`。

## 原版依据

- [归档 pc 第 3179–3193 行](../recovered/original-deployment/usr/local/bin/pc#L3179)用一次 `jobs` 请求取得清单，再逐项调用 [job_line](../recovered/original-deployment/usr/local/bin/pc#L2589)。原版保留非空的任务步骤和提示。终端限制分别为 120、300 个字符，任务名限制为 80 个字符。
- 留存的电脑端资料以研究目录 `原版复原/电脑端` 为基准。`layouts.json` 第 3700–3742 行记录 Windows amd64 的 `station.jobInfo`。前三个字符串是编号、任务名和状态，`Step`、`Message` 偏移为 48、64 字节，嵌入的 `taskResult` 从 80 字节开始。
- 同目录 `IDA/compute-station-windows-amd64/station._ptr_taskQueue.request.asm` 第 1227–1240 行识别 `jobs`。第 1651–1655 行逆序取记录。第 1681–1715 行复制后，从距离 `var_2A8` 起点 80 字节的 `var_258` 开始清空余下的结果字段。第 1751–1774、1792–1796 行把记录写入列表和 `jobs` 回复。这是归档静态证据。示例中的中文提示取自复原队列，未逐字核验原版每个任务的进度文案。

## 覆盖的路径

| 入口 | 可见内容 |
| --- | --- |
| [固定队列](../vmagent/fixed_jobs.go) | 沿用原有任务范围和由新到旧的顺序。运行、排队、取消和终态共享同一套筛选。详情只取上述五个字段，任务参数、各类结果、路径、查询预览和程序输出均不随列表返回。 |
| [独立站端](../cmd/station/main.go) | 无客机时直接返回固定任务列表。[客机合并](../cmd/station/native.go)保留客机在前、站端在后的顺序，两侧只转交列表字段。 |
| [直连 VM 回放](../cmd/vm-agent/desktop.go) | 依次合并 VM 任务、固定任务和已有回放条目。本机产生的 VM 任务若有退出回执，中文清单会显示[退出码和实际毫秒数](VM-NATIVE-JOB-MESSAGES.md)。预置条目和 JSON 扩展仍为三个字段。 |
| [普通 CLI](../cmd/pc/job_cli.go) | 默认文本显示非空的步骤和提示，按原有规则处理控制字符。`pc --json jobs` 和 `pc jobs --json` 是本地扩展，仍只输出三字段数组。工作负载中的 `running` 也保留三字段。 |
| [助手查单](../cmd/station/zones_job.go) | 先按工作区、站点、联系人、回合和文件权限筛选。`stdout` 可见非空的步骤和说明。`jobs` 数组与工作区管理查询仍只返回编号、任务名和状态。 |

列表不领取成果，也不会把 `wait` 或 `cancel` 的完整回执发给其他回合。任务名、步骤和说明均按字符截断并过滤控制字符。工作区管理进程重启时，仍在运行的站端保留清单。整机重新启动后，离线站不会从历史伪造运行中的任务。

## 第 86 组查单

```powershell
python -I -B -X utf8 scripts/assistant_job_details.py
go test -count=1 ./cmd/station -run '^TestAssistantJobs'
```

[联调脚本](../scripts/assistant_job_details.py)让同一个模拟联系人通过两个助手向二号站分别提交一份列数不齐的 CSV 和一次自检。查询一号站得到空列表，换用另一个回合的终端标识或任务号会被拒绝。查询和被拒绝的请求都不能改写会话。

工作区重启时，同一台算力站保留两条待领取记录。撤销文件授权会隐藏表格任务，自检仍可见。恢复授权后按提交的相反顺序领取。两个回合各自的查单文本与对应 `wait` 的最后一行相同。工作区的合并列表中找不到步骤或说明。

整机重开后，两个已保存的答复可以原样发回最初的模拟私聊。验证答复没有任务号、失败的诊断行或额外附件。全程 53 次交互、2 个外层会话，观测到 2 次任务提交。另有[领取前查询测试](../cmd/station/zones_job_details_test.go)，确认已经失败但尚未领取的任务也可以查到具体原因。

## 离线复测

[同一网关上的两套客户端](PC-TRANSFER-LAB.md#同一个网关上的任务列表)会实际运行成功的自检和缺少输入文件的 ZIP 打包。两次查单均包含 VM 预设条目。归档明文和 Go 终端显示一致，JSON 扩展保持三个字段。

```sh
go test ./vmagent ./cmd/vm-agent ./cmd/station ./cmd/pc -run '^Test(DesktopJobListDetails|Station(Guest)?JobListDetails|FixedJobSummaries|PCJobsDetailsAndCompactJSON)$' -count=20
```

- [队列测试](../vmagent/job_summary_test.go)合成含全部结果字段的记录，核对列表字段、顺序、权限过滤和工作负载，确认查询后完整结果仍在。
- [站端测试](../cmd/station/job_list_test.go)通过 `net.Pipe` 连接本地网关和站端，暂停正在打包的合成任务，查到“处理中”后放行。输入文件有意缺失，随后核对失败提示。另用客机合成回复测试合并顺序和附加字段剔除。
- [直连测试](../cmd/vm-agent/job_list_test.go)只查询本地模拟工具清单，使用临时目录做自检，核对空列表和混合任务的顺序。
- [CLI 测试](../cmd/pc/job_list_test.go)核对单次请求、文字顺序、显示长度、控制字符和两种 JSON 参数位置。测试不连接外部站点，不运行原版程序。
