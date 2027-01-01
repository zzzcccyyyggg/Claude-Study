# v0.1.37-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续保持离线复原定位，补齐了主机取消回滚、配对文件持久化消费和已准备 QEMU 客机的有界运行入口。真实微信、外部助手、SSH、root、systemd、虚拟机镜像和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- `internal/hostinstall.Executor` 在调用方取消后使用独立清理 context，按逆序回滚已经完成的主机步骤。默认清理上限为 30 秒，可通过 `ExecutorOptions.RollbackTimeout` 缩短，回滚失败会保留原始错误并设置 `rollbackError`。
- `gate.FilePairConsumer` 提取一次性配对文件的同目录 rename/tombstone 事务。拒绝时恢复文件，成功时删除 tombstone，进程崩溃留下 tombstone，符号链接祖先会被拒绝。该组件仍只负责文件事务，不执行 SSH 或写入 `authorized_keys`。
- `station.QEMUCommand.Run(ctx, timeout)` 启动调用方已经准备好的无网络 QEMU 客机，强制有限超时，取消或超时终止进程，并按 `reply.bin` 的 `guest`、Linux PID 1、结果大小、SHA-256 和 28 MiB 上限核验回执。它不创建 initramfs、不导入镜像、不连接 libvirt 或桌面。
- README、项目状态、状态快照、清晰说明和 TODO 统一更新到 v0.1.37，继续集中列出所有未完成实机事项。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./station ./gate ./cmd/compute-gate ./internal/hostinstall ./cmd/workspace-ctl` | 通过 |
| `go test -count=1 ./...` | 通过，含 `cmd/station` 183 秒生命周期回归 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过，含 Orca 测试、全量 Go 单测和 `go vet` |
| `python -B -X utf8 scripts/three_zones.py --all --json` | 通过，79 组、5,990 次交互、279 个会话 |
| `python -B -X utf8 scripts/package_windows.py` | 通过，源码包 SHA-256 为 `6e307e19de82d9d526b1674a8070d6552d92727451169718248f1c99914181c3`，Windows x64 包 SHA-256 为 `27c02f521e232e1eb74d86b254d318c13b338e75a9df9cd0e838d97ad253ea64` |
| `python -B -X utf8 scripts/four_process_smoke.py` | Windows 按设计跳过 POSIX Unix socket 实跑 |

## 仍不能宣称完成

本版没有把离线适配器当成真实部署。真实日志汇聚和告警、微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、真实 SSH 配对和撤权、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。QEMU 入口需要调用方预先准备 kernel、initramfs 和固件。当前 Windows 环境缺少 gcc，`go test -race` 不能作为本版证据。
