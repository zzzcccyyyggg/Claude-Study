# 固定文件任务的完成和校验提示

[任务队列](../vmagent/fixed_jobs.go) · [文件处理](../vmagent/fixed_results.go) · [客户端回执](PC-FIXED-RECEIPTS.md) · [任务列表](PC-JOBS-DETAILS.md)

## 用户看到的变化

在新任务发布成果后，`pc run`、`pc wait` 和 `pc jobs` 会在状态后显示同一条提示。以下编号仅用于演示。

```text
a  文件校验  已完成  文件校验完成
b  ZIP打包  已完成  ZIP打包完成
c  ZIP解包  已完成  ZIP解包完成
```

原先这三种任务的成功回执省略了 `message`。现在队列只在完成校验、确认未取消且成果发布成功后设置该字段。自检仍使用离线读写校验的原提示。其他任务、排队、运行和取消提示均保持原样。

给内容为 `abc` 的文件指定全零的 64 位十六进制期望摘要时，最后一行如下。

```text
d  文件校验  失败  SHA-256 不一致，实际 SHA-256：ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad
```

任务内部错误码为 `checksum`。队列把这次实际读取的摘要放入失败提示，`run` 和 `wait` 的前台命令以 1 退出。失败回执和列表中的这一项均只含 `id`、`task`、`state` 和 `message`。没有 `checksum` 结果、成果路径或大小。`pc --json jobs` 保持原有的精简三字段输出。文件不存在、读取失败、文件状态复核失败或任务取消时，均不生成这条错配提示。普通上传的校验错误和客户端对异常成功回执的检查不变。

## 证据和边界

依据为归档的 Windows amd64 算力站静态记录及[原始 pc 明文](../recovered/original-deployment/usr/local/bin/pc#L2589)。下表的汇编文件位于 `IDA/compute-station-windows-amd64`，队列方法使用 `station._ptr_taskQueue.` 前缀。

| 位置 | 可核实的行为 |
| --- | --- |
| `request.asm` 第 872–910 行，`submitArchive.asm` 第 27–34、80–86 行 | 对照三个 UTF-8 任务名，将原名与“完成”拼接传给 `submitTier` |
| `submitTier.asm` 第 31–40 行，`appendJob.asm` 第 13–14、55–57、79–81 行，`layouts.json` 第 3731–3734、4531–4534、4566–4569、4775–4778 行 | `success` 位于任务偏移 256，`jobInfo.Message` 位于任务偏移 24 加 64，`taskResult.note` 位于结果偏移 88 |
| `work.asm` 第 258–260、277–286、304、319–333 行 | 成功时采用 `success`，非空 `note` 经清理后覆盖默认提示 |
| `index.json` 第 4690–4703、4762–4766、7274–7278 行所列函数 | 校验成功分支 `0x1404f474c` 至 `0x1404f478a` 写入 `Checksum`。打包的 `runToResult` 在 `0x14053a849` 至 `0x14053a8f3` 写入 `Output` 和完成回调。解包的 `stageArchive` 在 `0x1404f6fc8` 至 `0x1404f712b` 写入 `Unpacked` 和完成回调。这三处均留下空 `note` |
| `submitArchive.func1` 的 `0x1404f478b` 至 `0x1404f4838`，`work.asm` 第 160–192 行 | 摘要不符时构造 `checksum` 错误，拼接 37 字节固定前缀和实际摘要，清空结果。失败分支将任务错误的文字经清理写入 `message` |

未运行原版。这里仅复原三项固定文件任务的确定文案和普通文件摘要，未扩展其他任务的 `note` 或通用文本清理逻辑。

## 离线回归

```sh
go test ./vmagent -run '^TestFixedFile(Completion|MismatchSource|CancellationMessage)$' -count=10
go test ./cmd/station -run '^Test(PCArchiveReceipts|PCArchiveFailedChecksum|AssistantJobsImportedFilePermissions|DeferredWaitSummary)$' -count=1
python -B -X utf8 scripts/assistant_pc.py
```

[队列测试](../vmagent/fixed_file_message_test.go)使用临时文件，检查大小写不同的同一摘要、同名文件替换为空文件、缺失输入、取消、重复查询和结果字段。[本地 PC 测试](../cmd/station/zones_pc_table_test.go)检查前台和后台回执、只读清单和重启。另以旧版三种没有成功提示的记录及没有实测值的校验失败记录重新启动，验证原文字和结果摘要不变。[助手脚本](../scripts/assistant_pc.py)通过标准输入输出驱动本地离线站，复查后台任务、领取结果和再次启动。

## 第 95 组实际文件往返

运行 `python -I -B -X utf8 scripts/assistant_file_results.py`。[联调脚本](../scripts/assistant_file_results.py)把两个回合分别交给二号站打包、校验。重启工作区后，等候命令和各自的任务清单显示同一条完成说明。原私聊在重开后领取 ZIP，核对两份内容，确认后不能重领。下一份独立会话解压这份 ZIP，重新领取其中一件。另一次校验故意提供错误摘要，只有当前任务的终端显示实测值。公共清单只有编号、任务名和状态，私聊没有附件。

共 84 次交互、7 个外层会话。[旧版升级](VALIDATION-0.1.74.md#旧存档升级)另行检查上一版的三种成功记录及摘要不符记录。

事件版本保持原值。重放使用记录中保存的 `Progress` 或旧版 `States`，仅由本次执行任务的工作协程设置新提示。重启不会为了补充提示重新执行任务，也不会改写已有回执。
