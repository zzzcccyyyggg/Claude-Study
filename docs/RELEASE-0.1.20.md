# v0.1.20-offline 版本记录

[返回首页](../README.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

这是当前三区复原工程的清晰整理版。微信通信区、隔离区与助手、算力站的离线实现、证据和未完成事项已统一到同一基线，新增功能都保留了明确的真实环境边界。

## 本版纳入

- 提供独立的 `cmd/workspace-ctl --offline` 入口。它只解析管理命令并输出 JSON 计划，标记 `execution: not-executed`、`requiresRoot: true`、`hostEffects: none` 和主机状态依赖，不读取主机、不调用 systemd，也不改变账号、网络、挂载或文件状态。
- `wxbridge` 提供真实平台可调用的 `DesktopProcessLock`。Unix 使用 `flock`，Windows 使用 `LockFileEx`，锁由打开句柄持有。路径祖先会拒绝 symlink、非目录和不安全的组或其他用户可写目录。
- 受控 Orca CLI 补上原版 `/停` 的固定 ESC 中断。站端会校验当前工作区、助手和终端句柄，只有收到 `send.accepted` 才继续等待原任务，不把按键已接收误报为空闲。
- 保留 Unix 外部助手进程组取消、桌面进程租约、`pc-agent` 连接身份守卫、站端状态回执校验、微信旧代际回调拒绝和主机卸载取消后的复核续删。
- TODO 重新标出已验证的离线适配边界与仍需真实微信、主机、外部助手、另一台电脑和 VM 验收的事项。

## 验收结果

| 项目 | 结果 |
| --- | --- |
| 快速检查 | `scripts/check.py --quick` 通过，包含 gofmt、13 项 Orca Python 测试、Go 全量测试和 go vet |
| Go 全量测试 | 所有 Go 包通过，包含 `cmd/workspace-ctl`、`orca`、`cmd/station`、`wxbridge` |
| 三区离线联调 | 79 组、5,990 次交互、279 个会话进程全部通过 |
| Windows 四进程接线 | 当前 Windows 环境按设计跳过 POSIX Unix socket 实跑 |
| 源码包 | [`dist/Claude-Study-source.zip`](../dist/Claude-Study-source.zip)，摘要见同目录的 `Claude-Study-source.zip.sha256` |
| Windows x64 包 | [`dist/Claude-Study-Windows-x64.zip`](../dist/Claude-Study-Windows-x64.zip)，摘要见同目录的 `Claude-Study-Windows-x64.zip.sha256` |

## 仍然不能宣称完成

当前版本没有伪造真实微信登录、窗口控制、收发回执、外部助手持久会话、系统账号与 systemd、网络隔离、另一台电脑配对、真实内置 VM、真实工具链安装或 8 GiB 跨机往返。`DesktopProcessLock` 和 `DesktopLease` 只提供给真实平台适配器调用的进程边界，`workspace-ctl --offline` 只提供计划检查，Unix 进程组处理只覆盖受控短进程。所有实机缺口以 [TODO.md](../TODO.md) 为准。
