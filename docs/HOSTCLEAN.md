# 主机清理的离线演示

[分区联调](ZONES.md) · [状态与请求](../workspace/hostclean.go) · [系统项](../workspace/hostclean_system.go) · [分区项](../workspace/hostclean_workspace.go) · [回归测试](../workspace/hostclean_test.go)

`workspace.HostClean` 在内存中处理合成清单。它不会读取磁盘、进程、系统缓存或会话库，也不会删除文件、启动服务或执行系统命令。没有装载样本时，根分区容量为未知，候选列表为空。

## 复现一次清理

在仓库根目录执行 `go run ./cmd/station -offline-zones`，将以下 JSON 行输入同一进程。

```jsonl
{"op":"admin","admin":{"argv":["host-clean","scan"],"payload":{"disk":{"freeMB":3450,"totalMB":8192},"aptBytes":10485760,"journalBytes":220200960,"workspaces":{"ws01":{"entries":[{"kind":"npm","bytes":3145728},{"kind":"old-bin","name":"demo.old","bytes":4096,"inUse":true},{"kind":"directory","name":"draft","parent":"project","bytes":157286400}]}}}}}
{"op":"panel-api","api":{"method":"GET","path":"/api/host/clean"}}
{"op":"panel-api","api":{"method":"POST","path":"/api/host/clean","body":{"items":["apt-cache","ws01:caches"]}}}
{"op":"admin","admin":{"argv":["host-clean","auto"]}}
{"op":"panel-api","api":{"method":"GET","path":"/api/host/clean"}}
```

第一行载入清单，第二行通过面板事件查询。第三行选择 10 MiB 系统缓存和 3 MiB 分区缓存，根分区可用量从 3450 MiB 增至 3463 MiB。第四行自动处理系统项，日志又释放 10 MiB。最后查询可见可用量为 3473 MiB，候选列表已空。150 MiB 的项目目录仍显示在大目录中，标记为占用的旧程序也保留。

## 操作与结果

- `scan` 不带输入只读。携带非空 JSON 对象时，用整份样本替换旧清单。清单最多 256 KiB。根分区字段 `disk.freeMB` 和 `disk.totalMB` 以 MiB 表示，门槛固定为 4000。候选项的 `bytes` 均为字节。
- `run` 接收 `{"items":[...]}`，最多 4096 字节、64 项。编号必须非空且不重复。分区必须仍在管理器记录中，已拆除的编号不可用。整份请求先校验，通过后按输入顺序逐项执行。单项失败会返回原因和已经释放的字节，不会撤销其他项。
- `auto` 只处理四类系统项，顺序为 `apt-cache`、`snap-old`、`journal`、`orca-debs`。模拟保留两份 Snap 版本和日志容量策略，不处理分区内容。
- `busy:true` 表示已有一次清理正在进行。`run` 返回错误码 5，`auto` 返回空结果和 `skipped`。无效请求返回错误码 2。`Revision()` 在清单或模拟策略改变时递增，重复读取不增加版本。
- `GET /api/host/clean` 和 `POST /api/host/clean` 可通过 `panel-api` 读取和选择条目。`results` 按项返回 `id`、`ok`、`bytes` 和可选的 `reason`。候选项中的 `checked:false` 会同时给出 `skipped`。即使手工选择了这类项，执行时也会重新检查。

## 合成数据字段

| 输入 | 用途 |
| --- | --- |
| `dataDisks` | 通过 `name`、`sizeMB`、`mounted`、`swap`、`partitionUsed` 描述整盘。只报告至少 1024 MiB、整盘和分区均未占用的符合命名规则的设备。 |
| `aptBytes`、`aptBusy` | 系统包缓存大小和占用状态。 |
| `snaps` | 每项含 `name`、数字字符串 `revision`、`bytes`、`disabled` 和可选 `stuck`。只处理符合名称和版本格式的停用版本。 |
| `journalBytes`、`journalFailed` | 只计算超过 200 MiB 的日志量，可模拟处理失败。 |
| `packages`、`updating` | 仅接收符合安装包格式且属主和类型正确的候选。更新过程中禁止处理安装包。 |
| `workspaces.ws01.entries` | 每项含 `kind`、`bytes` 和分类标签。缓存使用 `pip`、`npm`、`go-build`、`go-mod`。旧程序使用 `old-bin` 和以 `.old` 结尾的 `name`。`tmp` 还需提供 `ageSeconds`，只纳入至少三天未动且不属于保留项的记录。 |
| `orca`、`runtime` | 两种分区条目按 `platform` 和种类分别保留最新版本。`ageSeconds` 越小越新，同龄按名称倒序。仅处理 `linux-x64-glibc` 和 `linux-arm64-glibc` 两个模拟平台。 |
| `workspaces.ws01.journal` | `bytes` 与 `sidecarBytes` 合计为旧会话库大小。`domain`、`metadata`、`copied`、`converted` 均为真，未被占用且 `changed` 为假时才允许处理。布尔值概括迁移证据，不读取真实数据库。 |
| `otherOwner`、`irregular`、`inUse`、`stuck` | 模拟属主不符、类型不符、程序占用和操作失败。不同种类按各自规则判断。 |
| `directory` | 只供展示。`name` 和可选 `parent` 是标签，同一个 `object` 标识在家目录总量中只计一次。`offRoot` 排除不在根分区上的占用。 |

`big` 先选择每个分区内至少 100 MiB 的二级目录。一级目录合计达到门槛但没有单个子项达到门槛时，改为报告一级目录。每个分区最多五项，全局最多十项。`homes` 按总量降序排列。分区的 `partial:true` 模拟扫描中断，省略该分区及后续分区的完整用量。`unavailable:true` 表示家目录不可读取。

## 验证范围

执行 `go test -run HostClean ./workspace`。单测覆盖容量变化、部分失败、重复执行、冲突、并发、占用和保留规则。独立差分通过部署中的判定函数核对合成清单、分类、版本选择、迁移证据及分区结果。系统工具的实际清理行为、目录遍历预算、真实磁盘回收量和策略持久化未验证。
