# 一轮微信通信怎样连接三个分区

[从头运行](../scripts/cycle.py) · [操作总览](ZONES.md) · [调度与确认](DELIVERY.md) · [测试](../cmd/station/zones_cycle_test.go)

在仓库根目录执行 `python scripts/cycle.py`。脚本编译站端、建立临时会话，提供两段历史对话和一条新请求。它确认入队回执后调用隔离区的固定自检任务，核对算力站编号与执行记录，在最终答复尚未确认时重启进程。预期完成 35 次交互。任务只执行一次，重启后能继续确认同一份答复。

[空名单、工作区连接与恢复](BRIDGE-CONNECTION.md)给出了可选的 `tick.connection` 输入和离线脚本。未提供这一输入的旧会话继续使用原来的配属检查。

## 最小输入

运行 `go run ./cmd/station -offline-zones`，把下面每行作为一条独立请求输入。时间由请求推进，等待不会改变会话时间。

```jsonl
{"op":"bridge-tick","tick":{"screen":{"title":"主控","rows":[{"side":"L","text":"此前的对话"}]}}}
{"op":"bridge-tick","tick":{"screen":{"title":"项目组(3)","group":true,"rows":[]}}}
{"op":"bridge-tick","tick":{"unread":["主控"]}}
{"op":"bridge-tick","tick":{"screen":{"title":"主控","rows":[{"side":"L","text":"此前的对话"},{"side":"L","text":"请做一次本地自检"}]}}}
{"op":"bridge-tick","tick":{"elapsed_ms":10000}}
{"op":"bridge-status"}
{"op":"dispatch-peek"}
```

前两轮记录初始画面。第三轮应得到 `switch-unread`，下一轮才按确认过的标题接收消息。新请求出现在 `items`，只取其中 `action=forward` 的 `id` 交给 `act` 或 [backend](BACKEND.md)。文字内容本身不能启动算力任务。`dispatch-peek` 返回投递编号，和任务编号各自独立。使用 `tick.receipt` 逐段提供观察，或使用已有的 `drain`。完整输入构造见脚本里的 `deliver`。

### 继续运行上述全新会话

下面的编号只适用于刚启动的预置环境和上面的七行输入。依次确认回执、执行固定自检、读取答复，再用右侧新增气泡作交付证据。最后的 `pending` 和 `notices` 都应为 0。复用已有会话时请读取实际返回值，避免硬编码编号。

```jsonl
{"op":"bridge-tick","tick":{"elapsed_ms":2000,"receipt":{"id":"notice-req-000000000002-1","index":0,"evidence":{"title":"主控","before":[{"side":"L","text":"请做一次本地自检"}],"checks":[{"after":[{"side":"L","text":"请做一次本地自检"},{"side":"R","text":"[claude] 已开始处理"}]}]}}}}
{"op":"act","id":"req-000000000002","task":"自检"}
{"op":"dispatch-peek"}
{"op":"bridge-tick","tick":{"elapsed_ms":2000,"receipt":{"id":"out-000000000003","index":0,"evidence":{"title":"主控","before":[{"side":"R","text":"[claude] 已开始处理"}],"checks":[{"after":[{"side":"R","text":"[claude] 已开始处理"},{"side":"R","text":"[claude] 算力站自检已完成。"}]}]}}}}
{"op":"status"}
```

## 观察输入

| 字段 | 用法 |
|---|---|
| `elapsed_ms` | 这一轮前推进 0 到 3,600,000 毫秒。`advance` 会额外触发一次独立批处理，不用于模拟画面尚未读完的等待 |
| `screen` | 给出 `title`、`group`、`rows`。左侧消息用 `side=L`，右侧用 `R`。群消息还要提供 `sender`。不传行级标题和 ID。支持与消息入口相同的附件、识别字和复制证据 |
| `panel` | 代替 `screen` 输入 [PNG 和文字框](BUBBLES.md)。比较画面采样和调用者提供的文字框。两种输入都走同一个历史对齐和处理中断保护 |
| `unread`、`mentions` | 私聊未读和群提及的候选名。也可用 `list` 的 `png` 和 `lines` 从合成会话列表提取，两种方式互斥 |
| `failed` | 此轮无法切换的会话名称。被要求 `prime` 时提供目标的初始画面，或明确报告切换失败。收到未读提示不等于已经打开了目标 |
| `moving`、`moved` | 前者表示半秒内第二次观察仍有变化，后者表示人正在使用鼠标。系统返回等待时间，不读取真实鼠标 |
| `window` | 准备窗口时采纳 `ok`、`no-window`、`logged-out`、`needs-calibration`、`wrong-chat`。未传视为正常 |
| `fault` | `loop` 模拟故障和退避。`snapshot` 表示批次检查时没有可用的图像 |
| `receipt` | 传已展示的 `id`、从 0 开始的 `index` 和 `evidence`。每轮至多确认一段。仅在确认发出、对象匹配且新增内容全在右侧时更新发送后的历史 |
| `free_mb` | 本轮提供的剩余容量。省略即未知。[清理与告警](HOUSEKEEPING.md)只处理本次[通信区临时存档](ARCHIVES.md)，不扫描主机目录 |

## 状态和故障

- [会话选择](VISITS.md)与[循环时序](CYCLE.md)按通信区分别保存。没有画面时可检查通知或推进计时，不建立空白历史。切换到另一个群后等待下一轮复核标题。群失去对齐时只判断没有见过的左侧气泡，必要时提醒首位私聊联系人。
- `bridge-status` 返回最近一次状态快照。状态变化时立即更新，稳定运行时每 10 秒更新。列表以序号和目标名计数，不包含联系人姓名、正文或路径。面板可只读查看。未启动轮询时返回 `starting`，时间戳为 0。
- 断联期间不把消息交给工作区。恢复检查通过后只通知曾收到断线说明且仍获授权的对象，请其重发。退出码描述模拟循环，下一轮重建调度器。退出不会关闭整个 JSONL 进程。
- 使用 `-offline-zones-store` 时，稳定读取前保存合成画面和当前气泡位置。若此时中断，重启恢复此前处理的部分，对结果不明的气泡提醒重发，保留后续内容供下一轮处理。敏感文本检查同样覆盖嵌套输入。持久化会保存合成消息，请只使用测试材料。

## 验证范围

选择、计时和存档规则分别对照参考行为。贯穿三个分区的测试使用合成事件、固定本地任务和显式送达证据。真实客户端的焦点、桌面采集、剪贴板、通知来源、在线智能体和真实跨机部署仍未验证。离线会话的大小和失败文字保留上限见[投递说明](DELIVERY.md)。
