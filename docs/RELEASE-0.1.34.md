# v0.1.34-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续保持离线复原定位，集中整理了三区项目现状，并收紧了 VM 工具链安装在生命周期取消和调用方取消时的行为。真实微信、外部助手、SSH、root、systemd、虚拟机和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- 工具链安装把 guest 生命周期和调用方的取消上下文传递到 runner。
- guest 关闭、调用方取消或 runner 返回取消错误时，立即结束安装操作，不继续持有 guest 锁，也不写入新的成功回执。
- 取消结果统一为固定的“工具链操作已取消”回执，避免把底层实现错误泄漏给调用方。
- 新增 guest 关闭取消和调用方取消的回归测试，并把版本状态、清晰说明和 TODO 统一到 v0.1.34。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./vmagent ./station ./cmd/pc` | 通过 |
| `go test -count=1 ./...` | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过，含 Orca 测试、全量 Go 单测和 `go vet` |
| `python -B -X utf8 scripts/three_zones.py --all --json` | 通过，79 组、5,990 次交互、279 个会话 |
| `python -B -X utf8 scripts/package_windows.py` | 通过，源码包 SHA-256 为 `e8935da9e44f971b32c230fa878f904983a41e5e1353b18f966d1fdaf7e759bc`，Windows x64 包 SHA-256 为 `1e4f2c9e05d039e7ed2995e755b4ebcd87223fa4e3cd26d42f72ad4359c27226` |
| `python scripts/four_process_smoke.py` | Windows 按设计跳过 POSIX Unix socket 实跑 |

## 仍不能宣称完成

本版没有把离线适配器当成真实部署。真实日志汇聚和告警、微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、真实 SSH 配对和撤权、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。当前 Windows 环境缺少 gcc，`go test -race` 不能作为本版证据。
