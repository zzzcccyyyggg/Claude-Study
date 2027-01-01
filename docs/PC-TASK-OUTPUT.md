# 从电脑端回执到三区领取

[原版 pc](../recovered/original-deployment/usr/local/bin/pc#L2822) · [命令行检查](../cmd/pc/fixed_output_receipt.go) · [站端取件](../cmd/station/zones_station_jobs.go) · [会话回放](../cmd/station/zones_job.go)

同一项工作有三个可分别核验的结果。算力站报告任务状态，终端显示回执，微信会话收到简短答复或领取提示。收到一条完成回执时，文件可能仍在算力站。[第 85 组](WORKSPACE-FILES-DELIVERY.md)还核对最终 ZIP 解开后的字节和收件人。

## 如何复测

在源码根目录运行。对照程序从受校验的明文中提取函数，以合成回执核对请求和显示。站端用真实的本地小图和 CSV 跑三种领取方式。视频和音频的格式测试只提供回执。

```powershell
python -I -B -X utf8 scripts/pc_source_compare.py
python -I -B -X utf8 scripts/pc_fixed_receipt_compare.py
go test -count=1 ./cmd/pc -run '^Test(PCStatus|PCOutput|PCArchive|PCImageBatchFirstResult|FixedTable)'
go test -count=1 ./cmd/station -run '^Test(ObservedCLI|FixedOutput|PCTransferHistory|ImageFormatsPCGateway)'
```

## 先确认站点

[原版状态命令](../recovered/original-deployment/usr/local/bin/pc#L433)先检查参数和所选站号。显式选择未配对的站号退出 1。参数有误退出 2。合法路径的父目录缺失或为普通文件时，`pc status` 会提示该套环境未配置本地算力站，不尝试连接也不创建目录。目录存在而连接失败时按网关离线或过期提示。这两类不可用状态都退出 3，`--json` 将原因放入 `reason`。目录存在本身也不能证明已配对。[定向测试](../cmd/pc/status_directory_test.go)分别计数目录检查和连接尝试。

## 完成回执

| 场景 | 验证和呈现 |
| --- | --- |
| [普通输出](../station/output_format.go) | [原版清单](../recovered/original-deployment/usr/local/bin/pc#L2741)共 25 个任务，包含可选后缀的 29 种路径组合。要求完整匹配 `成果/前缀-任务编号.扩展名`，文件大小大于 0 且小于 4 GiB。任务号本身可含连字符 |
| [文件校验、ZIP 打包和解包](PC-FIXED-RECEIPTS.md) | 校验任务保留本次提交的预期摘要。打包使用普通输出。解包检查目录、文件数和总字节，最多 2,048 个文件及 1 GiB。普通回执不触发目录下载 |
| [表格](PC-TABLE-RECEIPTS.md) | 概览和统计显示各自摘要。查询先核对 CSV 再显示预览，预览中的不可打印字符转义，原文件字节不变 |
| 视频信息与抽帧 | 信息包含时长、分辨率和编码。抽帧单独使用 `frame`，宽高各为 1 至 8,192，乘积不超过 16,777,216。没有文件长度时只允许有上限的单次读取，延后描述符用 `-1` 表示未知长度 |
| 响度统一 | 先核对 MP4 或 M4A 文件，再核对输入输出的整段响度和真峰值。四项均须在 −200 至 100 内 |
| 自检和工具自检 | 无需文件。显示进度和结束状态，终端失败与传输中断分开记录 |

[原版请求函数](../recovered/original-deployment/usr/local/bin/pc#L509)先要求回复体为对象，随后才进入任务编号、状态及成果检查。命令行保留原始 JSON 直到校验完成，以区分缺失、`null` 与有效的零。重复键、大小写别名和混入其他结果等情况会被额外拒绝。这些限制来自离线实现。站端的取件检查面对的是已解码的类型化回执。

## 三区里的三种领取方式

| 操作 | 观察到的过程 |
| --- | --- |
| 前台执行 | 上传、提交、按需等待，完成后读取已核准文件。相邻相同进度只显示一行 |
| 后台提交再等候 | `--bg` 返回第一次观察到的状态，即使已经完成也先保留在站端。`wait` 得到结果后自动取件 |
| 助手显式延后领取 | 在已有私聊和文件权限范围内，`wait` 只保存成果路径和摘要。随后 `get` 使用该会话持有的相同路径。目录迁移不会凭空恢复对旧站点的访问权 |

[领取前检查](../cmd/station/zones_output_identity_test.go)在两条路径中各拒绝 28 种异常回执，包括任务编号尾部相同、文件类型错误、零字节、混合结果和解包超限。检查不通过不会发出 `get`、消耗下载预算或授权目录。离线会话的单件传输上限仍为 20 MiB。表格查询和转 Excel 在超过 20 MiB 且至多 32 MiB 时可显示完成信息，但不会下载。

## 回放与重试

- 第 40 版历史保留状态、步骤和说明。继续使用 `table_receipt` 字段以兼容旧存档。旧版延后领取按原来的状态行和预览显示，新记录使用完整终端摘要。[回放测试](../cmd/station/zones_observed_cli_test.go)比较第 39 版普通图片与延后查询记录在重开及追加操作后的字节。
- 仅在网关明确表示请求因限速尚未转交时重试。图片等待被拒绝一次、随后成功时，终端记录一次已受理的 `wait`。没有再次提交任务。
- 同一状态、步骤和说明连续出现时，保留首条并记录额外重复次数。逐项保留已受理请求，复读时核对总次数。[长任务测试](../cmd/station/zones_output_identity_test.go)用 4,800 次合成的运行中观察和一次完成回执验证步骤或说明变化、错误计数以及终态不可重复。实际耗时和真实链路的吞吐量不在这项测试范围内。
