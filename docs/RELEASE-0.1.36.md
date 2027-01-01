# v0.1.36-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续保持离线复原定位，补齐了固定任务输入取消边界，并把 Station Lab 中已确认的无网络 QEMU 参数整理成受约束的命令构造器。真实微信、外部助手、SSH、root、systemd、虚拟机和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- `vm-agent` 的表格、图片、脚本和视频固定任务读取统一使用有界分块读取。每次最多读取 64 KiB，并在读前后检查 context，取消后会返回已读部分和固定取消错误，不继续扫描剩余输入。
- 新增回归测试覆盖取消发生在一次读取之后的情况，以及 `limit+1` 的文件增长检测契约。
- `station.BuildQEMUCommand` 固定 `qemu-system-x86_64`、TCG、`-display none`、`-monitor none`、`-nic none`、kernel/initramfs、串口回执和 virtio-serial 回执参数，拒绝可变可执行文件、越界资源、换行、NUL 和后端逗号注入。它只构造参数，不创建 initramfs、不启动进程，也不代表真实 VM 已完成。
- README、状态快照、项目总览、清晰说明和 TODO 统一更新到 v0.1.36，并继续集中列出所有未完成实机事项。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./station ./vmagent` | 通过 |
| `go test -count=1 ./...` | 待本版最终复核 |
| `python -I -B -X utf8 scripts/check.py --quick` | 待本版最终复核 |
| `python -B -X utf8 scripts/three_zones.py --all --json` | 待本版最终复核 |
| `python -B -X utf8 scripts/package_windows.py` | 待本版最终复核 |
| `python -B -X utf8 scripts/four_process_smoke.py` | Windows 按设计跳过 POSIX Unix socket 实跑 |

## 仍不能宣称完成

本版没有把离线适配器当成真实部署。真实日志汇聚和告警、微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、真实 SSH 配对和撤权、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。当前 Windows 环境缺少 gcc，`go test -race` 不能作为本版证据。
