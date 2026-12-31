# v0.1.24-offline 版本记录

[返回首页](../README.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

这是在 `v0.1.23-offline` 之后整理的清晰版。它把 X11 桌面低层动作、`tar.xz` 工具链归档和 `pc-agent` 本地部署身份预检纳入同一份离线复原基线，同时继续把真实微信、真实助手、真实主机服务和跨机 VM 运行列为未完成事项。

## 本版纳入

- `wxbridge` 的可注入 X11 适配器新增 `Move`、`Click`、`Key` 和 `MousePosition`。坐标、按键、按钮和输出均有边界校验，只使用固定的 `xdotool`/`xwininfo`/`xclip` 白名单和参数数组，不经过 shell。低层动作不会自动激活微信、判断焦点、登录、发送消息或确认送达。
- `vmagent` 的显式 `LinuxToolchainRunner` 支持 `tar.gz`、`zip` 和 `tar.xz`。`tar.xz` 在 Linux 客机中调用固定的 `/usr/bin/xz -dc -- <archive>`，把 stdout 流交给 Go tar reader。归档成员拒绝绝对路径、路径穿越、链接和不受支持的类型，并限制单文件和总展开大小。下载校验、私有 guest root、staging 原子替换和失败回滚仍然保留。
- `pc-agent --identity-file` 增加可选的本地部署身份预检。它校验绝对路径、普通文件、Linux `0600` 权限、重复或未知 JSON 键、精确 gate 路由、`pairId`、公钥指纹、token SHA-256 摘要和过期时间。`--keep` 模式只允许清单绑定的 socket，文件替换竞态会被拒绝。
- 身份清单只是一层本地边界。它不实现原版的一次性 SSH ed25519 key、`authorized_keys` 强制命令、远端公钥登记、跨机流、换机或撤权。
- TODO 现在把 X11 低层动作、三种工具链归档、本地身份预检与真实环境缺口分开记录。所有真实微信、真实外部助手、系统账号与 systemd、网络隔离、另一台电脑配对、VM 桌面和 8 GiB 跨机往返仍保持未勾选。

## 验收结果

| 项目 | 结果 |
| --- | --- |
| 快速检查 | `scripts/check.py --quick` 通过，包含 gofmt、13 项 Orca 测试、全量 Go 单测和 go vet |
| 三区离线联调 | 79 组、5,990 次交互、279 个会话通过 |
| X11 边界 | `wxbridge` 注入式命令测试通过，恶意参数、调用顺序和鼠标输出解析均有覆盖 |
| 工具链边界 | `vmagent` 归档路径、成员类型、展开大小、原子替换和失败回滚测试通过。当前 Windows 环境只做代码和交叉构建验证，未下载真实工具包 |
| 身份边界 | `pcagent` 本地清单加载、权限、重复键、路由、过期、摘要和竞态测试通过。Windows 不模拟 POSIX 权限，Linux 编译路径已交叉验证 |
| 交叉构建 | Linux amd64/arm64 的 compute-gate、pc-agent、station、vm-agent、pc，以及 Windows amd64 的 compute-gate、station、vm-agent 通过 |
| POSIX 四进程接线 | 当前 Windows 环境按设计跳过 Unix socket 实跑，不能当作 Linux 现场验收 |

## 仍不能宣称完成

本版没有伪造真实微信登录、窗口识别、收发回执、外部助手持久会话、系统账号与 systemd、网络隔离、另一台电脑 SSH 配对、真实内置 VM、真实工具链下载、Windows 安装生命周期或 8 GiB 跨机往返。`workspace-ctl --offline`、`--plan-target`、`--target-root --plan` 和身份清单都只是计划、只读摘要或本地预检，不能替代真实主机和跨机链路。四进程脚本在 Windows 不会冒充 POSIX 实跑。所有实机缺口以 [TODO.md](../TODO.md) 为准。

