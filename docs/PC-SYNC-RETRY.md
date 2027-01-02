# 同一笔项目同步的重复请求

[PC 同步流程](PC-SYNC.md) · [按路径发布](PC-SYNC-FILES.md) · [提交回执](PC-SYNC-COMMIT.md) · [命令对照](PC-SYNC-OBSERVE.md)

有时提交方只知道一条控制请求已经发出，没有收到结果。原客机区分「重复确认当前同步」「另一笔同步」和「没有可以中止的同步」。复原版此前把所有重复开始都判为忙，把空闲时的中止判为过期。

## 已核对的处理顺序

| 当前状态 | 请求 | 结果 |
| --- | --- | --- |
| 无事务 | 合法的 `begin` | 创建空清单和本次临时目录，返回 `{}` |
| 无事务 | 合法的 `abort` | 返回 `{}`，不产生目录 |
| 有事务 | 同项目且同编号的 `begin` | 返回 `{}`。保留目标、已接收的清单页、计划和未传完的文件。不刷新计时 |
| 有事务 | 项目或编号有一项不同的 `begin` | 返回 `busy`，保留原事务 |
| 有事务 | 其他项目或编号的 `abort` | 返回 `sync_expired`，不能取消别人的同步 |
| 有事务 | 相符的 `abort` | 清除本次暂存，已经提交的项目保持不变 |
| 无事务 | `commit`、`plan` 或数据请求 | 返回 `sync_expired`。客户端不能据此断定上一次提交是否成功 |

校验在事务判断之前执行。错误编号、多余偏移和无效负载仍会被拒绝。磁盘客机按最后一次正常处理的时间判断，间隔**超过** 15 分钟才清理，恰好达到 15 分钟时还可以确认原事务。替换客机连接会清理旧事务，即便新连接再次使用相同编号，也会从空清单开始。内存后端共用控制请求判断，只用于进程内的文件测试，没有模拟磁盘时钟或网络断开。

## 依据

留存的 `vm-agent-installed` 可执行文件 SHA-256 为 `187ec6eb33b6f85371c5b75d4effefee4e0ea1a1beda59c2091c8b84f25485f0`。本地静态记录 `vmagent._ptr_Agent.syncRequest.asm` 的 SHA-256 为 `e0a5896ced2505b93645799a04121221ec1c624b8f25023f11d9b933f8beddd7`。原程序及反汇编不随源码发布。

- `0x7161c0–0x716245` 先比较所属连接。相同连接比较时间差和 `0xD18C2E2800` 纳秒，即 900 秒。
- `0x716260–0x716382` 识别 `begin`。两次字符串比较均相同时立即返回空结果，不进入更新计时分支。任一不符进入「另一项项目同步正在进行」分支。
- `0x716689–0x71672e` 仅在没有活动事务时识别空 `abort`。已有事务继续校验归属。`0x7167c8–0x716823` 对应 `sync_expired`，`0x7168cf` 才调用当前时间。
- 归档 [pc](../recovered/original-deployment/usr/local/bin/pc) 的 1529–1539 行会先处理上一笔同步，再创建新编号。这里没有给它增加自动重发策略。

## 复测

[共享判断](../vmagent/project_sync.go)由[磁盘后端](../vmagent/disk_projects.go)和内存后端在各自的锁内调用。[跨连接测试](../vmagent/project_retry_test.go)还通过真实的 [GuestSession](../vmagent/guest_session.go) 接口验证两次接入。

```sh
go test -count=3 ./vmagent -run '^Test(DiskProjectRetry|GuestProjectSyncRequiresSetup|DiskSessionExpiryAndMarker|GuestReplacementReleasesProject)'
```

四个新增测试先在旧实现上复现了错误。现有用例分别在清单、半个文件和完整文件之后重发 `begin`，最终读取 `abcdef`。另外覆盖 16 个并发开始仅产生一个暂存目录、截止点再多 1 纳秒、换连接后旧请求被拒和空中止。进程中断后的备份、发布冲突与恢复另见[文件发布说明](PC-SYNC-FILES.md)。
