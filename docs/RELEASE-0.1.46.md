# v0.1.46-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版把保存的完整 Windows `compute-station` 源码接入仓库的独立 live 端口，同时继续保持默认演示和离线控制面不自动联网。真实微信、外部助手、SSH、root、systemd、虚拟机镜像和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- 新增 `cmd/compute-station-live` 和 `internal/recoveredstation`，端口保留原始 `pair`、`run`、SSH `hello`/`station.status`、spool、文件锁、Windows 沙箱、MCP 授权和任务流逻辑。
- live 端口只在显式 `go run ./cmd/compute-station-live` 或构建该命令时使用，不替换默认 `cmd/compute-station`，也不进入现有 Windows 体验包的自动启动路径。
- 默认 `compute-station pair --dry-run`、`cmd/wxbridge`、直接 `pc script` 和 `workspace.InspectAgentTree` 的离线边界继续保持。
- 新增文档记录真实端口与离线控制面的区别，避免把源码端口误报为已完成实机部署。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./cmd/compute-station-live ./internal/recoveredstation/...` | 通过 |
| `go vet ./cmd/compute-station-live ./internal/recoveredstation/...` | 通过 |
| Windows amd64 `go test -c ./cmd/compute-station-live` | 通过 |
| `go test -count=1 -p 1 ./...` | 通过 |
| `go vet ./...` | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过 |
| `git diff --check` | 通过 |

## 仍不能宣称完成

live 端口包含真实 SSH 和常驻 worker 代码，但本轮没有用它连接服务器、写入私钥或修改生产环境。真实主机配对、host key 验证、撤权、跨机流、微信登录、外部助手、主机账号/挂载/配额/systemd、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。
