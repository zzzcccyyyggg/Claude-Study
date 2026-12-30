# 微信通信区内存诊断

[诊断入口](DIAGNOSTICS.md) · [实现](../wxbridge/memory.go) · [测试](../wxbridge/memory_test.go)

`diagnose` 接收一组**合成的内存观测**，返回各组件的 PSS、控制组用量、可选峰值和建议上限。只查输入里的字节与字典，不枚举本机进程，不打开输入中的路径，不启动采样线程，也不调整内存限额。请勿粘贴真实进程参数。

## 试一次

在仓库根目录运行 `go run ./cmd/station -offline-zones`，输入下面一行。

```jsonl
{"op":"diagnose","diagnostic":{"memory":{"uid":1000,"raw":{"processes":[{"pid":"12","uid":1000,"cmdline":"Y2hyb21lAA==","rollup":"Pss: 2048 kB"},{"pid":"13","uid":1001,"cmdline":"Y2hyb21lAA==","rollup":"Pss: 4096 kB"}],"current":{"path":"0::/demo.slice/child","directories":{"/demo.slice":{"current":"1572864000","max":"max","stat":"anon 1073741824\nfile 2097152"}}},"samples":[]}}}}
```

预期返回 `action=diagnostic`。第二个进程属于其他用户，Chrome 计入 2 MiB。控制组读到当前用量 1500 MiB、匿名内存 1024 MiB、文件缓存 2 MiB。建议上限是 1536 MiB。返回的 `memory.lines` 保留原诊断的显示格式。

```text
按组件（MB）：微信 0，OCR 和本程序 0，Orca 0，Chrome 2，桌面 0，其他 0
demo.slice 现在 1500 MB（程序 1024、缓存 2），上限 不限 MB
这一轮里的峰值：占用 1500 MB、其中程序 1024 MB
建议内存上限 1536 MB（程序峰值 + 400 MB 余量，按 256 取整）
```

## 输入

同一次请求选一种格式，`uid` 始终在 `memory` 下。

- 原有简化格式仍接受 `processes`、`current` 和 `samples`。其中 `cmdline` 是普通字符串，控制组的三个文件内容直接写在观测里。返回原有五个字段。
- `raw` 格式在原有结果之外提供 `lines`。它支持进程条目、原始参数字节、独立读取失败和多个候选控制组目录。返回结果不包含 PID、进程参数或内存文件原文。

| `raw` 字段 | 含义 |
| --- | --- |
| `processes` | 最多 8192 个模拟条目。每项包含字符串 `pid`、整数 `uid`、Base64 编码的 `cmdline` 字节和 `rollup` 文本 |
| `list_error` | 设为 `true` 表示连进程清单也无法读取，整次诊断失败 |
| `current` | 当前控制组观测，含成员关系文本 `path` 和目录字典 `directories` |
| `samples` | 最多 4096 次早先的周期观测。省略时不计算峰值，空数组表示只计算最后一次采样 |
| `final` | 启用采样后可指定独立的末次观测。省略时复用 `current` |

### 进程与 PSS

只处理数字 PID。同一清单不能重复提供数字 PID。其他用户、无法读取所有者或命令行、命令行为空的条目均跳过。用 `stat_error`、`cmdline_error`、`rollup_error` 模拟三个读取环节的失败。最后一种对合计贡献为零。

命令行中的零字节会转为空格。按 UTF-8 识别文本，非法字节以替换字符处理。按上面显示行的组件顺序取首个匹配，未匹配的归入其他。只采用首行以 `Pss:` 开头的记录，缺失按零处理。先按组件累计 KiB，再分别除以 1024 向下取整。

### 控制组与峰值

- 从 `path` 第一个 `::` 后取成员路径。首级目录以 `.slice` 结尾时只查该级，例如 `/demo.slice/child` 查 `/demo.slice`。其他路径查完整目录键。读不到成员关系或缺少分隔符时，`cgroupMB` 为空对象。
- 每个目录独立提供 `current`、`max`、`stat` 三段文本。缺少某项模拟该文件不可读，对应结果字段省略。无限上限 `max` 保留为 JSON 的 `null`。统计文本只提取 `anon` 和 `file`，同名项取最后一个数值。各数值由字节换算为 MiB 后向下取整。
- `peakCurrentMB`、`peakAnonMB` 只汇总周期观测和末次观测。周期里格式错误的整次观测跳过。当前观测或末次观测出现错误数值时，整次诊断失败。
- `suggestMaxMB` 取当前匿名内存与峰值中较大者。两者都为零或缺失时，改用各组件已换算的 PSS 合计。加 400 MiB 后向上取整到 256 MiB 的倍数。显示用原版的 MB 标记。

## 验证范围

运行 `go test -count=1 -run '^(TestBridgeMemory|TestDiagnosticMemory|TestZoneDiagnostics)' ./wxbridge ./cmd/station`。

独立离线验收用内存字典和固定时钟运行留存的进程筛选、控制组读取、采样与诊断函数，经过 Go 的 `diagnose` 事件核对返回值、显示行及不写历史的约束。原版保存时间未纳入比较。204 组中，171 份报告完全一致，29 组双方都拒绝。另 4 组因复原实现保留数值限制而单列。PSS 只接受非负 48 位值，控制组字节数只接受非负 63 位值。旧格式另有 146 组内存样本通过复验。本组没有验证宿主系统权限、真实进程消失的时序或采样线程调度。
