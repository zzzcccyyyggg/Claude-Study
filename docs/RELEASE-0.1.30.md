# v0.1.30-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版补齐了三个跨区边界和一个主机只读入口。它仍是离线复原版，真实服务和实机依赖继续保留在 TODO。

## 本版纳入

- `pc` 工具链和受控 `exec` 输出读取从约 10 MiB 的 40 分块限制调整为 32 MiB 有界窗口，与站端采集边界一致，新增超过 40 分块的回归测试。
- `wxbridge.RecoverInflightJSON` 只接受唯一的 `t` 和可选 `text` 字段，拒绝未知字段、重复字段和尾随 JSON，同时保留旧格式错误预览的兼容行为。
- `workspace-ctl` 的 `host-clean` 计划现在绑定固定只读 `find` 扫描，不删除文件、不写入主机、不经过 shell。
- VM 生命周期上下文已传到 `vm-agent`、三区临时 guest 和区域变更路径，区域取消或失败会恢复原本地配置。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./cmd/pc ./wxbridge ./internal/hostinstall ./cmd/workspace-ctl` | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过，包含 13 项 Orca 测试、全量 Go 单测和 `go vet` |
| `python -B -X utf8 scripts/three_zones.py --all --json` | 通过，79 组、5,990 次交互、279 个会话 |
| `python scripts/package_windows.py` | 通过，源码包 SHA-256 为 `d4ac3ef3597274b3fa39e080c5ebde571082fc94eded1f5d473ae02c771c2e1c`，Windows x64 包 SHA-256 为 `ffbf797decb73c30b24ddc52002900e40b086d3493f0672c87ef3f1589ef48c5` |
| `python scripts/four_process_smoke.py` | Windows 按设计跳过 POSIX Unix socket 实跑 |

## 仍不能宣称完成

这些变更属于离线协议、文件和生命周期边界，不能替代真实 SSH、root 登记、systemd、微信、外部助手、hypervisor、跨机传输和长期运营。H/W/A/S/E/O 实机事项继续以 [`TODO.md`](../TODO.md) 为准。
