# 主服务正常，文件通道未就绪

在三区离线会话里，文件服务启动失败时，工作区本身仍可正常运行。下面的合成事件让文件服务报告失败，随后查看工作区、单区文件详情和清单，最后用一次正常启动重试。各行按顺序交给 `station -offline-zones`。

```jsonl
{"op":"admin","admin":{"argv":["start","ws01"],"payload":{"files":{"active":"failed","sub":"failed","present":true,"listening":false}}}}
{"op":"admin","admin":{"argv":["status","ws01"]}}
{"op":"admin","admin":{"argv":["files-info","ws01"]}}
{"op":"admin","admin":{"argv":["files-list"]}}
{"op":"admin","admin":{"argv":["start","ws01"]}}
{"op":"admin","admin":{"argv":["files-info","ws01"]}}
```

第一轮的 `state` 与 `derivedState` 都是 `running`。工作区的 `lifecycle.files` 与单区详情及清单的 `files` 有相同的 `unit` 和 `ok`。后两者沿用原有的其他字段。

```json
{"unit":{"name":"ws01-files.service","active":"failed","sub":"failed","present":true},"ok":false}
```

## 如何判读和重试

- 仅在 `start` 的 `payload` 中接受可选的 `files`。四个字段必须齐全。`active/sub` 限 `active/running`、`inactive/dead`、`failed/failed` 和 `unknown/unknown` 四对固定值，`present` 与 `listening` 为布尔值。关闭文件组件、指定主流程故障或启动前拒绝时，不能同时填写文件服务回执。名称由隔离区编号生成。
- `ok` 要求单元为 `active/running` 且有监听。`present` 单独说明服务文件存在。登记互传通道时，原版检查的是单元运行态。模拟器保留原有主服务、配属和开关检查。新回执不会新增、撤销或替换已经登记的微信互传授权。
- 同一工作区已经运行也会在成功走完主要启动步骤后重试文件服务。省略 `files` 的正常启动恢复旧模型的默认判定，`lifecycle` 随之省略该字段。查询、修改主端口、仅切换桌面或提前中断启动不会清除回执。停机时，在桌面停止之后、停止主转发之前才处理文件服务。
- 文件组件实际重新执行后替换启动回执。若组件应用失败，沿用原有待处理状态。`FilesInfoObserved` 仍只覆盖当次查询。显式回执独立于 `HasPendingComponents()`，也不会写进 `state.json`。

普通记录无法保存这种运行观测。整机普通导出会检查 `Manager.HasFileServiceObservations()`，即使明确的回执已显示就绪，仍会拒绝有损迁移。此时可用 `-offline-host-backup` 保留事件历史，或等到重新应用组件、正常停止或按默认方式重试后再导出普通副本。低层 `NativeState()` 只返回原记录，不包含这份回执。旧事件没有 `payload.files`，原有状态和 JSON 结构保持不变。

## 证据与复测

归档 [lifecycle.py 第 490–519 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/lifecycle.py#L490)在核心流程完成后调用可选的 `files.start`，即使已在运行也会重试。[停止顺序](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/lifecycle.py#L524)、[文件服务的失败和健康判断](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/files.py#L259)、[状态字段](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/files.py#L327)、[重新应用组件](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/components.py#L94)与[互传登记前置判断](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/filelink.py#L178)分别规定了这些边界。回执输入、可选 `lifecycle.files` 和导出限制是离线模型的做法。

```text
python -I -B -X utf8 scripts/workspace_file_service_compare.py --json
go test -count=1 ./workspace -run "^Test(Lifecycle|Files|FileLink|Component)"
python -I -B -X utf8 scripts/workspace_file_service_replay.py --station ./station.exe
```

脚本先核对归档清单，从 `lifecycle.py` 选取启动分支和状态判断，将外部调用替换成纯内存桩。`files.py` 仅取逐项核对过的 `unit` 和 `ok` 返回表达式。Go 端的 [测试适配器](../workspace/testdata/file_service/main.go)在同一管理器上连续启动 8 次，其中 7 次是在运行中重试。原函数桩有 4 次返回失败，工作区 8 次都进入 `running`，文件通道 3 次判为就绪。对照使用的是观察到的合成状态，未执行任何真实服务、用户操作、凭据处理、监听或文件传输。普通目录的[静态单元查询](WORKSPACE-FILE-UNIT.md)仍只反映副本中的文件。

## 带历史恢复与普通迁移

[三区联调脚本](../scripts/workspace_file_service_replay.py)调用本项目离线主程序，`--station` 指向已编译的本项目程序。省略该参数会在临时目录离线编译。全部输入来自新建的合成会话，使用 8 个会话完成 93 次交互，包含以下检查。

1. 工作区启动后文件服务显示失败。管理详情、文件清单和单区查询三者一致。原已配属的私聊仍按原有互传授权将一份合成附件排入待发队列。
2. 重开后保持原编号和附件内容。普通导出被拒绝，带历史备份和导入保留完整会话。启动前拒绝和不完整回执均不会清除旧观测。
3. 分别验证仅有监听、仅有服务运行时 `files.ok` 均为假。再次拒绝普通导出。一次正常启动解除限制，普通迁移重新分配确认编号，旧编号和错误会话均不能确认。原收件人确认后拒绝重复确认。
4. 明确记录服务已就绪，且待发队列为空时，第三次拒绝有损导出。成功重做 `set-component ws01 files on` 后再次普通迁移，已确认文件保持已发送状态，不再进入待发队列。

三个拒绝分支均核实源会话不变且未创建目标目录。这是离线模型对保存和恢复的实测，不代表真实微信客户端、文件服务或连接状态。
