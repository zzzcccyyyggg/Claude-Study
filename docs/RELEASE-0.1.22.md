# v0.1.22-offline 版本记录

[返回首页](../README.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

这是在 v0.1.21-offline 之后整理的离线复原版本。它把算力站现场接线、主机目标根目录规划和清理验证纳入同一份可复测基线，同时继续把真实微信、真实助手、真实主机服务和跨机 VM 运行列为未完成事项。

## 本版纳入

- 四进程 POSIX 接线脚本现在检查四个子进程退出码、网关套接字清理和 relay 线程停止。Windows 由于没有 Unix domain socket，仍按设计跳过实跑并明确记录原因。
- `internal/hostinstall` 提供显式绝对 `TargetRoot`、逐级符号链接拒绝、路径拼接校验和固定命令到步骤的 `BuildExecutionPlan`。它只生成无副作用计划，不执行 root、systemd、账号、网络或挂载操作。
- `vmagent` 增加显式注入的 `ToolchainRunner`。Linux runner 只接受当前架构内嵌清单中的 HTTPS pin，固定调用 `apt-get`，下载后核对 SHA-256，并把 `tar.gz` 或 `zip` 安全解包到私有工具目录。默认 `-replay` 入口仍不注入 runner，因此不会联网或执行 apt。
- `pc vm connect`、一次性选站、`workspace-ctl --observe` 和 `DesktopSupervisor` 的边界说明与 TODO 统一更新，保留真实部署身份、跨机配对、桌面和主机生命周期缺口。

## 验收结果

| 项目 | 结果 |
| --- | --- |
| 快速检查 | `scripts/check.py --quick` 通过，包含 gofmt、Python/Go 测试和 go vet |
| 三区离线联调 | 79 组、5,990 次交互、279 个会话通过 |
| Windows 四进程接线 | 当前 Windows 环境按设计跳过 POSIX Unix socket 实跑 |
| 目标根目录计划 | `go test ./internal/hostinstall` 覆盖绝对路径、符号链接、路径穿越和固定步骤映射 |
| 交叉构建 | Linux amd64/arm64 的 compute-gate、pc-agent、station、vm-agent、pc，以及 Windows amd64 的 compute-gate、station、vm-agent 通过 |
| 源码包 | `dist/Claude-Study-source.zip`，SHA-256 `affdbde6eaaf6d794f1765bfd488aa9007bf432337fc88095947bdd4ac02fa4c` |
| Windows 体验包 | `dist/Claude-Study-Windows-x64.zip`，SHA-256 `350736ca5f7a279ac6c639c09d2d33a7c844ad94343b58e19863fac333ee2bc7` |

## 仍不能宣称完成

本版没有伪造真实微信登录、窗口控制、收发回执、外部助手持久会话、系统账号与 systemd、网络隔离、另一台电脑配对、真实内置 VM、真实工具链安装或 8 GiB 跨机往返。`workspace-ctl --offline` 和 `BuildExecutionPlan` 都是计划或只读边界，不能替代真实主机执行。四进程脚本在 Windows 不会冒充 POSIX 实跑。所有实机缺口以 [TODO.md](../TODO.md) 为准。
