# 离线微信看守的模式请求、当前名单与等待提示

独立的 `wxbridge` 入口现在会在一次有效的看守轮次中读取管理端的 `mode.json`。过去控制目录已经写入 `{"mode":"manual","seq":0}` 时，运行 `watch --once` 后再查 `pause status` 仍显示“运行中”。相同的合成输入现在会显示“已暂停（人工模式）”。用户随后执行 `pause off` 后，旧请求不会再次切回人工模式。

## 复测方式

在源码根目录运行以下测试。它们在临时目录中使用[现有控制文件写入器](../wxbridge/mode_tree.go#L102)生成合成请求，并通过命令入口读取和重开离线状态。测试不启动客户端、后台服务或外部助手。

```powershell
go test -count=1 -run '^Test(WatchMode|WatchStatus|StoreMode)' ./cmd/wxbridge ./wxbridge
```

手工复测时，`WXBRIDGE_CONTROL_DIR` 指向专用的离线控制目录，`--home` 或 `WXBRIDGE_HOME` 显式指定另一个空目录或已经初始化的离线存储。两处均使用绝对路径。Unix 下目录归测试用户且权限为 `0700`，文件归测试用户且权限为 `0600`。请求和回执沿用现有读取上限 4096 字节，序号为非负 64 位有符号整数。

| 操作 | 预期 |
|---|---|
| 控制目录放入 `{"mode":"manual","seq":0}`，只运行 `pause status` | 保持原模式，没有新回执 |
| 运行 `watch --once`，再查 `pause status` | 创建 `pause`，在状态目录的 `modeseq.json` 记录 0 |
| 运行 `pause off`，保留旧请求并重开看守 | 仍为自动模式，回执仍是 0 |
| 改为 `{"mode":"manual","seq":5}` 后重开 | 切回人工模式，序号相同或更小的 `auto` 请求无效 |
| 控制目录已有 `off` 时放入 `{"mode":"auto","seq":6}` | 本轮未消费。移除 `off` 并重开后恢复自动，记录 6 |
| `contacts.json` 中私聊关闭且群列表为空 | 本轮显示“离线名单待更新”，补入有效群后下一轮处理尚未消费的请求 |
| 私聊“甲”有效，群成员同时填入“张三”和“@张三” | 群名单整批停用，私聊“甲”保留。看守仍可应用管理端的新模式请求 |
| 有效的错聊快照指向旧名单，管理端把名单换成“新乙、新甲” | `status` 依次列出“新乙、新甲”。改为仅群后，既不列出私聊姓名，也不显示旧对话标题 |
| 只有过期状态且当前没有可用会话 | `status` 保留“状态停在……分钟前”，另起一行显示名单待更新。补入有效群后再查询，等待提示随即消失 |
| 最近的快照仍为 `running`，但看守已记下 `no-peers`，当前名单也确认没有可用会话 | `status` 显示“离线名单待更新”，不再建议主控发送 `/桥`，原快照保持不变 |

## 原文与实现

[原版看守](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge#L53)在组件开启时才启动工作进程。[控制目录和模式请求](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L431)来自管理端。没有启用的会话时，[启动入口](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L570)进入等待名单变化的分支。[正常轮次](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L387)在检查组件开关后[应用新序号](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L307)，先拨动暂停标记，再保存序号。[本地暂停与恢复](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L632)只调整标记，保留已消费的序号。

[离线入口](../cmd/wxbridge/main.go#L222)沿用默认命令、`watch`、`watch --once` 和 `start` 的单轮模拟。新加的模式和名单读取只在两处目录均显式指定时生效。控制目录只读。未显式指定的系统路径不用于这次新增的模式读取。看守启动提示只说明本轮已运行，可用 `pause status` 核实当前模式。

[持久化](../wxbridge/store_mode.go)在同一存储锁下分别提交暂停标记和回执。[写入失败测试](../wxbridge/store_mode_test.go)让测试句柄的临时文件名与已有记录相撞，实际触发独占创建失败。第一步失败不消费序号，第二步失败时已切换的模式保留，旧序号允许下一轮重试。[入口测试](../cmd/wxbridge/watch_mode_test.go)还覆盖了错误类型、过长请求、同序号重放、停用、名单为空和重新开启。验证范围仅限离线流程，未涉及真实桌面、外部投递或断电恢复。

## 怎样判断当前名单和等待状态

原版 [contacts_text](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L184) 从控制目录读取名单。[parse_contacts](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L205) 在私聊关闭时给出空列表。[错聊提示](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L713) 在查询时组合最近识别到的标题与当前私聊名单。此前离线查询即使指定了管理端的控制目录，也只显示状态目录里的旧名单。

[当前名单读取](../wxbridge/store_mode.go#L29)沿用已有私聊与群配置解析器，名单最多 16384 个字符。控制目录里的有效名单优先。仅群模式下或两种聊天都关闭时，不展示旧标题和私聊姓名。与原版相比，离线查询额外隐藏了这些标题。指定的控制目录不存在、控制文件不可读、启用的私聊名单不合法或超过上限时，也隐藏旧人名和标题，保留原有状态提示。若控制目录存在且缺少 `contacts.json`，或未指定控制目录，查询沿用历史状态目录的名单格式，兼容早期字符串数组。管理端关闭组件的 `off` 标记仍然优先。

原版 [idle](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L528) 在没有可用会话时每 10 秒写一次 `not-ready / no-peers`，等待名单变化。离线看守只做一次观察。核实当前没有可用会话后，在 `watch.json` 记录 `phase: no-peers`，只说明本轮看守已启动且在等待名单更新。它不写 `status.json`，没有在线心跳，也不保存姓名。

[状态查询](../cmd/wxbridge/main.go#L128)每次重新读名单，不应用模式请求。没有快照时直接显示已核实的等待原因，过期时保留状态时间并附上原因。快照仍在 90 秒有效期内时，仅当它标为 `running`、最新一次成功的看守记录为 `no-peers` 且当前名单确认没有可用会话，才以等待提示代替“主控发 /桥 应回状态”。恢复有效名单后，旧的看守记录不再影响显示。`no-window`、`paused` 等其他状态仍按原快照显示。[专项入口测试](../cmd/wxbridge/watch_status_test.go#L164)用固定时钟核对 90 秒边界、名单变化和原快照内容。

## 群名单有误时保留有效私聊

管理端按录入的拼写保存群成员。以下合成 `contacts.json` 中，两个成员去掉开头的 `@` 后重名。

```json
{"contacts":[{"name":"甲"}],"groups":[{"name":"项目组","self":"助手","members":["张三","@张三"]}]}
```

[原版群解析](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L259)会拒绝整份群列表。[原版配置](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L352)保留有效私聊并标记 `contactsBad`。此时仍有可用会话，[主循环](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L387)继续处理模式请求。错聊诊断只读取当前有效的私聊姓名。

使用上面的双目录设置，把这份名单与 `{"mode":"manual","seq":1}` 分别写入控制目录的 `contacts.json` 和 `mode.json`。用全新状态目录运行 `watch --once` 后，`pause status` 应显示已暂停，`modeseq.json` 记录 1。执行 `pause off` 并重开看守，旧请求不会再次暂停。若先关闭私聊并保留这份无效群列表，新请求保持待处理，直到有效会话恢复。

[入口测试](../cmd/wxbridge/watch_mode_test.go#L13)从工作区管理器生成控制文件。[边界测试](../wxbridge/store_mode_test.go#L11)同时核对私聊关闭、无效私聊、重复开关和只读查询。私聊解析失败时，不会把旧的默认“主控”当作有效联系人。无效群列表中的任何群都不能凭这次处理恢复。
