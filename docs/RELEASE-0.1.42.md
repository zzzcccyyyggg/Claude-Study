# v0.1.42-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续保持离线复原定位，补上 `pc` 客户端回复帧编号校验。真实微信、外部助手、SSH、root、systemd、虚拟机镜像和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- `cmd/pc` 的请求客户端现在要求回复帧 ID 与请求 ID 相同。错配、迟到或其他请求的回执不会再被解码为当前操作结果。
- 新增回归测试覆盖错配回复，保持原有错误回执和正常回复路径不变。
- 清晰版首页、状态快照、项目总览和 TODO 统一指向 v0.1.42-offline，并把该协议边界列入已完成的离线基线。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./cmd/pc` | 通过 |
| `go test -count=1 -p 1 ./...` | 通过 |
| `go vet ./...` | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过 |
| `git diff --check` | 通过 |

## 仍不能宣称完成

本版没有把协议回执校验当成真实部署。真实日志汇聚和告警、微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、真实 SSH 配对和撤权、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。`compute-station` 的 `pair` 和 `run` 仍是拒绝边界。
