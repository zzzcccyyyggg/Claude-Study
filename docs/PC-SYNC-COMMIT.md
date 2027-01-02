# 项目同步的最终提交回执

`pc sync` 和离线助手在 `sync.project` 的 `commit` 阶段接受两种原版成功正文。没有备份时收到 `{}`，有备份时只收到 `backup_dir`。这两种正文都必须随编号一致的成功回复到达。未收到帧、没有正文、收到错误帧或 `null` 时，保留未决事务，不报告同步成功。

## 原始依据

| 留存位置 | 可以核实的行为 |
| --- | --- |
| [归档 pc](../recovered/original-deployment/usr/local/bin/pc) 第 1549–1567、1581–1602 行 | 计划用 `done` 结束分页。发送提交前进入收尾状态，成功后读取可选的 `backup_dir`。非空目录要满足固定前缀和同步路径规则。提交阶段遇到中断不会在同一轮追加中止请求。 |
| `vm-agent-installed/vmagent._ptr_Agent.syncRequest.asm` 第 523–529、814–841 行 | 计划页写入布尔位。提交成功时先保存备份目录、释放项目，再清零 64 字节结果，仅填回偏移 48 和 56 的目录字符串。偏移 40 的布尔位为零。[协议结构](../vmproto/types_gen.go) 的零值字段在编码时省略。 |
| `compute-station-windows-amd64/station.syncGuestCall.asm` 第 459–486、523–544 行及 `station._ptr_Station.projectSync.asm` 第 207–234 行 | 站端调用 `vmproto.ProjectSyncResult.Validate` 并转交结果。静态记录中该函数入口为 `0x14028d6c0`，非计划回复不允许置位 `done`，提交阶段可携带备份目录。 |

以上来自本地归档和静态记录。原始程序没有参与运行测试。

## 当前处理与兼容

- [磁盘客机](../vmagent/disk_projects.go) 仅在提交完成后返回可选目录。[内存客机](../vmagent/project_sync.go) 原先已返回空对象。[网关](../gate/replay.go) 按原请求校验并传递结果。计划页、`sync.put` 和数据通道的分块确认各自保留原规则。
- [直接命令](../cmd/pc/sync_transaction.go) 和 [离线助手](../cmd/station/zones_pc_sync.go) 在成功帧内调用[专用正文解析](../vmproto/project_commit.go)。旧复原版本的 `{"done":true}` 和附带有效目录的同类回复仍然可读。内部的完成标志只在通过校验后生成，不写回客机协议。旧版直接命令会拒绝原版格式，混用时应先更新接收端或一起更新。
- 本地额外拒绝显式 `done:false`、空目录字符串、重复键、非约定键名、其他操作字段和矛盾状态。原版明文在检查目录前已截断事务记录，本地会等全部校验通过后再清除。失败不推断客机是否实际落盘，也不自动重放提交。
- 直接命令检查 `/home/dev/.pc/sync/盖掉之前/` 前缀和相对路径，保留原版可选目录语义。助手另查计划中的备份项和返回目录是否一致，核对 UTC 日期及当前事务编号。失败后下次显式同步先用原编号请求中止，确认清理或收到明确的过期回复才另开事务。[助手分派](../cmd/station/zones_history.go) 直接处理这项临时操作，历史事件不记录原始提交正文，既有历史格式未改。

## 离线复测

从源码根目录执行下列测试。夹具只使用临时目录、内存消息和 `net.Pipe`。

```sh
go test ./vmproto ./cmd/pc ./cmd/station -run '^Test(ProjectCommitReply|SyncCommitWireReceipts|SyncCommitWrongEnvelope|ZoneSyncCommitReceipt)$' -count=3
go test ./vmagent ./gate ./cmd/pc ./cmd/station -run '^Test(DiskRestartAndLocalChange|SyncTransactionSourceAndReceiptBoundaries|SyncRecoveryAfterGuestEdit|SyncRecoveryAfterLostReply|ZoneVMGuestSyncFileRoundTrip|AssistantSyncBackupReadOnly|.*SyncPlan.*|ProjectCommitProgress)$' -count=1
```

第一组每轮 4 项、72 个子用例。直接命令核对 JSON、中文终端输出、事务记录和发送顺序，助手经本地网关核对备份归属、异常回执及下一轮清理。第二组包含真实临时目录里的修改冲突和备份回读，核对备份内容与覆盖前的客机编辑一致。更多扫描、事务和上传规则见 [PC-SYNC](PC-SYNC.md)。

## 进程间复测

```powershell
python -I -B -X utf8 scripts/offline_lab.py --runtime "D:\lab\linux" --only sync
```

在[两套客户端交替同步](PC-SYNC.md#两套客户端交替同步)的无网客机实验中，Go 客户端和归档客户端各主导一轮。每轮六次操作中两次为试运行，其余四次都提交成功。每轮 `commit_fields` 依次为 `empty`、`empty`、`backup_dir`、`empty`，第三次提交保护了被客机修改的原文件。两轮同时核对最终文件树、命令结果、清单页和传输量。

[本地网关](../gate/control.go)只在请求编号匹配的 `sync.project` 成功提交里记录四种固定的字段组合，不记录备份路径或项目名。`empty` 表示收到空对象 `{}`。旧版的 `done`、`done+backup_dir` 只用于区分历史兼容格式。若收到错误帧、未知字段、无效正文或未能读取有效的结构，报告不会把它当作空对象。
