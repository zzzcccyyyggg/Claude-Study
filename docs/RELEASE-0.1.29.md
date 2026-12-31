# v0.1.29-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版把 VM 生命周期上下文从基础控制器继续传到 `vm-agent`、三区临时站和区域变更路径。它仍是离线复原版，真实系统依赖继续保留在 TODO。

## 本版纳入

- 新增 `Power.SetRegionContext`。区域变更在运行中的 guest 上使用显式生命周期上下文，取消或失败会恢复此前的本地区域配置。
- `cmd/vm-agent` 的策略、区域变更、开关机和定时更新都使用带上下文的生命周期调用。
- `cmd/station` 的三区临时 guest 也使用带上下文的 `EnsureContext`、`StopContext` 和 `SetRegionContext`，避免控制流被取消后继续提交状态。
- 新增区域取消回归测试，保持原有无上下文 API 的兼容包装。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过，包含 13 项 Orca 测试、全量 Go 单测和 `go vet` |
| `python -B -X utf8 scripts/three_zones.py --all --json` | 通过，79 组、5,990 次交互、279 个会话 |
| `python scripts/package_windows.py` | 通过，源码包 SHA-256 为 `f84f03e59e86d1e79c47a2cec4491bd6559349f77ad88c866d9a73dad9a6ce5f`，Windows x64 包 SHA-256 为 `3a5247c9ce7e0b4a140bce02c254ed4b9499385e96543f94f2deae8b7c05634b` |
| `python scripts/four_process_smoke.py` | Windows 按设计跳过 POSIX Unix socket 实跑 |

## 仍不能宣称完成

上下文接线和回归测试没有替代真实 VM 镜像、hypervisor、桌面连接、SSH、主机服务、微信或外部助手。H/W/A/S/E/O 实机事项继续以 [`TODO.md`](../TODO.md) 为准。
