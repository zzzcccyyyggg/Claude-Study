# v0.1.41-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版是离线复原版的补丁整理。它保留 v0.1.40 的三区流程、主机执行器取消保护和跨包流集成证据，并修正注入式 `pc-agent` 流入口收到空 context 时的生命周期边界。真实微信、外部助手、SSH、root、systemd、虚拟机镜像和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- `pcagent.RunWithDial` 在收到 nil context 时归一化到 `context.Background()`，不再在 `context.WithCancel` 处触发 panic。
- 新增测试确认注入式 dial 始终收到非空 context，并且原始 dial 错误可以通过 `errors.Is` 传播。
- 清晰版首页、状态快照、项目总览和 TODO 统一指向 v0.1.41-offline，并把该边界列入已完成的离线基线。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./pcagent ./gate` | 通过 |
| `go test -count=1 -p 1 ./...` | 通过 |
| `go vet ./...` | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过 |
| `git diff --check` | 通过 |

## 仍不能宣称完成

本版没有把注入式测试或取消保护当成真实部署。真实日志汇聚和告警、微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、真实 SSH 配对和撤权、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。`compute-station` 的 `pair` 和 `run` 仍是拒绝边界。
