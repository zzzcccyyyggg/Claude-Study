# v0.1.40-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续保持离线复原定位，补充了跨包 `pc-agent` 流集成证据，并修正主机执行器在已取消请求下可能开始第一步操作的边界。真实微信、外部助手、SSH、root、systemd、虚拟机镜像和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- `gate.ServeLocal` 与 `pc-agent` 在临时 Unix socket 上的跨包 `stream.pc` 集成测试，覆盖握手、连接状态、取消传播和网关套接字清理。
- `pcagent.RunWithDial` 作为显式集成适配器，默认命令仍使用带部署路径、套接字权限和 Unix 对端凭据检查的 `Run`。
- `internal/hostinstall.Executor` 在执行第一步主机步骤前检查调用方 context。调用方已取消时不会调用注入 runner，也不会留下主机步骤。
- TODO、项目状态和清晰版说明补充了上述离线证据，并继续保留真实部署和跨机验证缺口。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./internal/hostinstall ./cmd/workspace-ctl` | 通过 |
| `go test -count=1 -p 1 ./...` | 通过，包含 `pcagent` 跨包 Unix socket 集成测试 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过，包含 Orca 测试、全量 Go 单测和 `go vet` |
| `git diff --check` | 通过 |

## 仍不能宣称完成

本版没有把注入式集成测试或取消保护当成真实部署。真实日志汇聚和告警、微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、真实 SSH 配对和撤权、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。`compute-station` 的 `pair` 和 `run` 仍是拒绝边界。
