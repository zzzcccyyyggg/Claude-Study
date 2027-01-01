# 当前状态快照

当前公开版本是 **v0.1.50-offline**，主分支为 `main`。本页用于快速判断仓库现在能做什么，详细验收条件和未完成事项以 [`TODO.md`](../TODO.md) 为准。

## 项目边界

```text
微信通信区  ⇄  隔离区与助手队列  ⇄  算力站
```

这是基于留存部署、开源对照和反汇证据整理出的独立重写版。原始部署、凭据、真实微信账号、外部助手服务和生产主机不在公开仓库中。

## 三层状态

### 1. 已可复测的离线能力

- 微信消息、群聊、附件归属、分段、重试、领取、确认和恢复的合成联调
- 隔离区工作区、权限、队列、助手回执、文件历史、断网目录安装、升级回退和安全卸载
- `compute-gate`、`station`、`pc-agent`、`vm-agent` 的协议、权限边界、任务生命周期、分块传输和回执校验
- Linux `pc` 的站点选择、作业、固定任务、受控 `exec`、项目同步、文件夹管理、`put/get`、端口、工具链、任务清单和 VM 控制入口
- 文件和项目的路径、大小、类型、摘要、权限、取消、重试和恢复检查
- Windows x64 体验包、源码包、Linux 交叉构建和断网 Linux 独立目录验收
- 无 MediaInfo 的 MP4/MOV/WebM/MKV 视频元数据后备、固定只读扫描的相对路径回执和连接内审计序列

### 2. 已有代码接线，但仍是显式离线适配

- `internal/hostinstall.Executor` 只能通过显式注入的 `StepRunner` 运行固定主机步骤，并提供逆序回滚。`workspace.ObserveHostStatus` 读取显式根目录时会复核打开文件的 inode，拒绝符号链接竞态。默认不执行系统命令。
- `station.VirshVMRunner` 只能通过显式注入的命令执行器调用固定 `virsh` 参数，`station.Power` 只有在显式设置 `VMLifecycle` 后才会调用它。`QEMUCommand.Run` 只能运行调用方已准备的无网络 guest，并强制超时和回执校验。默认面板不会启动或修改虚拟机。
- `compute-gate --pair` 可以在显式离线入口处理一次性配对记录，使用原子消费标记并拒绝重复、并发复用和符号链接父目录。`pcagent` 可以生成和校验原版一次性、长期 `authorized_keys` 材料以及 OpenSSH ed25519 指纹，并用 `BuildPairingBundle` 绑定本地部署身份。它不会写 `authorized_keys`，也不会启动 sshd 或执行 SSH。
- `pc-agent --identity-file` 只做本地部署身份预检。`pc vm connect` 只做受控启动和 `stream_connected` 轮询。
- X11、桌面租约、OS 单实例锁、外部助手进程组取消、Orca `/停`、`VMUI.HandleContext`、`compute-station` 离线控制面、`vm-agent` 读取取消和三区临时 guest 的生命周期传递都是可注入边界，不代表真实桌面、真实助手或真实 VM 已经接入。

### 3. 尚未完成实机证明的能力

- 真实微信登录、窗口识别、实际收发、送达回执和长期桌面运行
- 真实外部助手会话、工具执行、断线重连和多联系人并发
- 真实系统账号、挂载、配额、systemd、网络隔离、文件服务和主机级删除
- 另一台电脑的安装、SSH 一次性配对、root 登记、长期重连、撤权和升级
- 真实 VM 镜像导入、桌面、完整启停、更新回退和工具链安装
- 真实 8 GiB 跨机往返、中断恢复、日志告警、密钥轮换、备份恢复和长期指标

## 验收基线

| 检查 | 当前结果 |
| --- | --- |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过的离线基线 |
| `python -B -X utf8 scripts/three_zones.py --all --json` | 79 组、5,990 次交互、279 个会话 |
| 断网 Linux 独立目录安装 | 已有私有验收报告，包含安装、核验、升级回退、权限探测和安全卸载 |
| `python scripts/four_process_smoke.py` | Windows 按设计跳过 Unix socket 实跑，POSIX 现场仍待验收 |
| Windows 体验包 | 已生成，未签名，只适合离线测试 |

## 推荐工作顺序

1. 在一次性 Linux 测试主机完成 H1 和 S6，验证真实主机执行、账号、服务、套接字和 `pc-agent`。
2. 并行完成 W1 和 A1，接入真实微信桌面与外部助手。
3. 在另一台测试电脑完成 S1，再执行 E1 三区端到端验收。
4. 继续完成 S2、S3、S4、S5、S7、H2、H3、H4、W2、W3、E2、E3、E4 和 O1。

## 交付判断

只有 [`TODO.md`](../TODO.md) 中 P0 的 H1、W1、A1、S1、E1 都有专用测试环境的实测证据，才可以把版本名称从 `offline` 改成实机联调版。当前版本仍应按离线复原版使用。
