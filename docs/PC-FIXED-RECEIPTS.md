# pc 文件校验和 ZIP 任务的完成回执

[命令入口](PC-CLI.md) · [归档命令对照](PC-SOURCE-PARITY.md) · [回执校验与显示](../cmd/pc/fixed_archive_receipt.go) · [内存测试](../cmd/pc/fixed_archive_receipt_test.go)

`pc run 文件校验`、`pc run ZIP打包` 和 `pc run ZIP解包` 在收到 `done` 后先核对成果，再显示完成行与详情。直接执行 `pc wait 编号`，或取消时发现任务已经完成，也会核对同一份回执。这里使用现有固定任务协议，不新增任务和工具。

例如，打包完成后可以从输出取得确切的成果路径。

```text
job-1  ZIP打包  已完成
ZIP：成果/packed-job-1.zip
大小：1.5 KB
```

## 回执要求

| 任务 | 完成时核对 | 默认输出 |
| --- | --- | --- |
| 文件校验 | `checksum.sha256` 为 64 位小写十六进制，`bytes` 为 0 到 4 GiB 的整数，含两端 | SHA-256 和精确字节数 |
| ZIP 打包 | `output.path` 必须为 `成果/packed-编号.zip`，`bytes` 大于 0 且小于 4 GiB | ZIP 路径和可读大小 |
| ZIP 解包 | `unpacked.path` 必须为 `成果/unpacked-编号`，`files` 为 0 到 2048，`bytes` 为 0 到 1 GiB，均含两端 | 目录、文件数和可读总大小 |

- 给 `pc run 文件校验` 传入可选摘要时，参数允许大小写混合。客户端保留本次传入的值，收到完成回执后按小写比较，包括前台轮询得到的最后一帧。摘要不一致时退出 1，不打印该帧的完成行。单独执行 `pc wait` 时不从历史命令猜测预期摘要。
- `--bg` 收到排队或运行中回执即返回，不继续轮询。若第一帧已经是 `done`，仍检查成果。`failed` 和 `cancelled` 没有成功成果要求。前台等待遇到这两种状态退出 1，后台提交仅报告当次状态。
- 全局 `--json` 是本地扩展，保留同样的结果校验，只向标准输出写一份任务对象。中间进度不混入 JSON。回执无效时没有成功对象，诊断由命令入口写到标准错误。

## 行为依据和边界

[原版任务输出](../recovered/original-deployment/usr/local/bin/pc#L2740)规定文件名、字节数和解包数量范围。[跟进任务](../recovered/original-deployment/usr/local/bin/pc#L2822)在打印前检查成功结果。[提交](../recovered/original-deployment/usr/local/bin/pc#L3067)传递可选摘要，[等待与取消](../recovered/original-deployment/usr/local/bin/pc#L3196)按已有编号取回结果。大小显示沿用[原版换算](../recovered/original-deployment/usr/local/bin/pc#L535)，按 1024 进位。

复原站端的[任务字段](../station/folder_gen.go#L61)、[校验与打包](../vmagent/fixed_results.go#L149)、[解包](../vmagent/fixed_archive.go#L255)已经提供所需数据。此前直接客户端只显示普通任务行，对回执中的指定摘要也没有再次核对。此次沿用[原有请求路径](../cmd/pc/job_cli.go)，在客户端补齐核验与展示。

复原客户端按现有协议明确列举这三类完成回执的字段。重复键、大小写别名、额外字段或混入另一类成果时停止处理。缺少必填数字及显式 `null` 都不能解释为零。原版 Python 对象读取不能证明它会拒绝所有重复键和额外字段，这部分属于本地加严。

## 在本地复跑

在仓库根目录使用本地 Go 1.26 或更新版。

```sh
python -I -B -X utf8 scripts/pc_fixed_receipt_compare.py
go test -count=1 ./cmd/pc -run '^TestPCArchive'
go test -count=1 ./cmd/pc -run '^Test(ParseFixed|FixedJob|RunFixed|WaitFixed|CancelFixed|CancelSafeExec|PCStation|PCImage|PCQuery|PCJob|Job|Image)'
```

测试通过[站点夹具](../cmd/pc/station_fixture_test.go)提供固定的 `net.Pipe` 回包，核对请求编号、任务参数、输出和退出码。选择文件目录指向独立临时目录。文件名和摘要均为合成数据，未提交真实任务，未读取现有用户配置，也未执行打包、解包或外部工具。

[专项对照脚本](../scripts/pc_fixed_receipt_compare.py)按原始 JSON 保留同名字段，逐项检查 240 组输入。其中 174 组直接核对原版文本和退出码，48 组检查本地 JSON 扩展，18 组检查本地额外拒绝的字段组合。与[基础命令对照](PC-SOURCE-PARITY.md)部分重叠。另见[三区取件检查](PC-TASK-OUTPUT.md)。
