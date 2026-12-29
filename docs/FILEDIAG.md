# 合成样本、文件核对与诊断让出

[通信区](ZONES.md) · [其他诊断](DIAGNOSTICS.md) · [样本](../wxbridge/samples.go) · [文件核对](../wxbridge/filediag.go) · [让出状态](../wxbridge/yield.go)

在仓库根目录执行 `go run ./cmd/station -offline-zones`，把下面五行交给同一进程。所有数据都是合成输入。程序不读写桌面、系统剪贴板或下载目录。

```jsonl
{"op":"yield","yield":{"op":"hold","owner":"lab1","running":true}}
{"op":"yield","yield":{"op":"poll","owner":"lab1"}}
{"op":"diagnose","diagnostic":{"text_samples":"T01,T08","files":{"only":"I1,F1,F4","loopback":true}}}
{"op":"diagnose","diagnostic":{"files":{"only":"F1","cases":[{"id":"F1","pasted":[false,true],"changed":true,"menu":["Copy","Save as..."],"bubble":["测试文件-F1","12.3 KB","下载中"]}]}}}
{"op":"yield","yield":{"op":"release","owner":"lab1"}}
```

前两行依次得到 `waiting`、`diag`。第三行往返一张 PNG、一个 TXT 和一个 ZIP，三个样本均能取回相同字节，`sent=3`、`received=3`、`verified=0`。第四行演示第二次粘贴成功、观察到界面变化，但没有提供收到的文件内容，结果为 `sent=1`、`received=0`。第五行释放占用，返回 `idle`。

## 样本与参数

- `text_samples` 可选 `T01` 到 `T12`。值为 `all` 时返回全部，省略时不返回文字样本。涵盖中英文、路径外观、符号、多行、缩进、易混字符、全角标点。内容只当作测试字符串。
- `files.only` 省略时选择六个文件。两个筛选器都按英文逗号拆分、忽略大小写，按目录顺序返回，过滤重复和未知编号。
- `I1`、`I2` 是 800×600 和 2400×1800 的条纹 PNG。`F1` 到 `F4` 依次为中文名文本、单页 PDF、可展开的 DOCX 和带文本条目的 ZIP。压缩条目采用固定时间。样本重新生成，文字、图形标记和编码字节均可能与其他版本不同。请将本次生成的长度和 SHA-256 作为本次核对基准。
- Go 中 `wxbridge.FileSamples(only)` 返回含独立字节切片的列表。`wxbridge.FileSampleTarget(sample, method)` 生成一种内存载荷。`wxbridge.DiagnoseFiles(q)` 的 JSON 结果只有样本元数据和诊断结论，省略样本字节、任意菜单文字和气泡原文。

## 如何读结果

`loopback:true` 会自动生成内存往返记录。不能同时传 `cases`、`before` 或 `after`。手工输入时，每个 `cases` 条目使用一个已选样本的编号。字节字段按 JSON 标准使用 Base64。

| 输入 | 判定 |
| --- | --- |
| `pasted`、`changed` | 图片只试 `clip-image/png`，文件依次试 `clip-text/uri-list` 和 `clip-gnome-copied-files`。第一个成功的尝试结束此轮。两类各有一次 `dialog_pasted` 备用机会。粘贴成功且画面有变化才计入 `sent`。 |
| `phone_checked`、`phone_problems` | 请求级模拟人工复核。只有显式核对过、已发且不在问题编号列表里的条目才计入 `verified`。问题列表可用逗号、顿号、空白分隔。 |
| `menu`、`bubble` | 提供合成识别行。只保留已知菜单词、行数、大小提示、文件名主体是否出现及匹配到的状态词。 |
| `targets` | 按顺序传入 `format`、`data`、可选 `files`。图片采用首个能读出尺寸的 `image/*` 载荷，字节相同或尺寸保持即可计入 `received`。文件接受字节相同的非 `text/*` 载荷，或者 URI 对应的同内容附件。 |
| `saved`、`downloaded` | 只有没得到复制结果时才走备用判断。`I1`、`F1` 支持另存核对。图片可按尺寸通过，下载内容必须逐字节相同。已确认缩小的复制图片不能靠下载结果改判。 |
| `before`、`after` | 可选的合成快照数组。每项包含相对键 `key`、大小 `size`、修改标记 `modified` 和可选 `data`。统计新增、大小或修改标记变化的项，忽略删除。按字节数列出前 30 类，隐藏文件名和未识别的目录名。仅大小相同无法确认下载成功。 |

文件 URI 限定为 `file:///samples/` 加编码过的单个名称，只检查前三条。实际候选字节由同一项的 `files:[{"name":"demo","data":"…"}]` 给出，绝不从 URI 读取数据。图片按 Go 标准库能读取的 PNG、JPEG、GIF 头部判断尺寸，尺寸一致无法证明图像内容相同。手工输入的载荷与识别行合计上限 30 MiB，两个快照合计最多 4096 项。站端还受单行输入长度限制。

## 让出与恢复

每条通信路线有独立的 `YieldLock`。`owner` 使用 1 到 48 位英文字母、数字、下划线或连字符，代表本次合成诊断。`hold` 申请时立即阻止桥接业务，`running` 表示这一轮观察到模拟桥仍在运行。若已停止则进入 `diag` 并返回 `code=5`。`busy` 保留申请时的判断，运行中或 `updated_at` 位于当前模拟时刻前 90 秒内且状态不是 `diag` 时为真。时间戳按 Unix 秒输入。

用 `{"op":"advance","seconds":15}` 推进会话时钟，再由同一持有者 `poll`。持续报告 `running:true` 时，经过 15 秒、20 秒、25 秒分别为 `stalled`、`final-wait`、`timeout`。最后一次解除阻塞。没有计时线程或进程信号。`status` 只查询，`release` 或 `abandon` 由原持有者解除占用。不会自动更改人工或自动模式。单独的 `diagnose` 属于只读计算，无需先占用。

## 复核范围

运行 `go test ./wxbridge -run 'Sample|FileDiag|Yield'`。合成用例检查文件结构、样本副本隔离、URI 载荷、复制与备用结果的优先顺序、快照统计、竞争占用和超时。另以部署中可独立执行的纯函数核对筛选、规格、方法、菜单、气泡、接收规则、快照及忙碌阈值。原客户端的窗口动作、真实传输质量、手机反馈、文件系统扫描和进程退出都不在这组验证范围内。
