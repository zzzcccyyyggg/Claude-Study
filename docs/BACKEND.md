# 隔离区助手回执与任务状态

[三部分联调](ZONES.md) · [队列](ORCA.md) · [画面提取](SCREEN.md) · [实现](../orca/backend.go) · [参数测试](../orca/backend_test.go)

通信区从助手后端的 JSON 回执判断下一步。一个回合可以先收到“已送达”，稍后才出现完整答复。`scripts/zones.py` 以合成回执走完这条路径，用两份真实的测试文件核对算力结果。程序不会调用外部终端。自动助手模式会将[参数计划](ORCA-CLI.md)交给[独立的本地进程](WORKERS.md)核对，并接收合成帧。

## 输入格式

在 `-offline-zones` 中通过 `message` 或 `observe` 得到 `forward` 后，使用其 `id`。`backend.kind` 对应本次输入，`state.next` 指示下一步要提供的回执。除 `open` 外，`envelope` 均为 JSON 对象。下列片段假设当前线程为 `ext-codex`，且已将请求编号换成实际值。

```jsonl
{"op":"backend","id":"请求编号","backend":{"kind":"open"}}
{"op":"backend","id":"请求编号","backend":{"kind":"list","envelope":{"ok":true,"result":{"terminals":[{"handle":"term_demo","paneTitle":"ext-codex"}]}}}}
{"op":"backend","id":"请求编号","backend":{"kind":"before","handle":"term_demo","envelope":{"ok":true,"result":{"terminal":{"source":"screen","tail":["› Ask Codex to do anything","90% context left"]}}}}}
{"op":"backend","id":"请求编号","backend":{"kind":"idle","handle":"term_demo","envelope":{"ok":true,"result":{"wait":{"satisfied":true}}}}}
{"op":"backend","id":"请求编号","backend":{"kind":"send","handle":"term_demo","envelope":{"ok":true,"result":{"send":{"accepted":true,"prompt":{"stages":["turn_started"]}}}}}}
```

若业务需要算力任务，确认送达后、开始等待前，可以由隔离区提交一次 `{"op":"compute","id":"请求编号","task":"自检"}`。返回当前站点和实际任务结果。这里的单任务限制属于本地联调设计。继续输入等候结果和新屏幕。

```jsonl
{"op":"backend","id":"请求编号","backend":{"kind":"wait","handle":"term_demo","envelope":{"ok":true,"result":{"wait":{"satisfied":true}}}}}
{"op":"backend","id":"请求编号","backend":{"kind":"after","handle":"term_demo","envelope":{"ok":true,"result":{"terminal":{"source":"screen","tail":["• 已完成。","─ Worked for 3s","› Ask Codex to do anything","90% context left"]}}}}}
{"op":"peek"}
```

## 哪些状态会阻止重发

| 状态 | 处理规则 |
| --- | --- |
| 终端选择 | `own` 优先使用本会话记住的终端，随后匹配唯一的精确标题。`attach` 只使用标题唯一匹配的在线项。一个句柄不能同时归属两个会话 |
| 创建回执 | `create` 在三层嵌套内查找有效句柄，缺少结果时 `relist` 只接受一个新增的同标题终端。创建间隔至少 600 秒 |
| 启动中 | 新终端在 90 秒内可每隔 2 秒复查。人工提示保留给操作者处理 |
| 已收下 | `turn_started` 表示已开始。旧后端缺少阶段能力时按送达处理。没有开始证据且有重试编号时，必须原样提供编号 |
| 发送不确定 | 按 `state.delay` 用 `advance` 推进时钟。在下一次 `open` 与 `send` 中都提供 `retry`。更换编号或句柄会被拒绝 |
| 等待中 | 服务端普通超时只继续等候。运行时不可达时用 `probe` 检查读取能力。等待人工确认时按 10 秒间隔复查，相同原因只提示一次 |
| 提取 | 核对屏幕来源与句柄。空结果在前 30 秒内每 3 秒复查。提取后再按敏感信息规则拦截 |
| 停止或撤权 | 每次输入都重新检查联系人和工作区，已经移除或完成的请求不接受迟到回执 |

[回执解析](../orca/client.go)只解释字段，[队列](../orca/delivery.go)负责派发与重试。测试使用虚拟时间，`advance` 不会让程序真实休眠。未连接原版运行服务，创建、投递、等待、取屏等数据由离线输入提供。不会自动接受权限请求，也不会替用户按键。
