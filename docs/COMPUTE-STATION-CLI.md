# `compute-station` 电脑端控制入口

仓库现在提供 `go run ./cmd/compute-station`，对照开源电脑端的子命令表保留本地控制和 MCP 授权边界。

## 已复原的本地命令

```text
compute-station --version
compute-station pause
compute-station resume
compute-station stop
compute-station mcp-init
compute-station mcp-check <server> <tool>
compute-station pair --dry-run --pair-file <absolute-pair-file>
```

状态目录默认使用系统缓存目录下的 `compute-station`。离线入口要求 `COMPUTE_STATION_STATE_DIR` 为规范的绝对路径，并检查状态目录及其祖先中的符号链接。原版会先对指定路径调用 `filepath.Abs`。Windows 上两个入口都能替换已有控制文件，离线入口还会同步临时文件并请求 `MOVEFILE_WRITE_THROUGH`。复测请使用下方的临时目录脚本，避免影响正在运行的工作站。

### 本地控制和审计

原版 `cmd/compute-station/main.go` 中的 `loadControl`、`controlAction` 和 `humanAudit` 定义了以下行为。文件不存在时两个标记均为 `false`。

| 命令 | `paused` | `stopped` |
| --- | --- | --- |
| `pause` | 设为 `true` | 保留 |
| `resume` | 设为 `false` | 保留 |
| `stop` | 保留 | 设为 `true` |

例如，依次执行 `pause`、`stop`、`resume` 后，`control.json` 最终只有一行 `{"paused":false,"stopped":true}`，末尾为 LF。重复执行同一动作时，标记不变，每次仍会替换状态文件并追加一行审计。成功退出码为 0，无控制台输出。下面是 `audit-human.jsonl` 的示例，时间精确到 UTC 秒，同一秒可以有多条记录。

```jsonl
{"action":"pause","at":"2026-01-01T00:00:00Z"}
{"action":"stop","at":"2026-01-01T00:00:00Z"}
{"action":"resume","at":"2026-01-01T00:00:01Z"}
```

读取 `control.json` 时使用 Go 的 `json.Unmarshal`。额外字段被忽略，下一次保存只写两个布尔字段。空文件、多段 JSON 或布尔字段类型错误会在写入前失败，原文件保持不变，也不会追加审计。离线入口用固定的 `invalid control state` 提示替代底层解析错误。审计在状态替换后写入，审计失败会返回退出码 1，已经写入的控制动作仍然生效。修复审计目录后可以重试。

在仓库根目录运行 `python -B scripts/compute_station_control_compare.py` 即可用两套入口复测。脚本只传入三个本地动作，为每个场景单独设置临时状态目录。原版源码覆盖范围和带源码的复测命令见[电脑端源码核查](COMPUTE-STATION-LIVE.md#源码覆盖与复测)。

### 授权和离线配对材料

`mcp-init` 创建权限为 0700 的 `mcp-auth` 目录。`mcp-check` 读取同一状态目录下的 `mcp-policy.json`，仅允许列出的服务器和工具，并拒绝 token、credential、secret 的导出或读取类工具。它不会读取或输出任何 token。

`pair --dry-run --pair-file` 只读取已经生成的离线 pair-file，核对 `ws01c` 至 `ws08c` 用户、主机和端口、安装命名空间内的 `gate.sock`、pairId、Ed25519 公钥与指纹、一次性 `authorized_keys` 行和部署身份。若 pair-file 带有 `hostKey` 与 `hostFingerprint`，还会核对规范的 Ed25519 主机公钥及其指纹。它只输出公开元数据，不创建状态目录、不写入私钥、不消费登记记录，也不连接 SSH。相对路径、符号链接祖先、未知字段和篡改后的材料都会拒绝。

## 尚未接入的命令

原版的 `pair` 会生成长期 ed25519 密钥、通过固定 SSH 主机密钥登记网关并保存配置。`run` 会启动常驻工作进程、建立 SSH `compute-gate` 流、监视 `pause/resume/stop` 控制并恢复任务。当前入口只有 `pair --dry-run` 的材料校验，普通 `pair` 和 `run` 仍固定拒绝，不打开 SSH、不启动 broker、不伪造配对成功。真实接线仍追踪在 [`TODO.md`](../TODO.md) 的 S1、S6、S7。

这组代码复原的是可离线验证的控制面行为。它没有替代真实电脑安装包、SSH 配对或算力站常驻进程。
