# VM 生命周期接线边界

[返回 VM 连接审计](VM-CONNECT-AUDIT.md) · [站端架构](ARCHITECTURE.md) · [待办清单](../TODO.md)

`station.VirshVMRunner` 是一个显式注入的 Linux 主机适配器。它把已安装的虚拟机名称接到固定的 `virsh` 命令，不创建镜像，不修改 libvirt XML，不处理 SSH 配对，也不提供桌面登录。

本地 Station Lab 的一次性 Linux 客机使用 QEMU。仓库现提供 `station.BuildQEMUCommand`，把 `qemu-system-x86_64`、固件目录、kernel、initramfs、串口回执和资源数绑定为固定参数，强制 `-display none`、`-monitor none`、`-nic none`、TCG 和 virtio-serial 回执通道，并由 `QEMUCommand.Command` 净化环境。显式调用 `QEMUCommand.Run(ctx, timeout)` 后才会启动这个已经准备好的客机，等待有限时长的进程退出，再按 `guest`、`size`、`sha`、Linux PID 1 和 28 MiB 上限核验 `reply.bin`。取消或超时会终止进程，任务错误、长度不符和摘要不符都会拒绝结果。它仍不创建 initramfs、不导入镜像，也不把该测试接线当成真实 VM 已完成。

`station.BuildStationLabBundle` 复现本地 `stationlab/linux.py` 的 initramfs 叠加步骤。它先核验并限制 `base.cpio.gz` 的解压大小，再在四字节边界追加固定 `init`、三个 `app/stationlab` 文件、紧凑的 `request.json` 和按 SHA-256 命名的输入文件。输入路径、大小、重复名、文件与目录同名、工具名和结果摘要均有固定边界。该函数只返回内存中的 newc 数据和摘要，不写文件，也不启动客机。

## 支持的操作

| Go 方法 | 固定命令 | 说明 |
| --- | --- | --- |
| `State` | `virsh domstate NAME` | 只接受 `running`、`paused`、`in shutdown`、`shut off` 等固定状态 |
| `Start` | `virsh start NAME` | 只启动已经存在的虚拟机 |
| `Stop(..., false)` | `virsh shutdown NAME` | 请求正常关机 |
| `Stop(..., true)` | `virsh destroy NAME` | 仅由上层确认后的强制关机路径调用 |
| `Ensure` | `domstate` 后按需 `start` | 运行中不重复启动，暂停、关机中和崩溃状态拒绝隐式恢复 |
| `WaitStopped` | 重复 `domstate` | 必须传入有限轮询间隔，调用方通过 `context` 取消 |

虚拟机名称限制为 64 个 ASCII 字符，只允许字母、数字、点、下划线和连字符。命令使用 `exec.CommandContext` 参数数组，环境只保留 `LC_ALL=C` 和固定 `PATH`，没有 shell、继承的标准输入或调用方环境。

默认的 `station` 面板和 `vm-agent -replay` 不创建这个 runner。只有主机安装器或专用 Linux 现场接线显式构造 `NewVirshVMRunner` 并把它交给上层生命周期控制器时，才会触碰 `virsh`。当前仓库没有在 Windows 上模拟 `virsh`，也没有把 fake runner 测试当成真实 VM 启停证明。

`station.Power` 现在提供可选的 `SetVMLifecycle`、`EnsureContext`、`StopContext`、`ExpireIdleContext`、`ManualContext` 和 `SyncVMContext` 接线。`VMUI.HandleContext` 会把桌面开关机请求沿同一 context 传给 `ManualContext`，设置和连接变更在需要停机时也使用 `StopContext`，自动空闲关机使用 `ExpireIdleContext`。没有调用 `SetVMLifecycle` 时，原有 `Ensure`、`Stop`、`ExpireIdle` 和离线面板行为保持内存回放。调用方必须同时提供经过名称校验的 `VMTarget` 和生命周期实现，主机错误或取消会在本地状态提交前返回。该接线只负责已安装 guest 的状态、启动和停止，不会创建镜像、修改配置或建立桌面连接。

实现了 `WaitStopped` 的生命周期适配器会在正常关机请求后继续轮询，直到 guest 进入 `off`。`VirshVMRunner` 属于这一类，避免 `virsh shutdown` 尚未完成时上层马上释放资源或开始重启。等待使用调用方的 context 和 250ms 轮询间隔，取消或故障会在本地状态提交前返回。调用方没有 deadline 时，`Power` 会给停止请求加 90 秒上限，防止旧的 `Stop` 和 `ExpireIdle` 包装无限等待。显式 deadline 会原样优先使用。只实现基础 `VMLifecycle` 的旧适配器仍保持请求后立即返回的兼容行为。

## 仍需实机验证

真实镜像导入、QEMU/libvirt 安装、VM 内桌面、内存调整、忙碌取消、更新回退、启动失败恢复和 Windows 生命周期仍在 [`TODO.md`](../TODO.md) 的 S2、S6、E4 中。该适配器只补上主机命令的参数和取消边界，不能替代这些验收。
