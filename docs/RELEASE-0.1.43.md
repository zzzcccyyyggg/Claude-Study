# v0.1.43-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续保持离线复原定位，补上 `pc` 与 `vm-agent` 两个公共协议入口的空值和回执边界。真实微信、外部助手、SSH、root、systemd、虚拟机镜像和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- `cmd/pc` 要求回复帧 ID 与请求 ID 相同，错配、迟到或其他请求的回执会固定拒绝。
- `vmagent.GuestSession.Handle`、`LocalJobs.StationRequest`、`FolderService.Handle`、`FileArea.Copy`、`FolderService.CopyStream` 和 `FixedJobs.Handle` 在收到 nil context 时归一化到 `context.Background()`，公共 guest、站端、文件和固定任务请求不会因为调用方省略 context 而 panic。
- `FolderService` 和 `FixedJobs` 拒绝 ID=0 的普通请求，仅保留内部 `fixture.folder` 分块交换使用 ID=0，避免与 policy 和 `station.status` 控制帧混淆。
- 新增回归测试覆盖上述生命周期、公开入口空 context 和帧编号边界，保持正常回执、错误回执和 guest 生命周期路径不变。
- 清晰版首页、状态快照、项目总览和 TODO 统一指向 v0.1.43-offline，并把两个边界列入已完成的离线基线。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./cmd/pc ./vmagent ./cmd/vm-agent` | 通过 |
| `go test -count=1 -p 1 ./...` | 通过 |
| `go vet ./...` | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过 |
| `git diff --check` | 通过 |

## 仍不能宣称完成

本版没有把协议边界测试当成真实部署。真实日志汇聚和告警、微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、真实 SSH 配对和撤权、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。`compute-station` 的 `pair` 和 `run` 仍是拒绝边界。
