# 隔离区离线助手

面板和三区命令使用独立的[模拟终端进程](WORKERS.md)。[参数生成](ORCA-CLI.md)与回执生成可分别测试。下文的 `Fixture` 用于进程内测试、子进程内生成单帧以及重放旧记录。

在仓库根目录运行以下命令。需要 Python 3.10+ 和 Go 1.26+，只用标准库。

```sh
python scripts/assistant.py
```

脚本在临时目录构建并运行站端，通过匿名管道交互。合成的微信整屏提供一条自检请求，站端执行固定任务，随后进程正常退出。第二个站端进程读回同一份本地记录，拒绝重复自检，用原结果完成助手回合，再核对合成的左右消息和回执。后续回合验证大写模型选项、同一会话复用终端以及关闭失败后的换代。

助手只接收调用方给出的文字或当前请求的站端结果。终端清单、画面和确认结果均在内存中合成。没有模型调用、终端进程、真实微信或外部网络连接。模型选项只影响本地记录和模拟终端的生命周期。

## 最短交互

默认预置环境下，向 `station -offline-zones` 逐行写入 JSON。若要跨进程恢复，请改用 `station -offline-zones-store` 并指定一个独立的临时目录。下面的 `<请求编号>` 需要换成首行响应中的 `id`。

```jsonl
{"op":"message","message":{"id":"demo-one","side":"L","title":"主控","text":"@codex 请做一次本地自检"}}
{"op":"assistant","assistant":{}}
{"op":"assistant-status"}
{"op":"compute","id":"<请求编号>","task":"自检"}
{"op":"assistant","id":"<请求编号>","assistant":{"use_result":true}}
{"op":"dispatch-peek"}
```

- 不给 `id` 时，空的 `assistant` 会依次派发可用目标的队首，返回 `items`。每个目标最多派发一条。已有回合在等待时不会重发。也可在 `bridge-tick` 的 `tick` 内加 `"dispatch":true`，从 `assistants` 读取当轮派发结果。
- `assistant-status` 可查看请求编号、目标和队列位置。等待[站端任务](JOBS.md)时，`next` 为 `wait-station`，同时列出站点、编号、任务名和上次提交或取消的回执状态 `receipt_state`。查看最新状态用 `jobs`。可推进的队首还显示 `next`、`delay`、`can_compute` 和 `has_result`。只有 `can_compute` 为真才能运行一次固定任务。使用 `use_result` 时，同一请求必须已有结果，且不能附带其他观测。
- 若已收到一段要模拟的回答，可直接向队首提交 `{"op":"assistant","id":"<请求编号>","assistant":{"answer":"这是合成答复。"}}`。这可以从首次派发一直推进到回答完成。既有屏幕解析器仍会去除工具记录、状态行和回显，识别人工确认提示，暂缓包含敏感信息的答复。最终文字可能与输入有差别。
- 已派发请求接受 `{"busy":true}` 或空观测，均保持等待。也可以提交 `{"blocked":"agent-approval-prompt"}` 表示等待人工处理。相同阻塞只提醒一次，站端需等满 10 秒才能再次观察，可以用 `{"op":"advance","seconds":10}` 推进本地时间。时间流逝不会代为同意提示。
- `next` 为 `completed` 表示答复进入待发流程。读取待发内容与确认送达是两个独立步骤。脚本演示了从 `dispatch-peek` 取到各段后，用合成前后画面调用 `verify-delivery`，并检查重复确认遭拒。

同一请求只能选模拟助手或手填 `backend` 观察中的一种。重启使用同一份站端记录，按事件顺序重建合成句柄。只还原队列快照不会恢复模拟终端。

## Go 侧约定

`var f orca.Fixture` 可直接使用。每个串行的 `orca.Backend` 事件循环持有同一个实例。使用当前队首的 `Receipt`，通过 `Backend.Next` 获取所需的帧，再把生成的帧交回 `Backend.Step`。两步共享调用方的本地时间。

```go
need, err := backend.Next(q, item.ID, turn, now)
if err != nil {
    return orca.Transition{}, err
}
frame, err := f.Frame(now, item, need, spec)
if err != nil {
    return orca.Transition{}, err
}
return backend.Step(q, now, item.ID, turn, frame)
```

`AssistantInput.Validate()` 在生成帧前检查输入。非空 `answer`、`busy:true`、非空 `blocked` 互斥。原因词符合 `^[a-z][a-z0-9_-]{0,63}$`。回答最多 1 MiB，要求 UTF-8 且无 NUL，并为 2 MiB 的观察报文预留 JSON 转义、分行和画面开销。延迟未结束时返回 `ErrNotReady`。可在开始回合前调用校验，错误输入不会分配句柄。

| 阶段 | 生成的观察 |
| --- | --- |
| `open`、`list`、`create`、`relist` | 进入队首，列出本会话的终端，按需分配唯一句柄。模拟创建没有返回句柄时，重新列举可见新句柄。 |
| `before`、`idle`、`send` | 依 Claude 或 Codex 给出界面特征、发送前的空闲状态和已接收的 `turn_started`。有原重试编号时原样带回。 |
| `wait`、`probe` | 非空白回答才会让等待满足。不可达之后的补查只给出当前终端画面，仍由现有后端决策。 |
| `after` | 传与 `wait` 相同的答复。画面取提问首个非空行的前 40 个规范化字符作回显定位，添加助手标记及分行正文。没有正文时拒绝合成结束画面。 |

`Fixture` 只保存路由和句柄，不保存往轮问题、答复或滚屏。它只接受本实例生成的句柄。同一标题的不同工作区或不同助手分别归属各自的会话。模拟更换模型时，对同一会话同时调用 `f.Relaunch(session, closed)` 与 `backend.Relaunch(session, closed)`。当 `closed` 为假时，旧句柄仍出现在清单中，后端排除旧句柄，重新创建。该行为只复现列表选择与观察报文，不衡量真实终端启动速度或模型可用性。

```sh
go test -run TestFixture -count=3 -shuffle=on ./orca
go vet ./orca
```

## 完整的 12 步自检

从预置环境启动全新的 `station -offline-zones` 进程后，可复制以下 12 行。这里用固定编号串联整屏观察、派发、回执、任务和结果确认。已有会话需要使用实际返回的编号。查看第 4 行输出的 `assistants`，第 9 行应在同一终端完成答复，最后应显示 `pending=0` 和 `notices=0`。

```jsonl
{"op":"bridge-tick","tick":{"screen":{"title":"主控","rows":[{"side":"L","text":"此前的对话"}]}}}
{"op":"bridge-tick","tick":{"screen":{"title":"项目组(3)","group":true,"rows":[]}}}
{"op":"bridge-tick","tick":{"unread":["主控"]}}
{"op":"bridge-tick","tick":{"dispatch":true,"screen":{"title":"主控","rows":[{"side":"L","text":"此前的对话"},{"side":"L","text":"请做一次本地自检"}]}}}
{"op":"assistant-status"}
{"op":"dispatch-peek"}
{"op":"bridge-tick","tick":{"elapsed_ms":2000,"receipt":{"id":"notice-req-000000000002-1","index":0,"evidence":{"title":"主控","before":[{"side":"L","text":"请做一次本地自检"}],"checks":[{"after":[{"side":"L","text":"请做一次本地自检"},{"side":"R","text":"[claude] 已开始处理"}]}]}}}}
{"op":"compute","id":"req-000000000002","task":"自检"}
{"op":"assistant","id":"req-000000000002","assistant":{"use_result":true}}
{"op":"dispatch-peek"}
{"op":"bridge-tick","tick":{"elapsed_ms":2000,"receipt":{"id":"out-000000000003","index":0,"evidence":{"title":"主控","before":[{"side":"R","text":"[claude] 已开始处理"}],"checks":[{"after":[{"side":"R","text":"[claude] 已开始处理"},{"side":"R","text":"[claude] 算力站自检已完成。"}]}]}}}}
{"op":"status"}
```

运行期选择随持久会话冷启动复位，已经提交的请求保留接收时的模型选项。当前线程有任务时不能更换模型，同一屏内较早的请求也会阻止后面的切换。详情见[私聊模型](MODEL.md)和[终端替换](RELAUNCH.md)。等待人工确认时不会发起计算，也不会代为批准。

[联调测试](../cmd/station/zones_assistant_test.go)还检查一个私聊的两条消息和另外两个会话同时排队、移除排队中的群成员后保留其他人的回合、撤销整个群后拒绝复用旧终端。
