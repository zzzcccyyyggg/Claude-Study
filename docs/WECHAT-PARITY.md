# 微信桥的离线复核

本轮对照以仓库内的[微信桥原始明文](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/)为准。所有输入均为合成数据。测试没有启动微信、连接账号、截取真实屏幕或操作生产目录。

单独运行 `wxbridge` 时，见[模式交接与空名单等待](WECHAT-WATCH-MODE.md)。这部分使用独立的存储与控制目录，核对模式序号、暂停标记和当前名单。另有[群聊自检](PANEL-GROUP-TRIAL.md)，在面板核对点名、回执与中途换站。

## 复跑跨语言对照

在仓库根目录运行下列命令。若 Go 不在 PATH 中，可给脚本追加 `--go` 和本机 Go 可执行文件的完整路径。

```text
python -I -B scripts/wechat_source_compare.py
```

[对照脚本](../scripts/wechat_source_compare.py)先按[归档清单](ORIGINAL-DEPLOYMENT-ARCHIVE.md)检查十一个源文件的长度和 SHA-256，再从 AST 中只提取指定的函数、方法和常量。脚本不会导入整个原版模块。它通过标准输入向 [Go 适配器](../wxbridge/testdata/source_compare/main.go)提供同一批样本，关闭 Go 模块下载。出现缺项、差异或归档校验失败时，进程返回非零退出码。

| 对照项 | 样本数 | 原版函数 | Go 核对内容 |
|---|---:|---|---|
| 名单 | 18 | [parse_contacts 与 parse_groups](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L205) | 私聊显示名、群名、成员、小号、智能体、模型、强度和名单错误标志 |
| 文本取舍 | 18 | [decide](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/decide.py#L35) | 重试、采用的来源、正文、是否自动转发 |
| 群聊动作 | 15 | [group_incoming](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/gate.py#L141) | 忽略理由、重试、回复、发话人和去除点名后的正文。待确认消息通过合成主控的 `/确认` 取回实际正文 |
| 交互确认 | 11 | [confirmed](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L619) | 空输入、大小写、空白和中文答复 |
| 状态时效 | 8 | [fresh_status](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L667) | 90 秒边界、启动时间下限和时间戳类型 |
| 助手交接 | 37 | [submit 与 collect](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/backend.py#L186) | [模拟队列](../wxbridge/testdata/source_compare/backend.go)的发送参数、接收确认、重试编号、等待、探测和答复正文 |
| 发送前丢弃 | 3 | [_drain_one 的两个提前返回分支](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L1035) | 待发编号、`send-dropped` 提示、`no-recipient` 或 `not-listed` 原因 |
| 重启后核实回执 | 14 | [Dispatcher.step 与 _submit](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L291) | 已保存的句柄与编号、参数顺序、退避时间、送达画面和故障终态 |

本轮实测 `checked=124`，`differences=[]`。群聊对照向原版判定函数提供已经取得的复制结果。重定位、复制计时、文件收取、暂停标记和从目录实际恢复均由下述 Go 测试另行验证。

助手对照直接执行原版的 [for_agent](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/attach.py#L37)、[回执解读](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/orca_client.py#L135)和[正文提取](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/screen_diff.py#L157)。双方使用同一组合成屏幕和固定回执。Python 的客户端调用只消费预置回执，Go 只生成参数列表。双方逐项核对读取、等待和发送顺序、超时值、收到的回执、3 秒空屏重读、10 秒确认等待、30 秒空屏界限与最终答复。测试预设了已归属的终端标识，未执行终端创建、真实命令或外部连接。调度层的提示去重和两次提交之间的退避时长不计入这 37 组对照。

另外 14 组从内存中的 `sending` 队首开始，向原版 [`_load_agents` 和 `_own`](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/backend.py#L50)提供合成 `agents.json`、终端列表与固定时钟。双方各执行一次调度，核对原编号是否保留、是否记录 `before`、下一次可处理的间隔及停止原因。样本覆盖 Codex、Claude、别名、200 字编号、句柄已换、连接断开、进程退出、拒绝、编号过期与等待确认。原版的队列落盘和通知写入由内存替身接收。

## 有原版依据的行为

- [run.py 的名单处理](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L239)只对配置里的群成员和小号昵称去掉前导 `@` 或 `＠`。管理名单保留原文。实际发送者、私聊联系人和群标题沿用原匹配规则。去前缀后为空或出现重复成员的群名单不能取得授权。
- [bridge.py 的复制与重取](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L698)允许第二次复制返回文字。首份复制为空时，可在同一气泡上提供 `retry_copy`。合成时钟对普通文字和带文字的群消息推进 1 秒，对私聊媒体推进 1.5 秒。调用方负责提供同一气泡的重取结果。桥接仍核对会话、发送者和 OCR。私聊媒体两次均未取得时返回未取到提示。
- [bubbles.py 的像素占位](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bubbles.py#L308)保留在画面历史里用于去重。没有 OCR 行的私聊块即使复制到文字也先请求确认，提示展示实际文字。群聊直接忽略无字图片。附件说明沿用[原版批次时限](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/attach.py#L22)，首次可见时间可跨重试保留，命令和确认时效仍使用当前时间。
- [入口开关](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge#L83)关闭时，`pause`、`start`、`diag` 和 `calibrate` 在处理输入前返回 3。[暂停命令](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L632)采用 `pause` 文件的存在状态，兼容既有离线 `pause.json`。`pause --here` 仅在明确确认后切换，`on` 和 `off` 可重复执行。`status` 的错聊提示只列有效且启用的私聊联系人。`worktree` 复用[原版选择器规则](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/orca_client.py#L38)，并保留离线工具原有的 `..` 限制。

## 历史与队列归属

队列原文与助手实际接收的文字分开保存。新版按已绑定的引擎处理路径前的 `@`，使用保存的 `before.text` 排除问题回显。旧快照保留已记录的原文，不能凭相同终端名替换其他请求。[快照与回放测试](../cmd/station/zones_submitted_text_test.go)覆盖旧版读取、新版导出、别名引擎及篡改拒绝。详见[助手交接](ORCA.md)。

v36 支持从[会话目录](BRIDGE-FILES.md)恢复带 `retry` 的 `sending` 队首。导入只保留合成句柄和编号。下一轮派发按 `open → list → before → send` 核实，最后一步始终带 `--retry-request` 和原编号。得到同一编号的确认后转为 `sent`，再次恢复从 `wait` 继续。无编号的中断沿用原提示。v35 和更早版本继续拒绝带编号的原生队列。队列没有另设 24 小时上限。

离线恢复对归属有额外限制。[队列恢复测试](../cmd/station/zones_native_retry_test.go)检查群内发话人和正文署名、目标引擎、工作树、句柄、初次确认标记，以及普通导出和带历史的主机备份。[合成回执测试](../orca/saved_retry_test.go)拒绝错号、缺号和错误标题。原版[暂时失败分支](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L339)在返回值没有编号时会重新排队。离线版遇到这种超时仍保留已知编号，退避后只核实同一请求。这些保护单独由 Go 测试覆盖，不计入 14 组跨语言对照。

### 群聊请求的发话人

[原版群聊入口](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L779)只处理对方发来的气泡，要求能在名单中找到发话人。未署名的系统提示、无字图片和文件卡片不会进入助手队列。[群消息判定](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/gate.py#L141)会过滤整条只有[位置等占位符](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/sanitize.py#L36)的消息。正常正文里包含 `[位置]` 仍可以转交。

直接转交时，[原版写入](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L844)的 `text` 为「发话人：正文」，`sender` 为名单中的同一人。只读到 OCR 时，[主控确认](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L884)后沿用待确认记录里的两项内容。[收取答复](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L384)会用 `sender` 标出答复对象。

v36 导入群聊的 `queued`、`sending` 和 `sent` 请求时逐条核对这两项及当前名单。即使甲和乙都在群里，也不能把「甲：请核对」恢复成乙的请求。私聊允许无署名正文。

旧版历史及带历史的主机备份保留原回执。升级后，署名冲突的旧请求不能继续提交、发送关联提示或答复，也不能脱离历史单独导出。主控用 `/停 群名` 清除排队请求后，与之关联的错误署名提示仍被拦下。其他会话仍能投递。[群聊队列测试](../cmd/station/zones_native_sender_test.go)覆盖普通文字、主控确认、非队首、重建索引、重启、旧回执、取消和私聊，不计入 124 组跨语言对照。

### 三段答复与附件续发

[原版 reply.split](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/reply.py#L64)允许最多三段正文。[Dispatcher.answer](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L421)先逐段写入待发队列，再通知附件处理流程。离线目录的 [partial_replies 索引](../cmd/station/zones_native_partial.go)在首次展示后、首段尚未送达时也能绑定三段正文。附件或领取提示排在正文后面，单独占一行。

[三段附件测试](../cmd/station/zones_native_partial_test.go)从未展示的完整答复开始，分别检查自动附送和手动领取。首次展示后导出包含三段正文及两个附件或提示。确认首段、等待节流结束并重启后，剩余两段保持原编号和顺序。每段送达后再恢复主机，旧确认不能删除下一段。调换附件、错序、缺段、更改收件人、计数错误和第四段均拒绝。此项由 Go 测试验证，未计入 124 组对照。

[原版 Outbox.put](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L82)允许答复替换同一收件人、同一目标尚未发出的确认。新任务的确认不能反向移除已写入的答复。离线站端的通知队列有 256 条上限。v36 保护已导入的答复和带目标的原生文字。队列全满且没有可替换的通知时，任务仍入队，未加入待发队列的提前确认不会标为已登记。若助手确认时已有空位，可以追加一条正常回执。[队列容量测试](../cmd/station/zones_reply_delivery_test.go)核对原生无类型文字、显式答复、重启后的分段顺序，以及 v35 历史兼容。

### 重启后复核可能重复的答复

[原版 _collect](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L379)先在 `turns.json` 记下结束时间，再将答复逐段写进 `sendq.json`，最后从 `queue/<目标>.json` 移除请求。若写入答复后、删除请求前中断，重启时仍可能再次收取。[请求编号](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L186)和[待发编号](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L82)分别生成。答复首段可能继承同一收件人、同一目标的未发确认时间。确认已发时没有这份时间记录。[超长或拦截答复的存档名](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L407)只用请求编号的前六位。

离线站端可在恢复后、收取答复前发起只读查询。

```json
{"op":"assistant-status","mode":"review"}
```

下面的合成样例有一个值得复核的请求。

```json
{"action":"assistant-status","mode":"review","items":[{"id":"req-000000000002","thread":"ext-codex","agent":"codex","reason":"possible-repeat","same_route_rows":1}]}
```

- [查询](../cmd/station/zones_collect.go)沿用现有会话和文件权限。仅列出从目录恢复、仍在 `sent` 队首的合成请求，要求[同一会话和线程的最近一轮](../orca/activity.go)已经结束，且开始时间与请求的 `sentAt` 一致。不输出正文、联系人、群成员、终端句柄或收取凭据。
- `same_route_rows` 统计同一会话、目标和发话人名下尚未关联请求的候选文字行。三段答复可占三行。确认提示、附件和已绑定的附件续发记录不计入。其他请求也能在这条会话里留下文字。
- `possible-repeat` 只提示中断可能发生的位置。原版在写第一段之前、收取失败时也会记录结束时间。行数为零时，答复可能尚未写入或已经离开发件箱。缺少对应的回合记录时返回空列表，也无法排除重复。查询不会修改队列、确认送达、暂停收取或新增历史。遇到不确定的记录可先保留[含历史备份](HOST-FILES.md)，不能只凭相同正文删掉答复。

#### 两次不同中断留下相同记录

[内存对照脚本](../scripts/wechat_reply_window.py)从已核验的明文中提取调度、分段和发件箱函数，注入固定回执、编号和时钟。它比较两条轨迹。

1. 上一条答复已从发件箱移除。本轮答复已写入，原请求尚未移除。
2. 上一条同文答复仍在发件箱。本轮只记下结束时间，还没有写入新答复。这里模拟[唤醒处理线程后、写入提前确认前](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L198)接收线程暂时停下。

私聊和群聊各测单段、三段两种答复。无确认时间的样例采用递增时钟，携带提前确认时间的样例使用固定时刻。两条轨迹选用相同的可见待发编号，每条轨迹内部的编号均不重复。实测 8 对、16 条轨迹，每对的请求队列、发件箱和回合记录均逐字节相同。该反例只比较这三个文件，不代表整个目录相同，也不计入 124 组跨语言对照。

```text
python scripts/wechat_reply_window.py
python scripts/assistant_review.py
go test -count=1 ./orca -run "^TestNativeTurns"
go test -count=1 ./cmd/station -run "^TestBridgeReview"
```

[站端验收测试](../cmd/station/zones_collect_review_test.go)检查查询前后的队列、导出文件、时间和历史，覆盖普通目录、主机备份、撤销权限、私聊和群聊。以 `9432744` 的 v36 代码取得默认状态、收取状态及五条回执摘要，核实查询前后原有投递顺序不变，两条相同文字仍可分别确认。

[第 81 组离线验收](../scripts/assistant_review.py)将每对轨迹共同产生的三份数据连同合成名单导入站端。实测 192 次交互、24 个会话。查询前后目录内容一致，导出后重新导入，逐段确认只会减少候选行数。所有待发文字确认后再重启，原请求仍可复核。该脚本没有收取可能重复的答复。

[第 82 组](ASSISTANT-REVIEW.md#待发正文连续失败)复现普通正文连续两次失败后的留存和一次提示。8 组配对测试共 104 次交互、24 个会话。另 8 组写入异常通过[未送达存档同名冲突](WECHAT-ARCHIVE-COLLISION.md)复现。无历史模式核对原版的最终提示，有历史模式额外验证提交与回滚。这里的结果独立于原有 124 组对照。

### 已撤销收件人的待发文字

[原版 _drain_one](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L1035)在切换会话前检查明确收件人。收件人被移除时，原版丢弃该条并记下 `send-dropped`。即使只剩一位联系人，也不会转发给他。[固定槽号表](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L296)可以保留已经撤下的私聊名和群名。

v36 在导入无索引的原生 `sendq.json` 时处理这类旧文字。收件人须已离开完整名单，且原名恰好出现在 `peers.json` 和 `group-slots.json` 其中一张表里。导入跳过该条并记录 `send-dropped`，保留其余消息的顺序和编号，不占发送间隔。多会话下缺少收件人的旧文字同样记录提示。旧名重新加入时，已经跳过的文字不会重新出现。暂时停用的通道、未知姓名、两张表都出现的姓名、带索引的错配、附件和领取提示仍按原校验拒绝。

对照脚本的 `drops` 组含两条已撤销收件人和一条无收件人输入。它只编译原版 `_drain_one` 的收件人赋值和两个提前返回分支，使用内存队列记录被移除的编号。访问界面及后续发送代码均未编译。Go 侧与站端共用 [RecipientProblem](../wxbridge/slots.go) 和 [DrainPacer.Step](../wxbridge/drain.go)。[槽号测试](../wxbridge/slots_test.go)和[待发目录测试](../cmd/station/zones_native_unaddressed_test.go)另行覆盖名单变化、只剩一个联系人、旧群名转为私聊名、目录往返、主机备份与 v35 回放。

### 历史名单与复制回放

[复制回放测试](../cmd/station/zones_copy_evidence_test.go)、[群聊回放测试](../cmd/station/zones_group_names_test.go)和[助手回放测试](../cmd/station/zones_submitted_text_test.go)固定了从 `f605049` 的 v34 代码实际取得的十条合成回执摘要。v35 沿用旧记录的判定，拒绝回退记录版本，也拒绝把新版首次空复制证据标成旧版本。

旧名单里的字面量 `@张三` 在原历史和带历史的备份中仍属于原发送者。重新安装名单时，系统分别按旧规则和新规则检查归属，撤销失效任务与通知，保留其他成员的请求。若旧名单按新规则会改变身份，独立原生目录缺少恢复旧解释的版本信息，此时不能单独导出。保留历史的备份可正常恢复。安装新名单完成归属核对后，独立导出恢复可用。

```text
go test -count=1 ./workspace ./wxbridge ./cmd/wxbridge
go test -count=1 ./orca -skip "^Test(CLIProcess|WorktreeProcessCopy)"
go test -count=1 ./cmd/station -run "^Test(ZoneGroupNames|ZoneMedia|ZoneRoster|HostContacts|HostRefresh|HostFiles|OCRRevision|ReplyDelivery|ZonesControl|ZoneSubmittedText|Native|CompletedGuard|BridgeCollect|AssistantRoundTrip|AssistantProcess)"
go vet ./workspace ./wxbridge ./cmd/wxbridge ./orca ./cmd/station ./wxbridge/testdata/source_compare
```

上述结果限于列出的样本与离线模拟。CLI 使用带本地索引的离线状态目录。`start` 和 `watch` 只模拟一轮看守。图像测试读取生成的像素与指定 OCR 行，未测真实客户端的菜单定位、剪贴板、登录状态或实际送达。

## 原答复、显示正文和最终收件人

[8 组补充对照](WECHAT-ANSWER.md)核对清理过程行前后的附件选择、模型提示和排队或等待消息。单独统计，不并入前面的 124 组。第 83 组实跑[二号站明细迁移](WECHAT-ANSWER.md#第-83-组明细复核)，把文件暂存、收件权限和最终确认连在一起。另在断网 Linux 中复测了[正文写到一半失败](WECHAT-ARCHIVE-COLLISION.md#部分写入失败)。均使用合成数据。

第 84 组运行[群自检和两次迁移](WECHAT-GROUP-WAITING.md#第-84-组群任务)。主控提示和原群答复分开确认。用两份撤权副本核对旧消息不会改投。

[第 85 组](WORKSPACE-FILES-DELIVERY.md)核对私聊、工作区配属及最终 ZIP。另在[写入期间中止测试进程](WECHAT-SESSION-INTERRUPT.md)，分别检查改名前的收件重试和确认已提交但答复尚未写出。

[第 86 组](PC-JOBS-DETAILS.md#第-86-组查单)将同站两个任务的说明限定在原回合。[第 87 组](WECHAT-ALIGNMENT.md)对照失去对齐的私聊，验证提醒内容、最近问题和上次收件时间。

[第 88 组](WECHAT-CONFIRMATION-CLOCK.md)独立核对首次出现和稳定读屏的时间。确认请求的生效和过期均以实际处理该请求的时间判定，附件合批仍使用原到达时间。

[第 89 组](WECHAT-CONFIRMATION-CLOCK.md)用原函数对照群成员限流。消息首次露出与稳定读屏相差几秒时，按处理时刻决定能否接收。只有拒收时才单独判断是否提醒。

[第 90 组](WECHAT-CONFIRMATION-CLOCK.md)复测私聊无法识别文字时的提醒，稳定读屏后检查是否已经满一分钟，同一画面不重复处理。

[第 92 组](WECHAT-UNSENT-NOTICES.md)核对私聊缺件消息两次无法发送时的原文存档与授权变化。另有五组独立对照，包括一次缺件失败和四种收件计时。它们单列，不并入 124 组汇总。

[第 94 组](WECHAT-MODEL-HINTS.md)分别核对群答复和主控提示的归属、普通迁移、失败存档与模型切换时间。另有 `scripts/wechat_model_hints.py` 的 5 组明文对照，其中一组为群提示，其余四组为切换模型前后的状态。这 5 组也单列。

[第 96 组](PANEL-COMM-CREATE.md)分别核对原始名单与实际生效的渠道。仅群聊时会回复原群，模型提示不发给已停用的私聊。另用[旧群接收标记](WECHAT-GROUP-RESTART.md)和[写入空间不足](WECHAT-SESSION-ENOSPC.md)验证重开，它们独立于明文函数样例。
