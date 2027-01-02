# pc jobs 的虚拟机任务退出提示

[任务列表字段](PC-JOBS-DETAILS.md) · [站端摘要](../vmagent/native_summary.go) · [助手回执](../cmd/station/zones_pc_toolchain.go)

同一任务结束后，`pc jobs` 的中文行会显示退出码和原始毫秒数。示例里的编号已缩短。

```text
vm-a  虚拟机工具链  已完成  退出码 0，用时 2 毫秒
vm-b  虚拟机命令  失败  退出码 23，用时 71 毫秒
vm-c  虚拟机命令  失败  运行超时，退出码 -1，用时 1100 毫秒
vm-d  虚拟机命令  已取消  已取消，退出码 -1，用时 9 毫秒
```

末行的两个“已取消”分别来自状态列和任务提示。当前台命令返回 1 时，客机退出码仍可能是 23 或 -1。这里取客机记录的值。持续时间可以为 0，不能从四舍五入后的秒数倒推。

## 为什么补这一列

之前的 [直连客机测试](../cmd/vm-agent/job_list_test.go)把本地工具链任务和预置记录都断言为三字段。用临时目录查询默认离线清单，旧代码能在 `exec.read` 中读到退出码 0、用时 2 毫秒，随后查单只显示“已完成”。独立助手回合也复现了相同的缺列。实测耗时每次可能不同，测试根据本次的实际回执核对。

[列表说明](PC-JOBS-DETAILS.md)区分中文行和 JSON 输出。预置记录仍然只有三个字段。

### 静态依据

以下文件名相对于留存的电脑端研究资料。样本和反编译文本不需要随源码包分发。

- `layouts.json` 第 6593–6643 行记录 `vmproto.ExecExit`。退出码、超时、取消和耗时的偏移依次为 24、48、49 和 56 字节。第 3700–3742、4530–4534 行给出任务内嵌的 `jobInfo` 及其状态和提示字段。
- Windows amd64 静态报告 `station._ptr_vmController.submitToolchain.asm` 第 141 行将工具链交给 `submitCommand`。其第 624–659 行及 `submitCommand.gowrap1` 调用 `watchCommand`。
- `station._ptr_vmController.watchCommand.asm` 第 367–432 行使用整数退出码和毫秒数。归档字面量位于 `0x1407A4401`、`0x14078F0F0`、`0x140791AC5`，长度各为 31、12、15 字节。取消标志先于超时，再判断退出码。该函数第 41–52 行捕获状态与提示，符号 `watchCommand.func2` 的 `0x14053508A–0x1405350CC` 把它们写入任务的 56 和 88 字节位置。
- `station._ptr_taskQueue.request.asm` 第 1602–1623 行返回当前任务，取消完成的任务不会重写已确定的状态。第 1651–1715 行生成列表时保留提示，清除任务结果。[归档 pc 的 job_line](../recovered/original-deployment/usr/local/bin/pc#L2589)显示状态和非空提示。[jobs 和 cancel](../recovered/original-deployment/usr/local/bin/pc#L3179)使用这一路径，`pc wait vm-…` 仍从原输出通道读到末尾。

## 展示边界

| 路径 | 处理 |
| --- | --- |
| [直连 VM](../cmd/vm-agent/desktop.go) 和 [站端适配](../vmagent/station.go) | 按原清单顺序，仅从同编号的已结束记录取提示。原有 64 条完成记录的淘汰规则不变。运行中、正在取消、没有退出记录、仅有预置数据时不添加提示。重复取消已结束任务可读原提示。客机内部信号仍只回确认。 |
| [站端合并](../cmd/station/native.go) 和 [网关](../gate/replay.go) | 沿用已有列表字段和转交路径。固定任务、预置记录和原有排序不变。列表不附带标准输出、文件路径、信号或项目变化。 |
| [普通 pc](../cmd/pc/job_cli.go) | 中文文本显示提示。两种位置的 `--json` 都只对 `jobs` 返回原有的 `id`、`task`、`state` 三字段。 |
| [助手查单](../cmd/station/zones_job.go) | 只有当前回合在原站点已经成功核验过的退出回执才有提示。只知道终态时留空，之后显式等待成功才补上。没有新增读取。结构化列表仍是三字段。另一个回合、普通工作区查询和持久历史均不会取得私人任务的提示。 |
| [本地面板](../cmd/station/panel/panel.js) | 活动工作负载只列运行中和取消中的任务。群聊自检跟踪自己的固定任务。两处均不加入客机任务历史。 |

助手沿用[输出核验](../cmd/station/zones_pc_exec.go)和[只读历史分支](../cmd/station/zones_history.go)，只在内存收据上保留格式化后的短句。此次未改命令、授权、启动方式、任务结果、历史版本或工作负载。原站端另有无参数恢复失败时查询未恢复软件包的分支，见 `submitCommand.asm` 第 602–619、654–658 行及 `watchCommand.asm` 第 433–514 行。这里没有增加任何此类查询，也不根据连接中断或特殊空闲原因推测退出信息。

## 离线复测

```sh
go test ./vmagent ./cmd/vm-agent ./cmd/pc ./cmd/station -run '^Test(NativeJobExitMessages|NativeJobSummaryScope|DesktopJobListDetails|PCNativeJobSummaries|AssistantNativeJobMessages|AssistantNativeExitEvidence)$' -count=20
python -B -X utf8 scripts/assistant_toolchain.py
python -B -X utf8 scripts/assistant_exec.py
```

- [退出回执](../vmagent/native_summary_test.go)和[终端测试](../cmd/pc/native_summary_test.go)覆盖成功、失败、零退出码超时、取消优先、旧记录、重复取消、真实临时清单和两种 JSON 参数位置。没有执行供应方程序。
- [回合测试](../cmd/station/zones_native_summary_test.go)覆盖缺失字段、编号错误、输出校验失败、两页输出、旧条目、错人查询和重复读取中断。
- [工具链脚本](../scripts/assistant_toolchain.py)和[本地检查脚本](../scripts/assistant_exec.py)使用合成数据、临时目录和复原程序已有的固定离线操作。分别核对 79 次、107 次交互。未请求联网安装或连接真实设备。
