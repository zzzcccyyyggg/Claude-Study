# 从两份附件到区域销量表

一位联系人发来五笔销售记录和三家门店的区域表。按门店匹配后，甲和丙归东区，乙归西区。丁店没有匹配记录，联表后不计入任何区域。

| 门店 | 销量 | 区域 |
|---|---:|---|
| 甲 | 4、3 | 东区 |
| 乙 | 2 | 西区 |
| 丙 | 8 | 东区 |
| 丁 | 6 | 未登记 |

## 在面板查看

在 Windows 体验目录双击 `demo.cmd`，或在仓库执行 `go run ./cmd/station -offline-panel demo`。打开终端显示的本机地址，在“三区联调”点击 **合并两张表**。面板会提交两份合成附件，核对开始通知、站端任务号、助手回执和原联系人，并从实际收到的 CSV 读取两行。预期东区 15、西区 2。点击“下载汇总 CSV”可以检查原文件。

[浏览器入口](../cmd/station/panel_http.go)仅接受这一条预设的后台查询。界面没有自由 SQL 输入框，也不能指定本机文件或程序。

## 复测两位助手和管理进程重启

```sh
python scripts/assistant_join.py
```

[第 57 组脚本](../scripts/assistant_join.py)使用 3 个外层会话、52 次交互。与面板的单回合示例相比，这一组指定二号站，同时保留两位助手的请求。

1. 第一个回合收到 JSON、CSV 和一份备注。助手挑出前两张表，先传 CSV，后传 JSON。只上传查询选中的两份附件。引用另一个回合的文件、混入不合规的后缀或提供九个位置均会拒绝。
2. 第二个回合通过 [pc put](ASSISTANT-PUT.md) 将另两份文件暂存在二号站。在本轮已确认的文件中，可多次引用同一份材料。八个位置复用两份已上传的文件，无需上传八次。新任务按门店统计，结果为甲 7、乙 2、丙 8。
3. 收回文件授权后不能核对第一个任务的结果，也不能执行第二个任务。恢复授权，重启工作区管理进程，站端保留原任务。第二个请求先完成，再按第一个请求的任务号取回区域合计。合计仅提交两个任务。
4. 整机重开时不指定外部工具。逐份核对 CSV，先给出错误联系人的送达证据，确认回执仍可由原联系人完成。再次重启后不能重复领取。

以下参数对应第一个回合。每个路径都必须能与当前回合的入件记录逐一对应。固定任务通过 `assistant-pc` 的结构化参数提交，聊天正文不会当作命令执行。

```json
["pc","--站","2","run","表格查询","data/transfer/in/销量.csv","data/transfer/in/门店.json","SELECT 区域, sum(件数) AS 合计 FROM 表1 JOIN 表2 USING (门店) GROUP BY 区域","--bg"]
```

## 可选的 Windows x64 数据库工具

默认流程仅需内置 Go 实现。已有与[摘要清单](../station/tool_catalog_gen.go)匹配的 Windows amd64 版 `duckdb.exe` 时，可以把它单独放在本机目录。以下路径是示例。目录不会随记录迁移，程序也不会自动下载工具。

```powershell
$toolDir = 'D:\offline-tools\tables'
python scripts/assistant_join.py --table-tools $toolDir
go run ./cmd/station -offline-panel demo -table-tools $toolDir
```

持久入口 `-offline-panel-store`、`-offline-zones-store` 和 `-offline-zones-supervised` 及其空主机版本也支持在会话目录之后加 `-table-tools 本机绝对目录`。启动前验证文件和摘要，开站时再次校验。监督模式下只有父进程和新启动的站端需要这个目录。回放不重新执行查询。不给出目录仍可取回已完成的文件，新的查询使用内置实现。

[站端查询实现](../vmagent/desktop_query.go)通过已解析的字段序号、聚合和有界数值生成语句，输入字段和路径不会直接拼进 SQL。工具在临时目录运行，只读固定名称的副本，按任务限制输出。单线程，内存设置 256 MB，不自动安装或加载扩展。查询语法仍限[已实现的 SELECT 子集](TABLE-TASKS.md#查询范围)。没有指定排序时，各执行方式的行序可能不同。

| 边界 | 已验证的范围 |
|---|---|
| 站端任务 | 1 至 8 个位置，CSV、JSON、JSONL、NDJSON。显式启用固定工具后，站端也可读取 Parquet，并对 CSV 执行类型统计 |
| 微信通信区 | 一次最多 5 份不同入件。本例只传允许的 CSV 和 JSON。聊天文件检查仍拒绝直接发送 Parquet、JSONL 和 NDJSON |
| 数据量 | 每个查询输入最多 32 MiB。每张表最多 100,000 行、1,000,000 个字段值。传输通道、会话记录和临时目录另有限额，取最先触及的限制 |
| 验证依据 | 原客户端对照 343 项，327 项一致，16 项因回合归属、数量、文件名和来源限制拒绝。两个独立站端进程另验 24 项，含 4 次联表、5 次单表查询、1 次统计、12 次拒绝及 2 次无工具验证 |

单独复测工具分支时，将 `WSCOMPUTE_TABLE_TOOLS` 设为工具目录，执行 `go test -count=1 -tags stationtools -run '^TestWindowsQueryTools$' ./vmagent`。这组测试在本机生成输入，包含 Parquet。普通 `go test ./...` 不依赖 DuckDB。
