# v0.1.45-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续保持离线复原定位，补上直接 `pc script`、Windows pair-file 材料校验和隔离区智能体现场观察。我们还对照到了完整的原始 Windows `compute-station` 源码，因此把真实 SSH/常驻 worker 的差异边界记录得更准确。真实微信、外部助手、SSH、root、systemd、虚拟机镜像和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- 直接 `pc script` 恢复单程序、`--bg`、`--并行 N` 和 `:::` 批次语法，复用固定任务协议、等待和取消路径，输出过滤控制字符与双向字符。
- `compute-station pair --dry-run --pair-file <绝对路径>` 核验离线 pair-file 的版本、`ws01c` 至 `ws08c` 用户、主机路由、Ed25519 公钥与指纹、一次性授权行和部署身份，只输出公开元数据。
- `workspace.InspectAgentTree` 对显式 synthetic root 做只读检查，复原 npm/native 智能体的 `ok`、`broken`、`absent`、版本、最小文件尺寸、属主回调、符号链接和 npm 升级残留判定。
- 对照到原始 Windows `compute-station` 的 `pair`、`run`、spool、锁和 SSH `station.status` 流。当前仓库仍把真实 SSH 与常驻 worker 保持在显式待办边界，没有把离线检查误报成实机接线。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./workspace ./cmd/pc ./cmd/compute-station` | 通过 |
| `go test -count=1 -p 1 ./...` | 通过 |
| `go vet ./...` | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过 |
| Windows amd64 `go test -c ./cmd/compute-station` | 通过 |
| `git diff --check` | 通过 |

## 仍不能宣称完成

本版没有把 dry-run、合成 root 观察或固定任务 CLI 当成真实部署。真实 SSH 主机密钥校验、登记和撤权、`compute-station run` 常驻流、真实微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。
