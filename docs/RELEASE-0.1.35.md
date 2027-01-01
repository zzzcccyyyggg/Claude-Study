# v0.1.35-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续保持离线复原定位，补齐了三个边界。主机适配器增加固定只读清单检查，`pc` 受控命令保留字面 JSON 参数，VM 关机在请求后等待 guest 真正进入 `off`，旧的无 deadline 包装也有固定上限。真实微信、外部助手、SSH、root、systemd、虚拟机和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- `LinuxStepRunner` 为主机包、通信包、防火墙、端口组、开放端口文件、文件服务目录和 DNS 配置绑定固定绝对 argv，只检查受管文件或目录存在，不退回 shell。
- `pc` 的全局 `--json` 解析在命令分隔符后停止，因此 `pc exec -- echo --json` 会把 `--json` 作为字面参数传给受控命令。
- `Power` 发现生命周期适配器实现 `WaitStopped` 时，会在正常关机后继续轮询到 guest `off`，再释放本地资源或开始重启。
- `Power.Stop` 和 `ExpireIdle` 使用无 deadline 的旧入口时，为异步停止增加 90 秒上限。调用方已有 deadline 时保留调用方设置。
- 新增主机 argv、`pc` 参数和 VM 停止等待回归测试，并同步 TODO 与状态页面。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./station ./cmd/pc ./internal/hostinstall` | 通过 |
| `go test -count=1 ./...` | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过，含 Orca 测试、全量 Go 单测和 `go vet` |
| `python -B -X utf8 scripts/three_zones.py --all --json` | 通过，79 组、5,990 次交互、279 个会话 |
| `python -B -X utf8 scripts/package_windows.py` | 通过，源码包 SHA-256 为 `f5b6dc4636b0fb2e28481f3e7ff1df27d651407c5644e89ff7b8012ef0d87f3b`，Windows x64 包 SHA-256 为 `b5997ccd501f61036bfa5c8f3434f081ae9fc81166e045a4a24225c9f67aa45b` |
| `python -B -X utf8 scripts/four_process_smoke.py` | Windows 按设计跳过 POSIX Unix socket 实跑 |

## 仍不能宣称完成

本版没有把离线适配器当成真实部署。真实日志汇聚和告警、微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、真实 SSH 配对和撤权、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。当前 Windows 环境缺少 gcc，`go test -race` 不能作为本版证据。
