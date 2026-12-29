# 入件类型和文件名检查

`wxbridge.CheckInbound(now, seq, attachment)` 只读传入的字节快照。空名称代表粘贴的图片。成功时 `Reason` 为空，`Name` 是建议名称，`Kind` 区分 `image` 和 `file`，`Type` 是检测出的格式，`Ext` 是规范化的小写后缀。拒收时只返回固定原因，避免在错误中泄露原名和内容。

| 检查顺序 | 条件 | 拒收原因 |
| --- | --- | --- |
| 1 | 内容为空 | `empty` |
| 2 | 类型无法识别、压缩包目录损坏或无名文本 | `type` |
| 3 | 图片超过 10 MiB，其他文件超过 20 MiB | `too-big` |
| 4 | 无名内容不是图片 | `type` |
| 5 | 有名称但缺少有效后缀或后缀与内容不符 | `name-ext-mismatch` |

## 类型

- 按文件头识别 PNG、JPEG、GIF、WebP 和 PDF。`jpeg`、`jpe` 统一为 `jpg`。GIF 在入件检查中计入图片。文件头通过后，图片仍需单独校验及处理。
- ZIP 只查看中央目录的前 20,000 个名称，不打开条目。根目录有 `[Content_Types].xml` 时，按 `word/`、`xl/`、`ppt/` 的优先顺序判为 `docx`、`xlsx`、`pptx`。其他合法压缩包按 `zip` 处理。
- 其他内容若没有零字节，依次检查完整 UTF-8 和 GB18030。文本的 `Type` 为 `text`，允许 `txt`、`md`、`json`、`csv`、`log`。整个过程保留原始字节。类型检查不会推断 JSON 等文件的内部结构。

## 命名

无名图片使用调用方时区和序号。例如 2024 年 2 月 29 日 01 时 02 分 03 秒的第 42 张 PNG 命名为 `img-20240229-010203-42.png`。有名附件从最后一个点分出后缀。主干先按 Unicode 15.0 做 NFC 规范化，再移除 C 类字符。常见微信标记及字母、数字、括号、连字符、点、下划线以外的字符会换成下划线。连续下划线合并，首尾的点、横线和下划线去掉，主干为空则用 `file`。保留后缀并按完整字符截断，最终名称最多 120 个 UTF-8 字节。

文件名保留全角和圈号等兼容字符。规范化复用包内的组合类别和组合对表，另外保存规范分解区间及 16 个特例，韩文音节按算法分解和组合。数据来自 CPython 3.12 的 Unicode 15.0.0，运行时只需 Go 标准库。

名称只作为标签。文件来源、路径限制、同名重试、权限和投递回执由调用方分别处理。此函数不会访问路径、解压归档、执行文件或发送数据。

运行 `go test ./wxbridge -run 'TestCheckInbound|TestFileCanonicalComposition|TestInboundOffice'` 可检查编码、命名、类型和大小边界。

## 复核文件名规范化表

在仓库根目录使用 CPython 3.12 运行以下命令。两项检查都在内存中生成数据，无需网络，也不会写入源文件。

```sh
python scripts/generate_unicode.py --check
python scripts/generate_file_nfc.py --check
```

第一项核对共用的 Unicode 表。第二项遍历 Unicode 15.0.0 标量，跳过按算法处理的韩文音节，将规范分解会改变的 2,061 个字符归并成 231 个半开区间，并为规范分解与兼容分解不同的 16 个字符记录例外值。生成器按 LF 换行逐字节比对 `wxbridge/fileguard_nfc_table.go`，预期长度为 4,615 字节。去掉第二条命令的 `--check` 会重写该文件。
