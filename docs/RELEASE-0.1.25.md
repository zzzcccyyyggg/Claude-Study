# v0.1.25-offline 版本记录

[返回首页](../README.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

这是在 `v0.1.24-offline` 之后继续推进的离线复原版本。本版把主机执行器接线、VM 生命周期命令边界和原版 SSH 配对材料格式纳入源码，同时保留真实主机、真实 SSH、真实 VM 和跨区服务的实机缺口。

## 本版纳入

- `internal/hostinstall.Executor` 消费已有固定 `HostExecutionPlan`，要求显式注入 `StepRunner`，重复验证目标根、步骤顺序、变更标记和 root/Linux 条件，并在后续步骤失败时逆序调用回滚。默认选项拒绝主机变更，fake runner 仅验证接线与回滚，不执行系统命令。
- `station.VirshVMRunner` 提供显式注入的 Linux `virsh` 适配器，覆盖 `domstate`、`start`、`shutdown`、`destroy`、`Ensure` 和可取消的 `WaitStopped`。虚拟机名称严格限制，命令不经过 shell，也不继承调用方环境。它只接已经安装的 guest，不创建镜像、不修改 XML、不提供桌面登录。
- `pcagent` 增加 OpenSSH ed25519 配对材料边界。可以生成私钥、公钥和 SHA-256 指纹，构造原版一次性 `compute-gate --pair <pairId>` 行以及长期 `compute-gate`/slot 行，并拒绝命令注入、错误角色、错误槽位、格式异常和过期材料。材料库只在内存中生成或校验，不写 `authorized_keys`、不启动 sshd、不执行 SSH。
- TODO 继续把 fake runner、virsh 接线、配对材料格式和真实实机缺口分开记录。真实微信、真实助手、真实 SSH 配对、系统账号与 systemd、网络隔离、VM 镜像/桌面和 8 GiB 跨机往返仍未勾选。

## 验收结果

| 项目 | 结果 |
| --- | --- |
| 快速检查 | `scripts/check.py --quick` 通过，包含 gofmt、13 项 Orca 测试、全量 Go 单测和 go vet |
| 三区离线联调 | 79 组、5,990 次交互、279 个会话通过此前基线复测 |
| 主机执行器 | `internal/hostinstall` fake runner 覆盖固定步骤、显式变更开关、目标校验和逆序回滚 |
| VM runner | `station` fake executor 覆盖固定 virsh argv、状态解析、目标注入拒绝、暂停状态拒绝和取消 |
| SSH 配对材料 | `pcagent` 覆盖 OpenSSH 私钥结构、公钥/指纹、一次性/长期 authorized_keys、过期和恶意行拒绝。Windows 跳过 POSIX 私钥权限实测，Linux 只做交叉构建验证 |
| 交叉构建 | Linux amd64/arm64 的 compute-gate、pc-agent、station、vm-agent、pc，以及 Windows amd64 的 compute-gate、station、vm-agent 通过此前基线验证 |
| POSIX 四进程接线 | 当前 Windows 环境按设计跳过 Unix socket 实跑，不能当作 Linux 现场验收 |

## 仍不能宣称完成

本版没有伪造真实微信登录、窗口识别、收发回执、外部助手持久会话、系统账号与 systemd、网络隔离、另一台电脑 SSH 登录、root 登记单元、真实 VM 镜像/桌面、真实工具链下载、Windows 安装生命周期或 8 GiB 跨机往返。Executor、VirshVMRunner 和配对材料库都需要显式接线或真实主机事务，不能替代实机验收。所有实机缺口以 [TODO.md](../TODO.md) 为准。

