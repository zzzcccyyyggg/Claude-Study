# v0.1.19-offline 版本记录

[返回首页](../README.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

这是当前三区复原工程的整理版。它把微信通信区、隔离区与助手、算力站的离线实现、证据和未完成事项放在同一个可复测基线中。

## 本版纳入

- Unix 外部助手 CLI 使用独立进程组。超时或取消会终止整组，避免 helper 进程在队列失败后继续运行。
- Windows 保留 `exec.CommandContext` 的平台取消路径。
- 微信桌面适配器可使用 `wxbridge.DesktopLease` 记录 owner、PID、启动代际和退出信息。
- 活动进程租约会拒绝第二次启动，并忽略旧进程迟到的退出通知。
- `pc vm connect` 继续明确拒绝直接调用，连接所有权由 `pc-agent` 常驻流承担。
- 主机卸载取消或失败时保留已核验隔离目录，`ResumeRemove` 会再次核验后续删。
- TODO 已按 P0、P1、P2 和区域重新整理，真实微信、外部助手、跨机配对、VM、主机服务和运营能力仍保持未完成。

## 验收结果

| 项目 | 结果 |
| --- | --- |
| 快速检查 | `scripts/check.py --quick` 通过，包含 gofmt、13 项 Orca Python 测试、Go 全量测试和 go vet |
| 三区别离联调 | 79 组、5,990 次交互、279 个会话进程全部通过 |
| Windows 四进程接线 | 当前 Windows 环境按设计跳过 POSIX Unix socket 实跑 |
| 源码包 | `dist/Claude-Study-source.zip`，SHA-256 `3f3cd0ad34134ac62efbd6375d3478fc6d2e1d14c59c94baf1f0c314b1a2da3f` |
| Windows x64 包 | `dist/Claude-Study-Windows-x64.zip`，SHA-256 `a1fc65e68867b90bf37c99437789b1563aea627d3edd35721e21bcd953a41b9f` |

## 仍然不能宣称完成

当前版本没有伪造真实微信登录、窗口控制、收发回执、外部助手持久会话、系统账号与 systemd、网络隔离、另一台电脑配对、真实内置 VM、真实工具链安装或 8 GiB 跨机往返。`DesktopLease` 只提供给真实平台适配器调用的内存边界，Unix 进程组处理只覆盖受控短进程。所有实机缺口以 [TODO.md](../TODO.md) 为准。
