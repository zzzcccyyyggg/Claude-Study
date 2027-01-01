# v0.1.33-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续保持离线复原定位，补齐了 VM 故障状态的快速失败边界。真实微信、外部助手、SSH、root、systemd、虚拟机和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- `VirshVMRunner.WaitStopped` 在调用前和轮询中检查取消上下文。
- guest 状态为 `paused` 或 `crashed` 时立即返回固定错误，不再等待完整超时，避免站端把故障虚拟机误判为仍在正常关机。
- 新增故障状态回归测试，并将 S2 和状态页面同步到本版。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./station ./cmd/pc ./vmagent` | 通过 |
| `go test -count=1 ./...` | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过，含 13 项 Orca 测试、全量 Go 单测和 `go vet` |
| `python -B -X utf8 scripts/three_zones.py --all --json` | 通过，79 组、5,990 次交互、279 个会话 |
| `python scripts/four_process_smoke.py` | Windows 按设计跳过 POSIX Unix socket 实跑 |

## 仍不能宣称完成

本版没有把离线适配器当成真实部署。真实日志汇聚和告警、微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、真实 SSH 配对和撤权、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。`go test -race` 在当前 Windows 环境缺少 gcc，无法作为本版证据。
