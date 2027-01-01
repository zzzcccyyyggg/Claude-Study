# 直连 vm-agent 的固定任务排队数

[原版 pc](../recovered/original-deployment/usr/local/bin/pc) · [状态发布](../cmd/vm-agent/desktop.go) · [离线回归](../cmd/vm-agent/desktop_queue_test.go)

## 用户看到的变化

使用 `compute-gate` 直接连接 `vm-agent -replay` 时，`pc jobs` 已能列出排队的任务。旧版 `pc status` 只使用回放文件里的初始 `queue`，因此默认情况下缺少“排队的活”这一行。

一次只允许一个固定任务运行。第一个任务占用名额，第二个任务进入队列。下表是同一组内存协议测试里解出的 `station.status.queue`。协议省略零值时按 0 读取。

| 回放初始值 | 本轮固定任务 | 修正前 | 修正后 |
| --- | --- | ---: | ---: |
| 0 | 运行 1 项，排队 1 项 | 0 | 1 |
| 2 | 运行 1 项，排队 1 项，重复发布 | 2 | 3 |
| 2 | 同上，未提供资源上限 | 2 | 3 |
| 2 | 排队项已取消，第一项正在运行或取消 | 2 | 2 |
| 2 | 两项均已退出 | 2 | 2 |

## 依据和范围

- 归档 `pc` 第 181–182 行按 `queue` 显示排队数。[Go 客户端](../cmd/pc/query_cli.go) 使用同一字段。[网关](../gate/gate.go) 从站端状态转交该值。
- [固定任务队列](../vmagent/fixed_jobs.go) 的 `List(true)` 只列出运行中和取消中的条目。`List(false)` 还包含排队项和历史记录。直连回放每次读取一份当前可见清单，分别计算排队数和运行列表，避免两次读取之间任务换位。未提供 `workload` 的旧回放仍然能报告队列，也不会凭空增加资源上限。
- 初始排队数视为本轮外的背景负载。每次发布都从原值重新计算，保留已有运行项。已完成、失败和已取消的历史任务均不占用队列。相加时以本机整数上限和[站端状态边界](../cmd/station/native.go)允许的 2⁵³ 中较小者为上限。这是离线回放约定，归档客户端只规定如何显示数值。
- 经独立 [station](../cmd/station/main.go) 转接时，固定任务由该进程统计。[客机状态合并](../cmd/station/native.go) 不叠加客机的 `queue`。本次没有改变该路径、任务调度、权限、请求格式或真实系统配置。

## 本地复测

```text
go test ./cmd/vm-agent -run '^TestDesktopFixedQueueStatus$' -count=25
go test ./cmd/vm-agent -count=1
go test ./vmagent -run '^Test(FixedQueue|ScriptBatchQueueAndIsolation|QueueAtomicReservation)$' -count=1
```

测试使用 `net.Pipe`、临时文件夹和固定任务队列。在 ZIP 成员名称映射处暂停第一个任务，取消后再放行，避免读取实际输入文件。另有两个任务只入队并取消，验证排队数 1 → 2 → 1。测试检查状态帧编号、计数上限、重复发布、运行列表、取消和清空，不启动外部命令或真实客机。
