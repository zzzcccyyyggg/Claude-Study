# 原始 Windows compute-station 端口

仓库现在保留了从服务器 `netns-egress-infra/compute-station` 源码得到的独立端口 `cmd/compute-station-live`。它包含原始的 `pair`、`run`、暂停控制、SSH `hello`/`station.status`、spool、文件锁、MCP 授权和 Windows 沙箱适配代码。

这个端口与默认的离线 `cmd/compute-station` 分开。它不会被现有 Windows 体验包默认启动，构建和运行需要显式指定命令：

```sh
go run ./cmd/compute-station-live --version
go build -o compute-station-live ./cmd/compute-station-live
```

`pair` 和 `run` 会执行真实 SSH、写入私钥和配置、建立常驻 worker，并可能访问远端算力站。当前仓库没有对它们自动调用，也没有把它们接入默认演示脚本。请只在专用测试主机、固定 host key、可撤销账号和可回滚目录下使用。

默认离线控制面仍是 [`COMPUTE-STATION-CLI.md`](COMPUTE-STATION-CLI.md)。它的 `pair --dry-run --pair-file` 只校验已生成材料，不发起 SSH。

## 源码覆盖与复测

本次对照取自留存的 `netns-egress-infra/compute-station`，原模块名为 `compute-station`。表中统计 Go 源文件，含测试。

| 原版目录 | 当前目录 | 核查结果 |
| --- | --- | --- |
| `cmd/compute-station` | `cmd/compute-station-live` | 19 个文件全部对应，含 12 个实现、7 个测试。13 个逐字节一致，3 个仅替换导入路径，3 个另有导入排序变化。 |
| `internal/{cedarcsv,cedarquant,cmdguard,fence,mcpauth,proto,spool}` | `internal/recoveredstation` 下同名包 | 7 个包共 16 个文件逐字节一致。 |

`cmdguard` 只解析参数并按内置规则或指定目录的 `cmd-policy.json` 判断权限。原版测试只在临时目录里创建合成策略。两个电脑端入口均未导入这个包，也没有给它接入执行器。

`cedar.go`、`jobs.go`、`main.go` 把 `compute-station/internal/` 改为 `wscompute/internal/recoveredstation/`。`cedar_test.go`、`d30_test.go` 和 `junction_windows_test.go` 还调整了导入项的顺序。比对时仅对 `import` 块做这两项转换，其他字节必须完全相同。原版和移植版 `main.go` 的 SHA-256 分别为 `fb239776f9662c41ffd55d38bc94d253a383528d6f9e1a0667d26ad43cf240a2` 和 `0c58a923832a9e303267724f0f3bff240fde1f855667821ac057f1e9bcaad9ba`。

在仓库根目录使用 Python 3.10+ 和本地 Go 工具链。将 `--source` 指向留存的原模块目录。

```sh
python -B scripts/compute_station_control_compare.py --source "/path/to/netns-egress-infra/compute-station"
```

外部源码只按字节读取。脚本关闭 Go 依赖下载，在临时目录构建仓库内的两个入口，只运行 `pause`、`resume` 和 `stop`。Windows 实测每个入口 21 次，逐步核对退出码、控制文件字节、审计追加内容和 UTC 时间格式。场景涵盖首次运行、反复操作、含额外字段的旧文件、无效 JSON、审计写入失败及重试。两次运行的实际时刻和失败诊断正文不要求相同。省略 `--source` 时输出会标明跳过外部源码核查，仍执行控制命令对照。

这些结果只覆盖上述目录和本地文件操作。没有据此验证真实配对、SSH 会话、常驻任务执行或安装包。

## 同一源码树中的网关和客户端

留存源码中 `1.4.1-cedar` 来自 `cmd/compute-station/main.go:41` 的 `stationVersion`。`compute-gate` 和 `pc` 的 `main.go` 都未声明对应的程序版本号，不能据此推断三个程序同版。传入 `--source` 时，脚本另列这些入口的 `related_main_sha256` 供版本核对，只读源码，不运行网关或客户端。

| 留存源码 | 仓库内对应关系 |
| --- | --- |
| `cmd/compute-gate` | [`cmd/compute-gate-live`](../cmd/compute-gate-live/main.go) 保留同名实现和测试。除协议包路径变化，`authenticatedMode` 增加 Ed25519 公钥格式检查，`validStationStatus` 检查用量、限额和档位，测试也相应扩充。默认 `cmd/compute-gate` 提供离线回放和配对记录处理。 |
| `cmd/pc` | 留存的 `main.go:24–63,171` 使用 `PC_SOCK`、`--station pine\|cedar\|auto` 和字符串请求编号 `"pc"`。仓库 [`cmd/pc/main.go`](../cmd/pc/main.go) 的 `socketPath`、`parseStationSelector`、`client.call` 使用 `PC_SOCKET` 或 `COMPUTE_GATE_SOCKET`、`--站 1–3` 和递增数字编号。这是另一套命令接口，仓库没有对应的 `cmd/pc-live`。 |

## 已验证

端口目录包含原始源码的非测试实现和对应测试。当前环境下以下命令通过：

```sh
go test ./cmd/compute-station-live ./internal/recoveredstation/...
```

`internal/recoveredstation` 是为了避免与仓库现有离线控制面冲突而采用的命名空间。源文件中的原始 import 已改为当前仓库模块路径，协议、spool、锁和安全边界保持原结构。
