# 撤销任务权限、切站与恢复领取

一号站已经完成后台自检。管理员临时关闭任务权限，用户依次选择二号站、一号站。恢复权限后，任务列表仍显示 `done`，旧版领取却直接变成 `failed`，站端没有收到 `wait` 请求。同样的任务如果一直留在一号站，就能正常领取。

## 原因和处理

[归档 pc](../recovered/original-deployment/usr/local/bin/pc#L305) 用 `jobs` 判断单站模式下能否切换。[本地切站流程](../cmd/station/zones_job.go#L184)也会查询原站。[固定队列](../vmagent/fixed_jobs.go#L85)按当前权限过滤清单，暂停或撤权时，清单可以成功返回空数组。旧版据此清除了提交时保存的检查资料，连同尚未领取的结果所需的临时接收目录一起删除。

[本地处理](../cmd/station/zones_station_jobs.go#L169)继续校验返回的编号、任务名、状态、重复项和清单长度。只有在查询前后原站均在线、未暂停且有效权限包含 `task` 时，才按通过校验的清单清除已经消失的固定任务及其临时文件。两次判断使用[本地状态](../gate/replay.go#L108)，不额外发送请求。这里处理的是离线助手自身的检查记录，归档命令只说明了切站查询的依据。

- 暂停或撤权期间仍拒绝领取和取消。恢复后，完成的任务可按原编号领取一次。[已取消的任务](../vmagent/fixed_jobs.go#L280)保留取消状态，恢复权限不会重新提交。
- 清单不创建领取资格。换站、联系人变更或已清理的记录不能靠查看 `jobs` 获得原任务。站端的编号、任务名、结果与附件校验保持原样。
- 任务检查资料仍由原站进程保管。进程已退出或资料已被清理时，不能从历史清单重建。权限未恢复时无法仅凭清单判断淘汰，等待下一次可用清单或原有清理流程。

## 离线复测

在源码根目录运行以下命令。

```sh
go test ./cmd/station -run '^TestStationJobRegrant' -count=20
go test ./cmd/station -run '^Test(StationJob|StationGuestJob|PreferenceStation|SlotJob|PCCancel|DesktopStation|AssistantJobs|PCReceiver(Replacement|TraceBounds)|ZonesVMRoute|ZoneAutoRecovery(WithStationJob|InactiveStationJob))' -count=1
```

[专项测试](../cmd/station/zones_job_regrant_test.go)仅使用合成联系人、内存连接与临时目录。同一组 8 个场景在 0.1.75 原代码上有 6 个失败，修复后全部通过。

| 场景 | 验证要点 |
| --- | --- |
| 保持原站、切到二号站再切回、站主暂停、站主取消勾选 | 无权限时拒绝，恢复后只发送一次 `wait`，检查原任务编号、原请求和站号 |
| 联系人更换后再换回 | 新旧联系人均不能再列出、领取或取消已移除的任务 |
| ZIP 打包 | 其他站不能领取，原站恢复后按 `wait`、`get` 取回，解包核对文件名和正文 |
| 运行中与排队中 | 固定一个工作位置，同时制造运行和排队，暂停再恢复，两个任务均回报 `cancelled` |
| 历史淘汰 | 暂停时的空清单和重复编号的异常清单都不会清除记录。恢复后 64 条有效新记录触发原有清理，临时接收目录随之删除 |
