# 算力站的虚拟机与固定任务怎样共享内存

[首页](../README.md) · [任务快照](STATION-JOB-SNAPSHOT.md) · [切站与撤权](PC-JOB-REGRANT.md) · [第 99 组冷启动](ASSISTANT-LOST-JOBS.md)

## 第 98 组

在仓库根目录运行下面的命令，需要 Python 3.10+ 和 Go 1.26+。

```powershell
python -I -B -X utf8 scripts/assistant_vm_capacity.py
```

两条模拟私聊交给不同助手。第一条让二号站查询客机工具清单，第二条在同一台电脑运行自检。二号站的总内存设为 1536 MB，最多开 3 项任务。客机占用 1024 MB，QEMU 另预留 512 MB。此时 `pc --站 2 status --json` 报告 `queue=1`，`workload.running` 为空，`max_jobs` 仍是 3。另一会话能看到机器的排队数，不能用该编号领取或取消。

| 操作 | 核对结果 |
| --- | --- |
| 机主关机 | 关机后按原任务号完成自检，等待过程没有第二次 `run` |
| 保持开机，内存上限先调到 2045 MB 再调到 2046 MB | 剩余 509 MB 时继续排队，510 MB 时开始执行 |
| 上限调低到 1024 MB | 无法容纳原有预留，先关机再运行自检 |
| 原私聊取消 | 收到取消响应后仍可领取取消结果，只完成一次交付 |
| 管理员保留 `task`、移除 `native` | 不需要再从失去权限的客户端请求关机。原任务完成，恢复权限后客机仍关闭 |
| 管理员同时移除任务和客机权限 | 原任务取消，恢复权限不会重启任务 |

共 6 个独立会话、247 次交互。测试还检查默认站保持一号、前台请求未偷偷排队、提前等待保留原编号，以及回执只交给原会话。脚本见 [assistant_vm_capacity.py](../scripts/assistant_vm_capacity.py)。

## 判断方法

Windows 样本对两边分别执行整数除法。设 `n` 是机主设置经主机上限修正后的并发数，`r` 是已预留内存。`r > 0` 且 `(内存上限 - r) / n < 512 / n` 时，允许启动的新任务数为零。其余时候，运行总数受 `n` 约束。三路并发时，`509 / 3 = 169`，`510 / 3 = 170`，`512 / 3 = 170`。这解释了第二行相差 1 MB 的结果。

调小限额会阻止新任务启动，已经运行的任务可以完成。移除对应权限则会取消已接收的任务。客机冷启动申请预留时，正在运行或仍在取消的固定任务均占用槽位。重复开机和区域刷新沿用原分配。启动失败撤回本次预留，未确认关闭时保留原分配。真实可用内存、CPU 限流与系统级作业对象仍需现场验证。

## 样本依据

以下位置来自已有 Windows amd64 `compute-station` 的 IDA 文本和指令记录，属于静态对照。原始二进制和反汇编文本留在私有证据目录。

| 函数与位置 | 可支持的判断 |
| --- | --- |
| `taskQueue.maxJobs` 第 49–58 行，`0x14051bae4–0x14051bb3d` | 读取预留量，两次有符号整数除法，返回零或设置上限 |
| `taskQueue.schedule` 第 42–69、90–110 行，`taskQueue.work` 的 `0x14051c674–0x14051c68d` | 先看全局槽位，再看批内并发。完成后减少计数并重新调度 |
| `vmController.prepareBoot` 第 203–215 行，`reserveMemory` 第 32–45、87–103 行 | 申请值加 512 MB，检查运行数和内存上限，避免重复预留 |
| `Station.stopDisabledJobs` 的 `0x14054b310–0x14054b32f`，`vmController.policyFrom` 第 171–175、196–205、246–255 行 | 超额和授权变化可触发停止。更新权限本身不代表开机请求 |
| `vmController.apply` 第 279–286、355–358、379–387 行，`releaseMemory` 第 16–33 行 | 失去权限时停止，释放预留后重新调度。没有开机指令时保持关闭 |
| `vmController.retire` 的 `0x14057e760`，`reapAfterStop` 的 `0x14057e8cd` | 立即结束和延迟回收分别释放。物理回收时刻未做实机对照 |

## 实现与边界

- [资源计算](../station/station.go)和[电源生命周期](../station/power.go)共用同一套数值规则。[固定队列](../vmagent/fixed_resources.go)在同一把锁下处理预留、任务准入和热更新。任务权限与内存分别判断。
- [三区站端](../cmd/station/zones_vm_guest.go)按本机演示的 4096 MB 主机、最大 2048 MB 站端额度运行，所有允许启动的设置均对应 1024 MB 的默认客机。演示使用内存中的受控客机，不启动真实 QEMU。离线控制台一次处理一条输入，前台会占住唯一的关机入口。因此，额度不足时它在提交前提示改用 `--bg`。提前 `wait` 也会及时返回，保留原编号。这是离线交互适配。
- [直连回放](../cmd/vm-agent/desktop_resources.go)使用样本指定的主机、机主上限与实际开机分配，覆盖已开机、空闲关机和撤权。若样本初始为 `running`，机主已暂停、没有 `native` 权限或客机不足 1024 MB 时，第一次对外发布即为 `off`，避免占用任务额度。在 1536 MB 总额度且具备权限时，客机正常预留 1024 MB 加 512 MB。此处属于离线样本校验。录入的历史行只用于展示。外部管道未报告预留量时，不从客机状态字符串猜测内存。
- [本地网关](../gate/local_vm_files.go)在撤销本机客机权限后等待关机观测，避免立即重授时沿用旧的运行状态。公开状态结构、PC 命令和任务编号不变。

```powershell
go test -count=1 ./station ./vmagent ./cmd/station ./cmd/vm-agent -run '^Test(PowerReservation|GuestReservation|GuestCapacity|DesktopGuest|StationJobRegrant|ZoneVMGuestControlAndPolicy|ZoneVMGuestSyncPolicyAndAbort)'
```

这些用例以合成数据和私有目录覆盖任务生命周期。仍需用专用设备对照启动期间撤权、内存压力、任务执行器退出和真实虚拟机延迟回收。
