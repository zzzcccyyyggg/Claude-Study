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
```

状态目录默认使用系统缓存目录下的 `compute-station`，也可以通过 `COMPUTE_STATION_STATE_DIR` 指定绝对路径。`pause`、`resume` 和 `stop` 会原子替换 `control.json`，并把固定动作和 UTC 时间追加到 `audit-human.jsonl`。路径祖先含符号链接时拒绝操作。`resume` 只清除暂停标记，保留原版 `stop` 状态。

`mcp-init` 创建权限为 0700 的 `mcp-auth` 目录。`mcp-check` 读取同一状态目录下的 `mcp-policy.json`，仅允许列出的服务器和工具，并拒绝 token、credential、secret 的导出或读取类工具。它不会读取或输出任何 token。

## 尚未接入的命令

原版的 `pair` 会生成长期 ed25519 密钥、通过固定 SSH 主机密钥登记网关并保存配置。`run` 会启动常驻工作进程、建立 SSH `compute-gate` 流、监视 `pause/resume/stop` 控制并恢复任务。当前入口对这两个命令固定拒绝，不打开 SSH、不启动 broker、不伪造配对成功。真实接线仍追踪在 [`TODO.md`](../TODO.md) 的 S1、S6、S7。

这组代码复原的是可离线验证的控制面行为。它没有替代真实电脑安装包、SSH 配对或算力站常驻进程。
