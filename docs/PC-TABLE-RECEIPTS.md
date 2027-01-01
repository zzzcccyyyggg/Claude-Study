# pc 固定任务的表格回执

[tableSummary](../cmd/pc/fixed_table_receipt.go#L19)只在非 `vm-` 任务的状态为 `done` 时生成下列三种摘要。其他任务和状态返回空串。摘要本身不带首尾换行。原版 [follow_job](../recovered/original-deployment/usr/local/bin/pc#L2822) 在任务状态后追加摘要，表格查询先显示[结果文件信息](../recovered/original-deployment/usr/local/bin/pc#L2753)，再显示查询预览。文件路径和字节数由外层校验，摘要函数不会打开任何文件。

| 任务 | 原版依据 | 输入与显示 | 原函数对照 |
| --- | --- | --- | --- |
| 表格概览 | [csv_summary](../recovered/original-deployment/usr/local/bin/pc#L2605) | `csv` 的数据行数在 0 至 33,554,432 之间。列名可为空、包含逗号或重复。 | 10 组 |
| 表格统计 | [stats_summary](../recovered/original-deployment/usr/local/bin/pc#L2639) | `stats` 的数据行数和每列的估计不同值数各自检查相同范围。列名非空，类型以大写字母起始，最长 32 字符。空值百分比去掉外引号，最小、最大和平均值保留引号，缺失或为 `null` 时省略。 | 10 组 |
| 表格查询 | [query_summary](../recovered/original-deployment/usr/local/bin/pc#L2622) | `query` 的行数在 Go 的非负 `int64` 范围内，列名非空。预览恰有 `min(rows, 20)` 行，各行与列数一致。空值显示为 `NULL`，空字符串显示为 `""`，字符串 NULL 显示为 `"NULL"`。超过 20 行显示取回 CSV 的说明。 | 12 组 |

三类结果均要求 1 至 64 列，列名不超过 128 个 Unicode 码点。统计可选字符串和查询单元格最多 64 个码点。按原版 [printable](../recovered/original-deployment/usr/local/bin/pc#L2617) 对字符串先加 JSON 引号，再转义不可打印字符，保留可显示的中文、引号内的标点以及 `<>&`。测试包括换行、方向控制符、不换行空格和补充平面的格式字符。

## 原始回执和显示

接收时传入完整回执的 `json.RawMessage` 和已经解码的 `station.JobInfo`。外层负责核对任务编号、状态和顶层字段。[内部字段检查](../cmd/pc/fixed_table_receipt.go#L61)区分缺失数值、`null` 和有效的零，拒绝把 `null` 列名当作合法空串，并要求原始结果与显示对象一致。沿用客户端的严格字段检查，额外拒绝结果对象里的重复字段、大小写别名及未声明字段。校验失败不返回部分摘要。

显示已经核验过的结构时可传 `nil`。此时仍检查值域、长度与预览形状，但无法还原 JSON 解码时丢失的信息。展示逻辑只生成终端文本，不生成聊天消息，不执行查询或传输任务。

## 离线复测

在仓库根目录运行以下命令。

```powershell
go test -count=1 -run '^TestFixedTable(Source|Limits|Wire|Scope)$' ./cmd/pc
```

本地通过四个测试。[原函数对照](../cmd/pc/fixed_table_receipt_test.go#L49)逐项核对 8 个成功摘要和 24 个拒绝原因。另有 [20 个值域边界](../cmd/pc/fixed_table_receipt_test.go#L91)、[6 个字段冲突](../cmd/pc/fixed_table_receipt_test.go#L163)和[任务范围与显示一致性](../cmd/pc/fixed_table_receipt_test.go#L190)检查。后三类只计入 Go 回归。

以下 PowerShell 命令可重新核验 [32 个固定样例](../cmd/pc/fixed_table_receipt_test.go#L14) 的原始期望值。它先验证归档摘要，只编译四个指定函数的语法树，不导入原模块、不运行入口，也不需要真实数据文件或服务。

```powershell
@'
import ast,builtins,hashlib,json,re
from pathlib import Path
source=Path("recovered/original-deployment/usr/local/bin/pc").read_bytes()
if hashlib.sha256(source).hexdigest()!="3d293c4f3c3117c23e1e98bfb4618f84d483e108ade7a7440a3ebc1c14099e65":
    raise ValueError("unexpected pc")
names={"printable","csv_summary","stats_summary","query_summary"}
nodes=[f for f in ast.parse(source).body if isinstance(f,ast.FunctionDef) and f.name in names]
if {f.name for f in nodes}!=names or len(nodes)!=4 or any(f.decorator_list for f in nodes):
    raise ValueError("unexpected reference functions")
safe="any dict int isinstance len list min str type"
env=dict(__builtins__={k:getattr(builtins,k) for k in safe.split()},json=json,re=re,Failed=ValueError)
exec(compile(ast.Module(body=nodes,type_ignores=[]),"pc","exec"),env)
def compare(key,value):
    try:
        summary = env[key + "_summary"]
        return {"text":summary(value)}
    except ValueError as exc:
        return {"error":str(exc)}
text=Path("cmd/pc/fixed_table_receipt_test.go").read_text(encoding="utf-8")
rows=json.loads(text.split("const tableSourceCases = "+chr(96),1)[1].split(chr(96),1)[0])
if len(rows)!=32:
    raise ValueError("wrong fixture count")
for row in rows:
    expected={k:row[k] for k in ("text","error") if k in row}
    if compare(row["key"],row["value"])!=expected:
        raise ValueError((row["key"],row["name"]))
print("matched",len(rows),"summaries",sum("text" in r for r in rows),"errors",sum("error" in r for r in rows))
'@ | python -I -B -X utf8 -
```

已核对的输出为 `matched 32 summaries 8 errors 24`。这组样例验证摘要函数，不覆盖外层文件校验、任务执行、网络或微信投递。

[基础对照](PC-SOURCE-PARITY.md)还会把同一组 32 份输入送到 `pc wait`，由归档函数产生预期文本。查询样例加上正确的 CSV 回执，另有缺文件和路径错误的独立检查。
