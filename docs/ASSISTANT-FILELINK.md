# 微信附件的开通、撤销与恢复

[第 71 组脚本](../scripts/assistant_filelink.py) · [文件通道](FILES.md) · [独立账号与角色](COMM-ROLE.md) · [整机转换](HOST-FILES.md)

运行 `python scripts/assistant_filelink.py`。四个会话共 83 次交互。测试使用合成私聊、临时目录和进程内算力站，不连接微信或改动主机服务。

## 从微信到二号站

1. 通信区 `ws02` 的私聊发送两份附件。隔离区 `ws01` 的助手接收请求，尚未向二号站提交。
2. 撤销文件权限时模拟目标清理失败。登记仍占一个名额，文件权限已经关闭。新附件被拒收，原请求不能使用算力站。另一位助手可以继续回答文字。
3. 重启后尝试再次开通。缺表会使首次开通失败，回滚后只保留文字通道的三条预期记录。恢复后再次开通，模拟交付被拒。
4. 巡检从空清单补回文字和文件共六条记录。此时仍不能传文件。配对成功后，原任务在二号站打包一次。再重启，由原私聊领取，逐项核对 ZIP 的文件名和内容。其他人领取、代确认和重复领取都失败。

## 怎样判断能否传文件

| 现场 | 通道已开通 | 记录显示已配对 | 目标端有登记 | 允许传文件 |
|---|---|---|---|---|
| 刚开通 | 是 | 否 | 否 | 否 |
| 首次交付成功 | 是 | 是 | 是 | 是 |
| 更新登记后交付失败 | 是 | 是 | 否 | 否 |
| 撤销成功但目标清理失败 | 否 | 否 | 是 | 否 |
| 再次撤销且清理成功 | 否 | 否 | 否 | 否 |

表中假设两个服务都在运行、文件组件可用、目标仍是原来的工作区。实际发送还会核对会话、收件人和本轮任务。登记与管理人员的文件授权共用五个名额。更新同一配属可替换旧登记，撤销仅移除该配属。

旧格式的 `state.json` 只有 `enabled` 和 `keyed`。登记与后者不一致时，离线程序保留事件记录供重启，拒绝导出无法如实恢复的整机目录。可在同一会话重试配对，或再次撤销并确认清理，再导出。导入原版清单时没有独立的登记清单可比，按其中的 `keyed` 初始化模拟登记。

## 单独复测

在 `station -offline-zones` 的同一会话中依次输入下列 JSON 行。第一步模拟清理失败，第二步再次撤销，第三步模拟首次开通缺表。最后两步先检查重建数量，再成功配对。每次仅传通信区编号，目标从配属记录读取。

```jsonl
{"op":"admin","admin":{"argv":["filelink","remove","ws02"],"payload":{"observe":true,"fault":"cleanup"}}}
{"op":"admin","admin":{"argv":["filelink","remove","ws02"],"payload":{"observe":true}}}
{"op":"admin","admin":{"argv":["filelink","add","ws02"],"payload":{"observe":true,"rules":{"missingTable":true}}}}
{"op":"admin","admin":{"argv":["filelink","add","ws02"],"payload":{"observe":true}}}
{"op":"admin","admin":{"argv":["filelink","key","ws02"],"payload":{"observe":true,"fault":"rejected"}}}
{"op":"admin","admin":{"argv":["fw-compat"],"payload":{"linkInventory":{}}}}
{"op":"admin","admin":{"argv":["filelink","key","ws02"],"payload":{"observe":true}}}
```

- `observe: true` 启用详细回执。成功的 `data` 保留原命令的字段形状，指纹固定为 `offline`。开通或撤销成功时 `reassert` 表示原流程会请求刷新出口。失败时查看 `code`、`step` 和 `message`。即使失败，`changed: true` 仍会写入历史。原来无参数的命令继续返回工作区记录。
- `reconciled` 按顺序列出每一次对账。首次开通失败会多一轮回滚，重复开通失败保留原状态。撤销先关记录，再移除登记。目标清理失败优先于普通规则错误，缺表本身不阻塞撤销。
- `add` 和 `remove` 省略 `rules` 时假设变更前清单完整。显式 `rules: {}` 代表没有任何现存记录。`fw-compat` 使用相同结构的 `linkInventory`，不可同时提供旧的汇总字段 `links`。每份清单是一次性观察，复测下一轮需要另行传入现场。
- 清单接受 `current`、`failAdd`，或缺表 `missingTable`、不可读 `unreadable`。前两项为身份列表，每项含 `channel`、`comm`、`target`、`port`、`kind`。通信通道 `orcalink` 使用目标工作区端口，文件通道 `filelink` 默认 2222。每对各有 `new`、`est-out`、`est-back` 三项。保留首份有效记录，去除重复和过期项，补齐缺项。清单最多 64 KiB、256 条现有记录、48 条模拟新增失败。仅现有项可带 `unremovable`。
- `fault` 是合成故障。开通支持 `baseline` 和 `reconcile`，撤销支持 `cleanup` 和 `reconcile`。强制对账失败时不能另外提供 `rules`。配对支持 `stopped`、`noHost`、`generate`、`register`、`conflict`、`reload`、`delivery` 和 `rejected`。未知字段、重复字段和指定第二个目标都被拒绝。

## 核对范围

从保存的部署代码提取原函数，用内存中的状态、服务结果和登记进行对照。52 组流程中，441 个可比步骤一致，另测两次强制失败和 24 项本地输入限制。共核对 313 份对账回执，含 7 次回滚。未生成或接收真实密钥，未写系统规则、启动服务或测试在线传输。真实网络与服务故障仍需单独核对。

[管理实现](../workspace/filelink.go) · [对账实现](../workspace/link_reconcile.go) · [回滚与登记测试](../workspace/filelink_test.go) · [重启测试](../cmd/station/zones_filelink_observe_test.go)
