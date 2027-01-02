# 表格任务的提交检查和完成提示

[表格任务](TABLE-TASKS.md) · [输入检查](../vmagent/fixed_table.go) · [入队顺序](../vmagent/fixed_script.go) · [完成回执](../vmagent/fixed_jobs.go) · [文件任务的同类提示](FIXED-FILE-MESSAGES.md)

## 哪些请求会取得编号

`表格概览`、`表格统计`、`表格转Excel` 和 `表格查询` 在排队前检查输入文件。以前提交空文件也会取得编号，`--bg` 会先显示已受理，随后任务才失败。现在前台和后台在同一次 `run` 就能知道此类输入不合要求。

| 已通过参数及权限检查的输入 | 站端响应 | 队列变化 |
| --- | --- | --- |
| 前三项输入是空文件、目录或超过 32 MiB | `badcsv`，表格任务只接受带表头的 UTF-8 逗号分隔 CSV，文件不能为空且不能超过 32 MiB | 无 |
| 查询的任一输入是空文件、目录或超过 32 MiB | `badtable`，查询接受 1 至 8 份 CSV、Parquet 或 JSON 文件，每份须在 32 MiB 以内且不能为空 | 无 |
| 找不到输入或上级目录 | `notfound`，没有这个文件或文件夹 | 无 |
| 每份普通文件为 1 到 33,554,432 字节，含两端 | 继续按原有队列容量和调度条件受理 | 受理后才取得编号 |
| 文件非空，但实际处理时发现列数不一致等内容错误 | 已受理的任务进入 `failed` | 可查失败回执 |

表格查询按参数顺序检查每一份输入，也检查没有在查询中引用的文件。最后一项查询文本不当作文件名。检查失败时请求编号仍与来信一致，响应只有错误码和说明。没有任务编号，不淘汰旧记录，不触发任务变更通知。直接 `pc run` 返回 1，不切到另一站重发。此前已经传好的输入仍在原处。

## 完成后看哪里

成功回执的 `message` 会出现在 `pc run`、`pc wait`、晚到的 `pc cancel` 和 `pc jobs` 文本中。示意编号如下。

```text
a  表格概览  已完成  表格概览完成
b  表格统计  已完成  表格统计完成
c  表格查询  已完成  表格查询完成
d  表格转Excel  已完成  表格转Excel完成
```

运行、排队、取消、处理失败、成果提交失败时不会提前填入成功消息。查询的 CSV 和 Excel 文件仍按实际字节计入目录用量。详情仍由 `run` 和 `wait` 提供，任务清单不带表格正文、预览或文件描述。`pc --json jobs` 保留 `id`、`task`、`state` 三个字段。原私聊的简短答复不拼入终端提示。

## 静态依据

以下位置来自归档 Windows amd64 算力站。汇编行号相对 `IDA/compute-station-windows-amd64`，地址为同一样本的静态虚拟地址。匿名函数按 `names.json` 的入口和长度只读核对。

| 位置 | 观察 |
| --- | --- |
| `station._ptr_taskQueue.submitCSV.asm` 13–15、83–88 行，`submitCSVStats.asm` 和 `submitExcel.asm` 各 12–14、108–113 行 | 三个单文件操作先调用 `csvInput`，成功后才进入 `submitWithTool`。转表的 14 字节任务名位于 `0x140790cb3` |
| `station._ptr_Station.csvInput.asm` 30–41 行，`station._ptr_taskQueue.submitTableQuery.asm` 20–28、60–86、191–196 行 | 单文件和查询逐项调用 `probeInput`，每份上限均为 `0x2000000`。查询先分离 SQL 与输入 |
| `(*Station).probeInput` 的 `0x14050bc46` 至 `0x14050bcf4` | 检查路径、普通文件类型、大小大于零且不超过上限。三组错误码及文字分别在 `0x140de3d80`、`0x140de3de0`、`0x140de4000` |
| `station._ptr_taskQueue.submitWithTool.asm` 62–89 行、`work.asm` 257–333 行，`layouts.json` 4775–4778 行 | 成功消息由任务原名与“完成”拼成。结果中偏移 88 的非空 `note` 才覆盖默认值 |
| `submitCSV.func1` 的 `0x140501794`、`submitCSVStats.func1` 的 `0x140504f0d`、`submitExcel.func1` 的 `0x1405a56bd`、`submitTableQuery.func1` 的 `0x140503fa0` 和 `runToResult` 的 `0x14053a849` | 四条成功分支写入各自的结果及所需的提交回调，均未写入覆盖提示 |

[原始 pc 明文](../recovered/original-deployment/usr/local/bin/pc#L2589)第 2589–2601、2825–2844 行在任务行展示消息，再给出表格明细或成果。开源 `compute-station/cmd/compute-station/jobs.go` 第 17–46 行也把提交检查与取得任务记录区分开，该版本没有上述四个固定表格任务，无法据此推出具体错误码或中文文案。

## 离线边界与复测

检查在队列权限确认后、历史淘汰前进行。只用已验证的相对路径，从现有临时工作目录逐级只读查询元数据，不新建目录，不读取正文，不等待正在处理文件的工作协程。队列检查和后续读取之间文件可能变化。实际处理器继续在文件通道内复核忙碌状态、大小、文件版本和内容。现有限制仍适用于链接、路径、允许的扩展名、查询语法和输入格式。提示中的格式清单沿用原文，内置处理器的具体能力见[表格任务](TABLE-TASKS.md)。没有接入外部工具。原处理器的沙箱阶段并未在本地发生，运行中继续显示现有进度。

```sh
go test ./vmagent -run '^TestFixedTable(Admission|TerminalMessage|RecheckAfterAdmission|HistoryCapacity|BusyLaneAndCancellation|PublishFailure)$' -count=1 -v
go test ./cmd/pc -run '^TestPCTableQueueReplies$' -count=5
go test ./cmd/station -run '^Test(PCTableAdmission|PCTableMessageHistory|PCTableReceipt|PCTableFailedReceiptReplay|PCTableLegacyFailedReplay|ObservedCLIQueryPreview|ObservedCLIV39Replay)$' -count=1 -v
```

- [队列](../vmagent/fixed_table_receipt_test.go)使用临时目录和内存预留，验证 1 字节、32 MiB、超出 1 字节、空文件、目录、缺件、第八份输入、权限优先、满历史与排队后改写。另验文件通道占用时仍能取消，配额不足不出现完成消息。
- [直接命令](../cmd/pc/table_admission_test.go)把真实离线队列回包送给内存管道中的命令入口。[站端与助手](../cmd/station/zones_table_message_test.go)经本地网关执行，覆盖普通站和附带合成客机两种模式。空文件测试直接走站端文件上传。聊天入口仍会更早拒绝空附件。

## 从提交到私聊交付

在源码根目录运行[表格回执专项](../scripts/assistant_table_receipts.py)。默认使用本机 Go 禁网构建本项目的 `station`，所有输入和会话都放在临时目录。也可加 `--station` 指定已编译的本项目离线程序。

```sh
python -I -B -X utf8 scripts/assistant_table_receipts.py
```

新版路径共 76 次交互、6 个外层会话。二号站前台处理概览和查询，后台处理统计和转 Excel。脚本核对四项完成提示，关闭后重开，检查历史文件内容未变、没有启动算力站。私聊只显示简短答复。查询附件经过错人确认被拒和原私聊确认，再核对 CSV 各行。Excel 由正确的联系人领取，检查单元格、数值总和和以等号开头的文本。再次重开后没有重复排队。

在 Windows x64 上可以追加本项目 0.1.77 离线体验包的升级对照。将下方示例路径换成旧版 `station.exe`。脚本先校验 SHA-256，只有与已归档版本一致的副本才会在临时目录中运行。

```powershell
python -I -B -X utf8 scripts/assistant_table_receipts.py --v77-station "旧版体验包\station.exe"
```

旧版提交后由新版重开，另外运行 76 次交互、6 个外层会话，两组共 152 次交互、12 个会话。旧任务保留原来没有成功提示的记录，已保存的结果可直接交付。两组均只使用合成数据和本项目的离线程序，不依赖供应方程序或真实站点。
