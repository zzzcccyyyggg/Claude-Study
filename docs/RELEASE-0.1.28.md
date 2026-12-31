# v0.1.28-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续补齐可在离线环境验证的安全和生命周期接线。它仍是离线复原版，真实 SSH、主机服务、微信、助手和虚拟机仍需专用环境验收。

## 本版纳入

- `Power.ExpireIdleContext` 将自动空闲关机接入显式 `VMLifecycle` 和取消上下文。`vm-agent` 的定时更新循环会传递服务上下文，取消时不会提交本地关机状态。
- `ObserveHostStatus` 的文件和 systemd unit 读取改为 `Lstat + Open + SameFile`，防止路径校验后被替换为符号链接而越界读取。
- `compute-gate --pair-record` 拒绝清理不一致的路径和符号链接祖先，避免配对记录被父目录重定向。
- 新增对应回归测试，并继续保持默认入口无主机副作用。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过，包含 13 项 Orca 测试、全量 Go 单测和 `go vet` |
| `python -B -X utf8 scripts/three_zones.py --all --json` | 通过，79 组、5,990 次交互、279 个会话 |
| `python scripts/package_windows.py` | 通过，源码包 SHA-256 为 `356976a81ff52eebee10358c0df76d23daebcb0d08cf92d49f869ca763144398`，Windows x64 包 SHA-256 为 `0f2ac8b51bc8af1b509827b19c83bc2a35d0660f7622744572c6270b9c97cf76` |
| `python scripts/four_process_smoke.py` | Windows 按设计跳过 POSIX Unix socket 实跑 |

## 仍不能宣称完成

这些新增内容属于离线适配器和输入边界。它们没有替代真实 SSH 强制命令、root 登记、systemd、跨机撤权、真实 hypervisor、微信桌面或外部助手。H/W/A/S/E/O 实机事项继续以 [`TODO.md`](../TODO.md) 为准。
