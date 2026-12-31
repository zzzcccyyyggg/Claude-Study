# v0.1.21-offline 版本记录

[返回首页](../README.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

这是三区复原工程的整理版。微信通信区、隔离区与助手、算力站的离线实现、证据和未完成事项统一到同一基线，当前源码以可复测边界为准，真实环境依赖单独列在 TODO 中。

## 本版纳入

- `pc vm connect` 恢复原版的受控入口。它只接受已安装的 gate 路由，使用固定 `/usr/local/bin/pc-agent --socket <path>`、普通账号和净化环境启动后台代理，在 Linux 上创建独立会话，并最多等待 70 秒确认 `stream_connected`。
- `pc-agent` 的 gate 路由收紧到 `/run/compute/gate.sock`、`gate-2.sock`、`gate-3.sock` 和 `ws01` 至 `ws08` 的安装命名空间。套接字仍经过权限、属主属组、单链接和 peer UID 检查。
- `pc --站 N` 和 `PC_STATION=N pc ...` 恢复为一次性站点选择，且不改变持久状态。用户端退出码恢复为成功 `0`、用法错误 `2`、离线 `3` 和其他失败 `1`。
- `workspace-ctl --observe ABSOLUTE_ROOT` 只读采集显式根目录的主机准备字段，逐级拒绝符号链接，不读取当前电脑默认根目录，不执行命令或服务管理。
- `wxbridge.DesktopSupervisor` 把 OS 单实例锁、桌面租约和 watcher 代际保护组合为可调用的适配器边界。
- TODO 和状态页区分了离线代码边界与真实微信、真实助手、真实主机、跨机配对、VM 和运营验收缺口。

## 验收结果

| 项目 | 结果 |
| --- | --- |
| 快速检查 | 以本版本最终提交后的 `python -I -B -X utf8 scripts/check.py --quick` 结果为准 |
| 三区离线联调 | 以本版本最终提交后的 `python -B -X utf8 scripts/three_zones.py --all --json` 结果为准 |
| Windows 四进程接线 | 当前 Windows 环境按设计跳过 POSIX Unix socket 实跑 |
| 源码包 | [`dist/Claude-Study-source.zip`](../dist/Claude-Study-source.zip)，摘要见同目录的 `.sha256` 文件 |
| Windows x64 包 | [`dist/Claude-Study-Windows-x64.zip`](../dist/Claude-Study-Windows-x64.zip)，摘要见同目录的 `.sha256` 文件 |

## 仍不能宣称完成

本版没有伪造真实微信登录、窗口控制、收发回执、外部助手持久会话、系统账号与 systemd、网络隔离、另一台电脑配对、真实内置 VM、真实工具链安装或 8 GiB 跨机往返。`pc vm connect` 的启动器和状态轮询已完成离线实现，但真实部署身份、配对令牌、跨机流和撤权回收仍需实机证明。`DesktopProcessLock`、`DesktopLease`、`DesktopSupervisor`、`workspace-ctl --offline` 和 `workspace-ctl --observe` 只证明适配边界或只读计划。所有实机缺口以 [TODO.md](../TODO.md) 为准。
