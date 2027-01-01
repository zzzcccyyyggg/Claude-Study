# v0.1.31-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续保持离线复原定位，整理了主机只读报告、网关审计和视频信息后备三个边界。真实微信、外部助手、SSH、root、systemd、虚拟机和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- 网关 `Traffic` 事件由本地 listener 分配连接内单调 `seq`，与可能重复的请求 `id` 分开。序列只在当前 listener 生命周期内有效，事件仍经过固定字段脱敏。
- `workspace-ctl` 的 `files-list` 和 `host-clean` 固定只读步骤可返回目标根内的相对路径清单。输出限制为 16 MiB、有效 UTF-8、无控制字符、无越界路径，其他步骤的原始命令输出不会进入 JSON。
- `vm-agent` 在没有 `MediaInfo.exe` 时增加受限 WebM/MKV EBML 元数据探测。它只读取 EBML 头、Segment、Info、Tracks 和首个视频轨，支持最终未知大小 Cluster，限制 64 MiB，并拒绝错误 DocType、乱序头、截断、越界、异常数值和非法尺寸。
- `TODO.md`、状态快照、项目总览、站端覆盖和视频信息说明统一到本版本，未完成事项继续区分离线接线和真实环境证据。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./gate ./internal/hostinstall ./vmagent` | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过，含 13 项 Orca 测试、全量 Go 单测和 `go vet` |
| `python -B -X utf8 scripts/three_zones.py --all --json` | 通过，79 组、5,990 次交互、279 个会话 |
| `python scripts/package_windows.py` | 通过，源码包 SHA-256 为 `369ccf8191ec96ea0d301435421afacec8c885fb905c159a63d11aa8dd59e4de`，Windows x64 包 SHA-256 为 `fda0f2c5fa1b4356ac59f3692967cefdf4f7ebc16280eb5ab44cd16746c7ea7e` |
| `python scripts/four_process_smoke.py` | Windows 按设计跳过 POSIX Unix socket 实跑 |

## 仍不能宣称完成

本版没有把离线适配器当成真实部署。真实日志汇聚和告警、微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、真实 SSH 配对和撤权、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。`go test -race` 在当前 Windows 环境缺少 gcc，无法作为本版证据。
