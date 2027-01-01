# 共享目录普通上传的断点恢复

[共享目录与断点续传](PC-TRANSFER.md) · [两套客户端联测](PC-TRANSFER-LAB.md) · [站端实现](../vmagent/folder_transfer.go#L419) · [恢复测试](../vmagent/folder_resume_test.go)

普通 `pc put` 传送超过 256 KiB 的文件时，站端可以在重新登记后返回 `have`。例如 `[[0,0],[2,2]]` 表示第 0 和第 2 块已有记录。三块文件只需补传第 1 块，随后仍要发出 `commit` 并校验整个文件。这项检查适用于共享目录的离线 `FolderService`，不涉及 `pc vm put`、项目同步或工具安装。

## 误报的原因

原先读取旧记录时漏掉了 `tool` 比较。另一个问题是 Go 直接把 JSON 数组读入 `[2]int` 时会补零或舍去多余的元素，空端点也可能保留整数的零值。复测时只改私有记录，保留已写完的第 0 块。异类 `tool` 和七种异常的 `done` 都曾让重新登记错误返回 `have=[[0,0]]`。七种写法为 `[[]]`、`[[0]]`、`[[0,0,1]]`、`[[0,0,null]]`、`[[null,0]]`、`[[0,null]]` 和 `[null]`。

| 旧记录 | 本次登记 |
| --- | --- |
| 版本、`tool`、路径、总长、整文件 SHA-256、块长匹配 | 继续检查暂存文件与完成区间。普通上传的 `tool` 为空，兼容省略和空字符串 |
| 没有 `done`、`done:null` 或 `done:[]` | 没有已完成块。当前[记录写入](../vmagent/folder_transfer.go#L397)会把零进度写成 `null` |
| `tool` 不符，或区间为空、缺端点、含多余端点或空端点 | 整份记录失效。沿用原有的私有暂存重建流程，重新传送各块 |
| 每段恰有两个整数端点 | 按[从零开始的闭区间](../station/folder.go#L121)检查顺序、重叠和越界，再按 `.part` 的实际长度扣除未存全的块 |

[提交](../vmagent/folder_transfer.go#L590)前缺块会返回 `notdone`。[替换目标](../vmagent/folder_transfer.go#L196)前仍要核对整文件摘要和原目标身份。摘要不符时旧目标和用量保持不变，站端尝试清理这次暂存。下次显式重跑会重新登记。

## 证据与判断

- 归档的电脑端 `layouts.json` 中，`station.putRecord` 的 `Tool` 和 `Path` 分别位于偏移 8 与 24。`station._ptr_Station.preparePut.asm` 第 183–206 行先比较对应字符串的长度和内容，215–237 行继续比较总长、摘要和块长。由偏移和比较顺序可以确定旧记录应核对 `Tool`。这两份静态材料独立归档，仓库可查看[恢复出的字段定义](../station/folder_gen.go#L43)。
- 原版明文 [from_ranges](../recovered/original-deployment/usr/local/bin/pc#L1750) 在[上传](../recovered/original-deployment/usr/local/bin/pc#L2023)和[下载续传](../recovered/original-deployment/usr/local/bin/pc#L2270)时只处理长度恰为二且满足 Python 整数判断的列表。它忽略形状不符的区间，并裁剪越界端点。离线站端对异常记录整份重传，属于本实现的保守处理。仅凭客户端代码无法确定原版站端对每种坏记录的处置。

## 本地复测

在仓库根目录使用 Go 1.26 或更高版本。测试使用临时目录和合成文件，不需要站点、凭据或网络。

```sh
go test -count=1 -v ./vmagent -run '^TestFolderUploadResumeParts$'
go test -count=1 -v ./vmagent -run '^TestFolderUploadResume'
go test -count=5 ./vmagent -run '^TestFolder'
```

- [TestFolderUploadResumeRecord](../vmagent/folder_resume_test.go#L15) 有 18 个子例。先写块、释放旧编号、改写临时记录，再用新服务实例和新编号登记。检查补传前拒绝提交、摘要错误时旧文件和用量保持不变、正确补传后清理暂存、再次登记返回 `same`。合成工具标记仅写入测试记录。
- [TestFolderUploadResumeSparse](../vmagent/folder_resume_test.go#L149) 使用 16 MiB 加 3 字节的文件，先写尾块和首块。重开后只补中间块，再按字节和用量核对提交结果。

## 长度检查的局限

[TestFolderUploadResumeParts](../vmagent/folder_resume_parts_test.go) 的 10 个子例都使用 8 MiB 加 3 字节的文件，重开服务前保持 `.json` 逐字节不变。下表列出[登记时按长度复核](../vmagent/folder_transfer.go#L492)的结果。除专门说明只写了首块的用例外，原记录都标记两块已完成。

| 重新登记前的 `.part` | 返回的 `have` | 后续结果 |
| --- | --- | --- |
| 完好 | `[[0,1]]` | 无需补传，提交成功 |
| 缺失、空文件、首块还差 1 字节、比总长多 1 字节 | 无已完成块 | 重传两块 |
| 刚好留下首块，或尾块还差 1 字节 | `[[0,0]]` | 补传尾块 |
| 原本只写了首块，再将文件扩到总长 | `[[0,0]]` | 不把新增长度当作已收到的尾块 |
| 截短到首块末尾再扩回原长，或替换成同长度的其他内容 | `[[0,1]]` | 第一次提交摘要不符。保留旧目标和用量，再登记后重传两块并成功提交 |

重新登记时没有逐块重算摘要。长度相同的内容变更可能让客户端跳过实际损坏的块，直到提交才会发现。两种同长变更的测试都验证了损坏内容不会替换目标。以上是合成目录内的离线观察，未验证真实工作区断电恢复或原站端二进制的异常恢复行为。
