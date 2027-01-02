# 一次复测 13 组断网客机

[验证记录](VALIDATION.md) · [入口脚本](../scripts/offline_lab.py) · [客机启动与退出检查](../scripts/qemu_lab.py)

本入口把工作区副本、电脑端命令、文件传输、项目同步和常驻进程的 Linux 实测放在同一份 JSON 中。若只要演示微信消息如何经过三区，先用 `python scripts/three_zones.py`，无需 QEMU。

## 运行

从仓库或解压后的源码包根目录执行。宿主使用 Windows x64、Python 3.10+ 和满足 [go.mod](../go.mod) 的本地 Go。另备受信任的 QEMU 运行时目录，其中包含 `qemu-system-x86_64.exe` 及其依赖、`kernel`、`base.cpio.gz` 和配套 BIOS 文件。该目录不随源码分发。内存盘使用 newc，需包含 `/usr/bin/python3.12`、标准库和所需共享库。一般的发行版启动镜像无法直接替代。

```powershell
python -I -B -X utf8 scripts/offline_lab.py --list
$runtime = 'D:\lab\linux'
python -I -B -X utf8 scripts/offline_lab.py --runtime $runtime --jobs 2
```

把示例目录换成本机运行时路径。也可以通过 `REPRO_QEMU` 指定。省略 `--jobs` 时逐个运行，设为 2 时同时启动至多两个实验。每个客机有 1 个虚拟 CPU 和 512 MiB 内存。使用 TCG 模拟、无网卡、无宿主磁盘或目录挂载。引导代码在客机里准备临时文件系统和身份，测试用户为 UID 1000，常驻实验中的网关使用 UID 1001。关机后只保留宿主命令的输出。

单独复查任务上限、同步和文件传输可以运行以下命令。

```powershell
python -I -B -X utf8 scripts/offline_lab.py --runtime $runtime --only workspace sync transfer
```

## 选择实验

| 名称 | 复测内容 |
| --- | --- |
| `client` | [归档 pc 入口、任务、站点、目录与 JSON 扩展](PC-SOURCE-PARITY.md) |
| `vm-cli` | [VM 文件、关机与桌面参数](PC-VM-FILE.md) |
| `route` | [选站、登记和两项报错站号修正](PC-ROUTING.md) |
| `tools` | [工具链命令和续读](PC-TOOLCHAIN.md) |
| `workspace` | [工作区副本读写](ISOLATION-PARITY.md)、[固定任务上限](WORKSPACE-COMPUTE-LIMITS.md)、[文件通道清单](WORKSPACE-FILES-LIST.md)、[主机状态](WORKSPACE-HOST-STATUS.md)、[已拆除目标](WORKSPACE-RETIRED-SUMMARY.md)、[智能体状态](WORKSPACE-AGENT-STATUS.md)、[服务文件](WORKSPACE-FILE-UNIT.md)、[看守重载与原目录重开](WECHAT-WATCH-RELOAD.md)、导入导出和链接拒绝 |
| `pc-tests` | [六个 Go 包](../scripts/pc_guest_tests.py)中选定的 Linux 测试，含原生套接字、文件行为、[任务回执](PC-TASK-OUTPUT.md)、[直连 VM 排队数](VM-AGENT-QUEUE.md)、[内存预留](STATION-VM-CAPACITY.md)、[上传中断](GATE-UPLOAD-INTERRUPT.md)、[查单](PC-JOBS-DETAILS.md)、[整列取值](QUERY-TEXT-EXTREMA.md)和[重开用量](VM-FOLDER-RECOUNT.md) |
| `vm-tests` | [VM 代理专项测试](../scripts/vm_guest_tests.py)，检查包管理、工具归档与链接保护 |
| `station-tests` | [三区站端](../scripts/station_guest_tests.py)中选定的[面板工作区详情](PANEL-WORKSPACE-DETAIL.md)、工作区导入、电脑端界面、微信附件、[存档写到一半失败](WECHAT-ARCHIVE-COLLISION.md)、[会话中止](WECHAT-SESSION-INTERRUPT.md)、[成果领取](PC-TASK-OUTPUT.md)、[私聊对齐](WECHAT-ALIGNMENT.md)、[确认与限流](WECHAT-CONFIRMATION-CLOCK.md)、[查单](PC-JOBS-DETAILS.md)和[站端队列快照](STATION-JOB-SNAPSHOT.md)测试 |
| `wechat-enospc` | [微信会话用尽空间](WECHAT-SESSION-ENOSPC.md)。五个写入位置、33 次独立进程、1 MiB 客机内存盘。核对实际错误码、旧会话、重新提交和重启去重。该组的 `station` 摘要也与其他实验交叉验证 |
| `sync` | [完整六步和跨客户端交替](PC-SYNC.md#两套客户端交替同步)、[最终回执](PC-SYNC-COMMIT.md)以及[三轮逐项发布](PC-SYNC-OBSERVE.md)。`measurements.selective` 保留核对过的条目数、传输量与备份摘要 |
| `transfer` | [共享目录、VM 文件和两套客户端交换续传](PC-TRANSFER-LAB.md)，另测[三次独立启动](PC-TRANSFER-LAB.md#三次独立启动)和两轮跨进程换名复用 |
| `agent` | [单站五进程](PC-AGENT-LAB.md)，检查重连、任务回执与锁释放 |
| `keep` | [三站常驻](PC-AGENT-KEEP.md)，检查晚加入、单站重启和多站登记 |

## 怎样读结果

- 标准输出为 JSON，实验名称、进度及失败细节写入标准错误。保存日志时将两路分开。出错时日志可能含本地路径，分享前请检查。
- `passed=true` 表示本次所选各项通过且同名程序的构建摘要一致。`complete=true` 还要求 13 项全部通过。运行子集时即使所有选中项成功，`complete` 仍为 `false`。
- `failed` 给出未通过的实验，`inconsistent_binaries` 给出不同实验中摘要不一致的程序。即使 `succeeded` 等于 `selected` 也需要看 `passed`。同一套 VM 测试程序在两个实验中运行不同用例，其构建摘要也要一致。
- `labs` 中含每组耗时、镜像摘要、程序摘要和测量结果。进度帧次数与耗时随调度变化。前四组还核对宿主与客机样例数量，子脚本对照规范化结果的摘要。
- 命令成功返回 0。子进程失败、报告重复或缺失、跳过、身份或隔离检查异常及构建不一致均返回 1。参数错误或缺少运行时返回 2。`--list` 只打印脚本清单。
- 可执行 `python -I -B -X utf8 scripts/offline_lab_test.py` 验证汇总器的异常处理。这组测试不需要客机，也不替代上表实验。

客机均使用合成身份、临时目录和本地输入。没有连接真实微信、助手或远程服务器，也不验证 Windows 安装生命周期和 arm64 真机。
