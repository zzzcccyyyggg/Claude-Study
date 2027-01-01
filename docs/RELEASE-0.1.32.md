# v0.1.32-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续保持离线复原定位，补齐了用户端全局参数组合和工具链任务的 guest 生命周期边界。真实微信、外部助手、SSH、root、systemd、虚拟机和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- `pc` 会先处理全局 `--json`，再解析 `--站 N` 或 `PC_STATION`。`pc --json --站 2 tasks` 和原有参数顺序都能保持一次性站点选择，不修改持久站点状态。
- `vm-agent` 的 `toolchain.start` 在启动工具链 runner 前释放 guest 锁，并把 guest 生命周期绑定到 runner context。guest 关闭或调用方取消会中止安装，释放锁，不写入新的成功工具链回执。
- `TODO.md`、`PC-CLI.md`、工具链说明和状态页面统一记录上述边界，真实下载源、客机长期运行和跨机验证继续保持未完成。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./cmd/pc ./vmagent` | 通过 |
| `go test -count=1 ./...` | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过，含 13 项 Orca 测试、全量 Go 单测和 `go vet` |
| `python -B -X utf8 scripts/three_zones.py --all --json` | 通过，79 组、5,990 次交互、279 个会话 |
| `python scripts/package_windows.py` | 通过，源码包 SHA-256 为 `ad2af2bf8ecf39b5109a6a7b13cb464fd47433472dcce96b733fa6bf3870de21`，Windows x64 包 SHA-256 为 `119c55d9dffdf023481aa472cb3d863782ff09b4a01976ee16e47f7f6ee5be9f` |
| `python scripts/four_process_smoke.py` | Windows 按设计跳过 POSIX Unix socket 实跑 |

## 仍不能宣称完成

本版没有把离线适配器当成真实部署。真实日志汇聚和告警、微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、真实 SSH 配对和撤权、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。`go test -race` 在当前 Windows 环境缺少 gcc，无法作为本版证据。
