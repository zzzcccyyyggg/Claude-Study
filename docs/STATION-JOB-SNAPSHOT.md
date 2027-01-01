# 切换站点前的任务检查与排队统计

[切换命令](../cmd/pc/station_cli.go) · [站端发布](../cmd/station/main.go) · [任务列表](PC-JOBS-DETAILS.md) · [直连客机的排队数](VM-AGENT-QUEUE.md)

## 单站切换

单站模式下，当前使用一号站，用户输入 `pc 用 2`。如果一号站在第 12 秒才答复，且还有排队、运行或取消中的任务，客户端现在会提示等待或取消，保留当前站号。旧版在 10 秒时就会把这次查询当成没有答复，提前保存二号站。

[归档命令](../recovered/original-deployment/usr/local/bin/pc#L305)用普通 `jobs` 请求检查未完成的任务。[第 82 行](../recovered/original-deployment/usr/local/bin/pc#L82)和[第 479–489 行](../recovered/original-deployment/usr/local/bin/pc#L479)给这类请求 45 秒。[第 347–375 行](../recovered/original-deployment/usr/local/bin/pc#L347)先判定单站切换，再检查任务，最后才保存选择和探测新站。

| 阶段 | 本地等待时间 | 范围 |
| --- | --- | --- |
| [建立原站连接](../cmd/pc/main.go#L106) | 10 秒 | 沿用现有客户端的连接限制 |
| [原站任务清单](../cmd/pc/job_cli.go#L30) | 45 秒 | 切换前的 `jobs` 和普通查询共用同一个计时入口，覆盖该次请求写入和读取 |
| [网关等站端回复](../gate/connection.go#L26) | 30 秒 | 普通 `jobs` 未改变，网关可先返回超时 |
| [切换后探测目标站](../cmd/pc/station_cli.go#L82) | 2 秒 | 只用来提示新站是否在线 |

仅在单站模式且目标站不同、已经配对时，才读取当前站的清单。收到有效清单后，`queued`、`running`、`cancelling` 阻止切换，提示包含总数和前五个编号。未收到答复、断开、返回错误时，继续沿用原版允许切换的做法。**成功切换不能证明原站所有任务都已完成。** 这里没有重发请求、自动取消任务或修改其他命令的等待时间。原版按套接字操作设置超时，本地使用单次请求的截止时间，建立连接另计。

## 同一份任务清单

一号任务运行、二号任务排队。一个工作位置腾出后，一号完成、二号开始运行。旧版先读运行列表，再读一次完整列表统计排队数。如果交接恰好发生在两次读取之间，就会报告一号仍在运行、排队数已为零，二号没有出现在任一处。

Windows amd64 静态记录 `station._ptr_taskQueue.workload.txt` 第 67–72、110–127、183–193 行显示，原站端在同一个临界区遍历一次队列，累计排队数并收集运行和取消中的任务。网关的 `gate._ptr_Gate.pcStatus.txt` 第 736–743 行从同一份站端状态取出工作负载和排队数。

[独立站端](../cmd/station/main.go#L25)现在只调用一次 [FixedJobs.List(false)](../vmagent/fixed_jobs.go#L71)。它在队列锁内根据当前可见性筛选，再返回列表副本。站端遍历该副本，将排队项计入 `queue`，运行和取消中的条目按原顺序写入 `workload.running`。终态不计入两者。没有新增任务或结果字段，直连客机、客机状态叠加和容量统计均保持原样。这里保证的是本地固定任务的两个字段来自同一次读取，站端上报后队列仍可继续变化。

## 离线复测

```sh
go test ./cmd/pc ./cmd/station -run '^Test(PCStationSwitchJob(Budget|Scope)|StationJobSnapshot(Handoff|Rows|VisibleQueue))$' -count=20
go test ./cmd/pc ./cmd/station ./cmd/vm-agent ./vmagent ./gate -run '^Test(PCStation.*|PCActionSearchStaysWithinPairedScope|StationJobSnapshot(Handoff|Rows|VisibleQueue)|StationJobListDetails|StationGuestJobListDetails|PreferenceStation.*|PreferenceUnobservedStation|StationStatusReceiptValidation|DesktopFixedQueueStatus|FixedQueue|Workload)$' -count=1
```

[切换专项](../cmd/pc/station_job_budget_test.go)将站号文件放在临时目录。内存连接按实际设置的截止时间判断模拟回包能否读到，覆盖第 12、29、44、46 秒及网关主动超时。第 44 秒是客户端预算的独立边界测试，普通网关不会因此多等 14 秒。[队列专项](../cmd/station/job_snapshot_test.go)在每次读完清单后切换到下一份合成状态，确定性重现交接。另用临时目录中的真实固定任务队列阻塞 ZIP 处理，核对运行、取消及不可见状态。全程没有启动原程序或连接真实设备。
