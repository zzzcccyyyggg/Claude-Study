# 验证记录与复测步骤

[返回首页](../README.md) · [按请求读源码](ARCHITECTURE.md) · [逐项对照](COVERAGE.md)

## 仓库内可复测

使用 64 位系统。检查脚本要求 Go 1.26+、Python 3.10+，不需要安装 Python 包。下列命令从仓库根目录执行。脚本指定本地 Go 工具链，不会下载缺少的版本。

```sh
python scripts/check.py
python scripts/demo.py
python scripts/package_source.py
```

| 检查 | 预期 |
| --- | --- |
| [check.py](../scripts/check.py) | `gofmt -l` 没有待格式化的文件，`go test` 与 `go vet` 成功，并在临时目录构建 11 个目标，最后显示 `Checks passed.` |
| [demo.py](../scripts/demo.py) | 上传 44 字节样本，SHA-256 为 `9f9c3c4f7c20f217677d725b71b74e88acea8c9ee6677f10da42fa5b7837a657`，核对下载包内唯一文件 `demo.txt` 的每个字节 |
| [package_source.py](../scripts/package_source.py) | 在 `dist/` 中生成 `Claude-Study-source.zip` 和同名 `.sha256` 文件。按路径排序并固定时间戳。只接受源文件、文档、指定脚本和目录清单 |

Windows amd64 构建网关、站端和 VM 代理。Linux amd64 与 arm64 各构建这三个程序及 PC 代理。`pc-agent` 依赖 Linux 本地身份与文件锁。交叉编译只验证构建。只想在当前平台检查时可用 `python scripts/check.py --quick`。

打包脚本会拒绝符号链接、Windows 重解析点和未列出的文件。遇到编辑器缓存或自有文件引起的错误，可在全新克隆中打包。校验压缩包可使用 PowerShell 的 `Get-FileHash dist/Claude-Study-source.zip` 或 Linux 的 `sha256sum dist/Claude-Study-source.zip`，与旁边的摘要文件比对。

### 设置页回放

执行 `go run ./cmd/station -offline-ui`，在同一个进程中逐行粘贴下列请求。查看每次返回的 `status` 和响应内容。结束标准输入即可退出，重新启动使用全新临时状态。

```jsonl
{"method":"GET","path":"/api/state"}
{"method":"POST","path":"/api/vm/start","body":{}}
{"method":"POST","path":"/api/vm/config","body":{"memory_mb":3072}}
{"method":"POST","path":"/api/vm/restart","body":{"confirm":true}}
{"method":"GET","path":"/api/vm/tools"}
{"method":"POST","path":"/api/vm/stop","body":{}}
```

核对运行内存在重启后更新。配置保存和实际生效有不同的时点。这里使用合成资源、临时工具记录和模拟配对状态，不会启动真实虚拟机或网页服务。

### 针对某条路径重复测试

```sh
go test -count=8 -shuffle=on ./...
go test -v ./mux -run TestMux
go test -v ./cmd/station -run TestStationFileRequest
go test -v ./vmagent -run 'TestGuestFile|TestStationFile|TestModel|TestESPCN'
```

重点观察窗口耗尽后是否恢复、拒绝与取消是否释放编号、已收到 FIN 的缓冲数据能否在断连后读完、错误摘要能否阻止文件发布。用例包含主动触发的失败，测试本身应通过。

## 可选的 Windows 文档工具检查

仅在已有与[固定摘要清单](../station/tool_catalog_gen.go)完全一致的 Windows x64 工具时执行。使用本机绝对路径，下面的目录名仅为示例。工具目录需同时包含 `ffmpeg.exe`、`MediaInfo.exe`、`mutool.exe`、`duckdb.exe`、`pandoc.exe` 和 `pandoc.wasm`。工具自检还会核对工具目录的上一级下的 `packages/duckdb-2.0.1-windows-amd64.bin`。

```powershell
$env:WSCOMPUTE_DOC_TOOLS = 'D:\offline-tools\windows-amd64'
$env:WSCOMPUTE_PDF_TEST_TOOLS = $env:WSCOMPUTE_DOC_TOOLS
go test -count=1 -tags=stationtools -run 'TestWindowsDocumentTools|TestPDF' ./vmagent
```

默认检查不需要这些文件。该组工具已在原验收目录实跑，覆盖 DOCX 和 PDF 的文字、图片说明、合并、倒序与重复页、图片长边限制、超限拒绝和坏文件拒绝。单独测试不会启动四进程联调。

## 本地样本验收快照

下列统计来自本次复原版本。原始部署、原版客户端、Windows 安装包、虚拟机镜像、测试工具包和反汇编数据库不随仓库分发。独立克隆能复跑本仓库的 Go 测试与标准库演示，无法单靠仓库重放这些私有样本。

| 验收项目 | 结果 | 核对内容 |
| --- | ---: | --- |
| Go 回归 | 199 项顶层测试 | Windows amd64，另做 8 轮乱序回归。子测试不重复计数 |
| 上游协议 | 5 项 | 独立核对公开实现的协议测试 |
| 断网 Linux 客机 | 133 条命令 | 原版 pc 连接复原网关，核对代理、同步、任务及复制路径 |
| Windows 与 Linux 四进程 | 44 条命令 | 38 条正常返回，6 条预期拒绝或取消，核对权限回收、地区切换、重连和文件往返 |
| 可选工具 | 43 条命令 | 检查 14 个音视频相关输出和 6 个文档相关输出，含下载后的摘要对照 |
| 设置回放 | 40 次请求 | 13 条路径成功，兼测状态冲突、参数错误和方法拒绝 |

四进程环境的外侧和内侧使用两条虚拟串口，Linux 客机不配置网卡。站端和 VM 分开持有各自的目录。文件样本为 537,865 字节，超过初始窗口。放入后从客机核对内容，反转字节再取回，接着测试重名和空文件。7 次开流中 5 次接受、2 次拒绝，拒绝后再次操作成功。两端均观测到非控制流的窗口更新。没有把文件正文写入流量统计。

## 样本来源与判定方法

- 网关与 PC 代理参照 `5.3.30-compute55`，站端参照 Windows `1.6.7`，内置 VM 参照 `linux-v20261127.11`。
- 公开对照版本为 [Arras9005/wscompute-vm 的固定提交](https://github.com/Arras9005/wscompute-vm/tree/6a4c7a666f7a0ce7bb97506e948092b5bfd66ac0)。本地对照中，VM 两份 amd64 样本的 448 个同名入口里，446 个在消除外部相对位移后指令和可解析代码引用一致。两处差异位于程序入口与启动配置读取。这一结果只支持所比较版本之间的代码关联，无法据此判定作者身份或其他组件的来源。
- 字段、结构布局和固定版本来自样本元数据。函数级行为由调用关系、常量、回包与测试共同约束。临时目录、测试进程间适配、排队上限和故障注入属于复原工程的选择。
- 原始源码、构建环境与完整生产配置未取得。各功能以[成功条件及未覆盖范围](COVERAGE.md)为准。
