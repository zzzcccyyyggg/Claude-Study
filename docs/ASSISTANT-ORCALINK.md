# 通信区转发、配对和换端口

[第 72 组脚本](../scripts/assistant_orcalink.py) · [自动补配](PAIRING-LOOP.md) · [文件通道](ASSISTANT-FILELINK.md) · [会话升级](STORE.md) · [整机目录](HOST-FILES.md)

从仓库根目录运行 `python scripts/assistant_orcalink.py`，用 101 次交互、4 个会话检查微信私聊中途断开后，隔离区如何继续完成原任务。输入为合成消息和附件，服务管理和转发状态只在内存中模拟。

## 哪些条件决定消息能不能发出去

| 检查项 | 读数 | 含义 |
|---|---|---|
| 原配属 | 通信区的 `target` 和分配代次 | 始终使用创建时指定的工作区。回收后重新分配的同号区域不能继承授权 |
| 已开通 | `link.enabled` | 需要为这对区域维护三条文字通道记录。即使暂时停机也保留 |
| 已配对 | `link.paired` | 记录里已保存配对成功的回执。重复配对失败不清除先前的成功标记 |
| 配置与进程 | `forwarder.port`、`forwarder.activePort` | 前者是已安装定义的端口，后者是运行实例的端口。两者都要与当前目标一致 |
| 实际收发 | `status.linked`、微信桥和会话名单 | 两端运行、服务正常且配属有效才可转发。消息还要通过联系人、群成员及当前工作模式检查 |
| 独立文件授权 | `status.files` | 单独撤销文字通道仍保留文件登记。与原聊天绑定的任务提交、领取和确认还须核验通信授权 |

用 `{"op":"pair-status","id":"ws02"}` 可以只读查看服务和配对进度。若换端口时写入或重载失败，旧进程可能仍在运行。即使显式模拟的一次性配对返回成功，当前端口不匹配时也禁止派单、实际转发和自动配对。可停止并启动通信区，再核对新端口和配对状态。

## 一次完整恢复

1. `ws02` 的私聊发来两份附件，助手在 `ws01` 接收。撤销文字通道，确认文件登记还在，后续聊天和原任务提交均被拒绝。
2. 首次重开时模拟缺表，预期规则数从六条退回三条。再次开通时模拟转发启动失败。此时记录已开通，配对仍会失败。读回磁盘历史不会自动启动服务。
3. 停止并启动通信区，核对先启动、再对账、最后查询运行状态。第一次配对遭拒，重试成功。模拟重复开通后转发进程失活，仍保留配对记录。冷启动后再次核对消息被拒绝。
4. 恢复服务后，二号站打包一次。任务结束而文件尚未领走时，隔离区的端口由 6768 改为 6773。更新三条文字通道记录，文件通道不变。恢复配对前不能使用结果。
5. 从新会话恢复原任务，确认助手只能领取已有结果。原私聊核对 ZIP 内文件及全部字节。拒绝其他人领取、代确认和重复领取。

## 单独运行管理命令

在同一个 `station -offline-zones` 进程中输入以下各行。只给出通信区编号。示例先撤销通道，再复现服务没有启动、启动补配、配对与目标换端口。

```jsonl
{"op":"admin","admin":{"argv":["orcalink","remove","ws02"],"payload":{"observe":true}}}
{"op":"admin","admin":{"argv":["orcalink","add","ws02"],"payload":{"observe":true,"fault":"start"}}}
{"op":"admin","admin":{"argv":["orcalink","pair","ws02"],"payload":{"observe":true}}}
{"op":"admin","admin":{"argv":["start","ws02"],"payload":{"observeLinks":true,"linkInventory":{}}}}
{"op":"admin","admin":{"argv":["orcalink","pair","ws02"],"payload":{"observe":true,"sample":"rotated"}}}
{"op":"admin","admin":{"argv":["set-port","ws01","6773"],"payload":{"observeLinks":true}}}
{"op":"pair-status","id":"ws02"}
{"op":"admin","admin":{"argv":["orcalink","pair","ws02"],"payload":{"observe":true}}}
{"op":"status"}
```

- `orcalink` 的 `observe: true` 返回原命令的数据字段和独立的合成服务状态。原来省略载荷的命令保持原回执。开通回执的 `rules` 是两种通道的总需求。成功开通和撤销后的 `reassert` 表示请求更新出口。失败但改变了记录或服务时返回 `changed: true`，以便进程重启后重放。
- 开通支持 `baseline`、`conflict`、`write`、`reload`、`enable`、`reconcile`、`start`、`inactive`。相同的定义无需重写或重载。首次开通的准备或对账失败会撤销并清理，启动失败则保留开通结果。已有通道重复开通失败不会清掉原来的授权标记。
- 撤销先关闭记录再对账，随后停止、停用、删除并重载。可模拟 `stop`、`disable`、`delete`、`reload`、`reconcile`。删除文件失败仍会继续重载。开通与撤销都支持一次性的 [`rules` 清单](ASSISTANT-FILELINK.md)，不可与强制对账失败同时使用。
- 配对支持 `inactive`、`noOffer`、`conflict`、`reload`、`rejected`、`noCLI`、`failed`、`cleanup`。也可通过 `sample` 选择已有的启动记录样例。只有网页、错误端口、启动记录缺失等场景不会开始配对。临时单元无论成功失败均尝试清理。没有输入或保存真实配对材料。
- 启停和换端口可用 `observeLinks: true` 返回 `data.linkUpdate`。启动可提供 `linkInventory` 核对缺项。换端口支持 `forwarderFault` 取 `write`、`conflict`、`reload`、`restart`。单个转发服务更新失败不会撤销已完成的目标端口变更。

## 第 29 版存档

保留原有事件及结果摘要。第 28 版及更早历史可能在换端口中断后仍发出消息。升级时按原语义核验这些事件，核验旧完整备份的全部文件，再取消仍指向旧端口的配对。已收消息继续留在原会话。修复转发并重新配对后，可以继续处理这些消息。

普通目录不带事件历史。导入时按公开记录推断转发状态，无法从旧普通目录判断曾否换端口失败。新版在转发服务异常或配对临时单元有残留时会拒绝整机导出，先保留会话存档并修复服务。旧程序无法直接打开第 29 版种子或混合历史，可以自行导入修复后的普通导出目录。

## 核对边界

保存的原版函数与本地实现对照了 77 组流程。492 个可比步骤一致，另有一次强制失败、24 项输入拒绝和 3 项旧端口授权检查。250 份对账回执中含 6 次开通失败后的二次对账。只核对原版控制流程、状态投影、动作次序及回执，未安装真实服务、操作主机网络或登录微信。

[管理命令](../workspace/orcalink.go) · [转发状态](../workspace/forwarder.go) · [两类通道对账](../workspace/link_reconcile.go) · [原事件与重启测试](../cmd/station/zones_orcalink_test.go)
