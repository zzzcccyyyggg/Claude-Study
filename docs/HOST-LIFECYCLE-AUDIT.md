# 主机运行时生命周期审计

[返回主机安装说明](HOST-INSTALL.md) · [待办清单](../TODO.md#p0-实机联调) · [项目总览](PROJECT-STATUS.md)

## 结论

当前仓库已经把隔离区的账号规划、目录布局、权限、POSIX ACL、静态升级、回退、权限修复和安全卸载还原成可复测代码。它没有把这些结果直接写入正在运行的 Linux 主机，也没有声称已经启动真实服务。

因此，H1、H2、H3 和 H4 仍然是实机待办。下面的证据区分了已实现的静态行为和必须在一次性 Linux 测试机观察的运行时行为。

## 现有实现证据

| 能力 | 代码证据 | 当前强度 |
| --- | --- | --- |
| 账号与组规划 | [`internal/hostinstall/identity.go`](../internal/hostinstall/identity.go) 的 `IdentitiesWithGates`、`AccountFiles` | 生成固定 UID/GID、锁定密码、家目录和附加组文本。不会调用 `useradd`、`groupadd` 或修改当前 `/etc/passwd` |
| 文件和目录布局 | [`internal/hostinstall/plan.go`](../internal/hostinstall/plan.go) 的 `Build` | 把工作区、通信区、文件账号、网关运行目录和固定配置投影到相对路径清单。清单拒绝历史迁移数据、未知 systemd 文件和路径冲突 |
| 静态安装 | [`internal/hostinstall/install_linux.go`](../internal/hostinstall/install_linux.go) 的 `Install` | 在 root 持有的私有父目录中创建暂存树，写入字节、属主、模式和 ACL，核验后原子改名。目标不是可启动系统 |
| 权限修复 | `RepairPermissions`、`checkSharedFDACL`、`checkPrivateACL` | 先核对完整目录、普通文件字节、链接和硬链接，再只修复已核验 inode 的属主、模式和 ACL |
| 静态升级回退 | `Upgrade` | 旧目录先完整核验，新目录在同一父目录生成，发布失败或复核失败时恢复旧目录 |
| 安全卸载 | `Remove`、`ResumeRemove` | 先核验，再把目录移入隔离名并按清单删除。新增文件、内容漂移、链接和权限漂移会留下现场。删除过程中取消或遇到文件系统错误时返回带路径的 `QuarantineError`，修复后可重新核验并继续删除 |
| systemd 片段 | `workspace.CommRoleFiles` 和 `Build` | 只生成并核对四类固定 drop-in 内容。没有调用 `systemctl daemon-reload`、`enable`、`start` 或 `stop` |
| mount、配额和网络 | `docs/HOST-INSTALL.md`、`workspace/resize.go`、`workspace/portgroup.go` | 现有代码只保存规划或合成观察。没有执行 `mount`、`umount`、磁盘配额、cgroup、iptables/nftables 或 DNS 修改 |

## 显式执行器边界

`internal/hostinstall.Executor` 是固定 `HostExecutionPlan` 与平台执行器之间的接线层。它要求调用方显式注入 `StepRunner`，在执行前再次核对目标根、步骤顺序、`MutatesHost` 和 root 标记。默认构造的 `NewExecutor` 要求 Linux、root 和显式 `allowMutation=true`。零值或关闭选项不会改变主机。

如果后续步骤在主机变更已经完成后观察到调用方取消，Executor 会使用独立的、默认 30 秒上限的清理 context 逆序执行已返回的回滚函数。这样取消不会让部分安装停留在中间状态，平台 runner 仍可以通过 `ExecutorOptions.RollbackTimeout` 缩短该上限。回滚超时或失败会保留原始错误并标记 `rollbackError`。

`StepRunner` 只接收计划中的固定步骤名，不接收 shell 字符串。平台实现应把步骤绑定到代码或受信安装清单中的参数数组，并通过返回的回滚函数恢复已经执行的变更。执行失败时，`Executor` 按逆序调用已有回滚，报告只保留固定步骤名和经过校验的只读相对条目，不把原始命令输出、绝对路径或密钥写入 JSON。当前仓库提供记录式 fake runner 和单测，尚未把它接到真实账号、挂载、systemd、配额或网络命令，因此不能把 executor 测试视为 H1/H2 实机完成。

内置 `LinuxStepRunner` 已接到 `workspace-ctl` 的显式 `--apply-target` / `--target-root ... --apply` 入口。它使用固定绝对 argv，仅覆盖目标根存在性、一级清单、`host-clean scan` 和状态读取的只读步骤。`files-list` 与 `host-clean` 的 `find` 输出会先限制为目标根内的相对路径再进入报告，非法或越界输出会中止该次执行。计划中的写入、删除、systemd、网络、挂载及配额步骤当前明确返回不支持，不能通过 shell 或任意命令参数绕过。入口继续要求 Linux、root、已存在且无符号链接的目标根，并沿用 `Executor` 的固定步骤校验和逆序回滚边界。Windows 上无法验证真实执行，相关 H1/H2/H3/H4 仍未完成。

## 明确未实现的运行时动作

### H1 主机安装与隔离

- 没有创建实际系统账号、主组或文件服务账号。
- 没有把 `/home`、文件目录或控制目录挂载到独立文件系统。
- 没有在重启后由 systemd 自动恢复两对分区。
- 没有在真实内核和真实用户之间证明甲区无法读写乙区。

### H2 服务维护、升级和删除

- `Upgrade` 只替换静态目录，不停止或重启运行中的服务。
- `Remove` 只删除静态目录，不停用 unit、删除用户、卸载文件系统或清理网络规则。重命名到隔离目录后，每个删除步骤都会检查取消信号，取消或删除失败会保留隔离目录供复核。`ResumeRemove` 只接受 `.station-remove-*` 隔离目录，会再次核对清单、字节、属主、模式和 ACL，核对成功后才继续删除。
- 磁盘不足、服务重载失败、端口冲突和旧版迁移目前只能通过合成失败注入覆盖。

### H3 网络和访问隔离

- 端口组、代理、DNS 和桌面入口由内存模型表示，未触碰真实网络命名空间或防火墙。
- 运行目录和 socket 的静态权限已有检查，真实进程的 UID、组、挂载边界仍需观察。

### H4 持续文件权限

- 静态 ACL、默认 ACL、内容漂移、符号链接、硬链接和新增文件已有 Linux 单测。
- 真实文件服务的只读挂载、重启后权限继承、撤权和其他用户访问仍未在目标主机验证。

## 可复测命令

Windows 或普通开发机先做不改主机的预览：

```sh
python scripts/host_install.py
```

一次性 Linux 测试机使用 root、私有临时目录和支持 POSIX ACL 的文件系统，执行：

```sh
python scripts/host_install.py --install-in-guest
go test -count=1 ./internal/hostinstall
go test -count=1 ./cmd/station -run '^TestHostInstall'
```

这些命令只验证独立目录，不创建当前主机账号、挂载或 systemd 服务。四份安装结果、重复安装拒绝、内容漂移拒绝、权限修复和安全卸载都应保留脱敏日志。

## H1–H4 实机验收入口

实机验收应在可重置 Linux 虚拟机或一次性物理机完成，并先保存快照。每一步都使用专用测试账号和本项目创建的前缀，完成后检查：

1. 账号、主组、附加组和家目录与 `AccountFiles` 一致，既有同名账号和组必须先拒绝安装。
2. mount table、只读/读写标志、目录属主、ACL 和默认 ACL 与安装计划一致，重启后再次核对。
3. systemd unit 的来源、drop-in、依赖、资源限制和启停结果与计划一致。重载失败时保留旧版本并恢复状态。
4. 两个工作区分别创建测试文件，互相读取、写入、遍历和通过 socket 访问都必须按预期拒绝或允许。
5. 撤销文件组件、停止服务、卸载挂载和删除用户后，只留下明确记录的审计目录。任何未知文件、挂载或 unit 都应中止删除。

## 不应伪造的边界

静态目录测试不能替代真实账号、真实挂载、真实 systemd、真实 cgroup、真实网络规则和真实重启观察。当前 Windows 环境不能把 `scripts/four_process_smoke.py` 的 POSIX 跳过结果写成现场接线通过，也不能把合成服务状态写成系统服务已运行。H1–H4 在专用 Linux 设备完成前保持未勾选。
