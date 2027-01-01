# v0.1.38-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续保持离线复原定位，补齐了电脑端控制入口、Station Lab guest bundle 构造和查询输入取消边界，并把控制 CLI 纳入 Windows 体验包。真实微信、外部助手、SSH、root、systemd、虚拟机镜像和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- 新增 `cmd/compute-station`，复原 `--version`、`pause`、`resume`、`stop`、`mcp-init` 和受限 `mcp-check`。控制状态使用原子 `control.json` 和固定 `audit-human.jsonl`，状态目录拒绝符号链接祖先。`pair` 和 `run` 继续固定拒绝真实 SSH 与常驻 worker，不伪造配对成功。
- `station.BuildStationLabBundle` 复现本地 `stationlab/linux.py` 的 base.cpio.gz 四字节对齐和 newc 叠加。它固定 guest 应用文件、请求清单、SHA-256 输入名和工具集合，拒绝路径穿越、重复名、文件/目录冲突、超限输入和超过 64 MiB 的 gzip 展开结果。
- `vm-agent` 的离线查询输入也使用 64 KiB 边界的有界可取消读取，保留文件增长检测。
- Windows x64 体验包现在同时包含 `station.exe` 和 `compute-station.exe`，并在包内说明控制面边界。
- README、项目状态、状态快照、清晰说明和 TODO 统一更新到 v0.1.38，继续集中列出所有未完成实机事项。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./station ./gate ./cmd/compute-gate ./cmd/compute-station ./internal/hostinstall ./cmd/workspace-ctl ./vmagent` | 通过 |
| `go test -count=1 ./...` | 通过，含 `cmd/station` 188 秒生命周期回归 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过，含 Orca 测试、全量 Go 单测和 `go vet` |
| `python -B -X utf8 scripts/three_zones.py --all --json` | 通过，79 组、5,990 次交互、279 个会话 |
| `python -B -X utf8 scripts/package_windows.py` | 通过，19 个包文件，源码包 SHA-256 为 `1666f1fe13574b7f208a2ab166f1f7c0965babadf31088a808748549d5578844`，Windows x64 包 SHA-256 为 `63f68aecc22639f49f0dd113e1ce4df86283eb272c8e5edf3230f95b10a1c353`，`compute-station.exe --version` 已从包内执行成功 |
| `python -B -X utf8 scripts/four_process_smoke.py` | Windows 按设计跳过 POSIX Unix socket 实跑 |

## 仍不能宣称完成

本版没有把离线适配器当成真实部署。真实日志汇聚和告警、微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、真实 SSH 配对和撤权、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。`compute-station` 的 `pair` 和 `run` 仍是拒绝边界，QEMU bundle 只返回内存数据，不写镜像或启动客机。当前 Windows 环境缺少 gcc，`go test -race` 不能作为本版证据。
