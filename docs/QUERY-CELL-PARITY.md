# 表格查询的空值、CSV 表头和预览

[任务范围](TABLE-TASKS.md) · [查询输入](../vmagent/query_input.go) · [投影和分组](../vmagent/query.go) · [CSV 输出](../vmagent/query_output.go) · [专项测试](../vmagent/query_cells_test.go)

## 空字符串和缺失值

在 `pc run 表格查询` 的内置查询中，JSON 字符串 `""` 是有值的文本，`null` 表示缺失。下面的三条记录可以在无外部工具的测试中复现差异。

```json
[{"id":1,"备注":""},{"id":2,"备注":null},{"id":3,"备注":"正常"}]
```

| 操作 | 修正前 | 修正后 |
| --- | --- | --- |
| `SELECT count(*) AS 全部, count(备注) AS 有值 FROM 表` | 3、1 | 3、2 |
| 按备注分组 | 空串与缺失值合成一组，共 2 组 | 共 3 组 |
| 前两条的备注预览 | `NULL`、`NULL` | `""`、`NULL` |
| 前两条导出为 `备注,id` | `,1` 和 `,2` | `"",1` 和 `,2` |

`.json`、`.jsonl`、`.ndjson` 共用同一记录读取逻辑。等值连接中，空串可以匹配空串，缺失值不参与匹配。文本 `"NULL"` 仍保留原文。内置数值聚合跳过缺失值，空文本参与数值运算会被拒绝。普通 CSV 输入沿用原规则，空字段与带引号的空字段都读成缺失值，因此重新导入查询产生的 CSV 时可能失去这一区别。

## 完整表头与回执

CSV 写入完整结果列名，列名按完整内容检查重复。回执每个列名最多 128 个 Unicode 码点，截取后允许显示相同的前缀。原来 129 字的别名会让整次查询失败。现在长别名可以用于现有受限语法内的查询，包含 `LIMIT 0` 在内的空结果仍写出完整表头。

输入列名上限仍为 128 个码点。SQL 至多 8 KiB，输出不超过 64 列和 32 MiB，完整表头和引号都计入字节数与目录配额。预览最多 20 行，每个值最多 64 个码点。[可选工具的查询计划](../vmagent/desktop_query.go)也按完整表头计算预算，工具语句仍只使用内部列序号和既有运算。没有新增语法、数据源或工具。

## 依据与验证

- Windows amd64 归档 `station.queryScript.asm` 第 179–186、228–240 行指向固定的 JSON 记录读取选项和结果输出逻辑。先输出带表头的完整 CSV，再把描述结果中的列名截到 128 字，预览字符串截到 64 字。
- `station.parseCSVQuery.asm` 第 146–149、182–183、269–279、336–362 行分别核验列名和可为空的单元格。[原客户端摘要](../recovered/original-deployment/usr/local/bin/pc#L2622)区分 `NULL`、`""` 与 `"NULL"`。空值对计数、分组与等值连接的影响依据上述读入方式和 SQL 语义推导。[已有的 COPY 长度测试](../vmagent/desktop_query_windows_test.go#L153)给出空串和空值的引号差异。
- 本轮使用合成记录、临时目录、固定队列回执和静态查询计划。没有启动原程序或外部数据库。未核对跨引擎的全部类型推断、数值显示、CSV 引号选择和无排序时的返回顺序。内置查询仍限[已有子集](TABLE-TASKS.md#查询范围)。

```sh
go test ./vmagent -run '^TestQueryCells' -count=1 -v
go test ./vmagent ./station ./cmd/pc ./cmd/station -run '^Test(Query.*|LoadTableStopsWhenCanceled|FixedTable.*|TableTask.*|FixedCSV|FixedZIP.*|FixedQueue|FixedPublishAndDiscard|TaskQueryArguments|PCTable.*|PCArchiveReceipts|DeferredQueryAndReplay|ObservedCLIQueryPreview|TableTransfer.*|SlotJob.*|ZoneFixedTaskParameters|ZoneVMGuestFixedQueueAlongsideFiles)$' -count=1
```

专项包括三种 JSON 后缀、含空键的多行联表、CSV 兼容、127 至 129 字的中文列名、8 KiB SQL、127 列联表中间结果、取消与写入限额。固定队列实测配额正好够用时发布完整文件，少 1 字节时无成果、无预览且不增加用量。

## 第 93 组从私聊到二号站

运行 `python -I -B -X utf8 scripts/assistant_query_cells.py`。[联调脚本](../scripts/assistant_query_cells.py)先尝试发送 JSONL。微信附件白名单会拒绝它，转交次数为零。站端能查询 JSONL 并不会扩大微信接收范围。之后分别向两个助手发同样三行数据的 JSON 文件，一个在后台查明细，另一个统计全部记录和有值的备注。跨回合的输入与等待请求都会被拒绝。

断开文件通道再恢复，重启工作区，原回合继续等待同一任务。关闭会话重开后，两个结果都能领取一次，无需再次启动算力站。明细表头保留 129 个字，预览仅显示前 128 个字。统计结果为 `3,2`。[旧版升级](VALIDATION-0.1.73.md#旧存档升级)另验旧结果保持 `3,1`。
