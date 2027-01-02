# 离线看守如何跟随名单变化

以前独立的 `wxbridge watch` 只观察一次。比如私聊已经关闭、群还没配好，用户补入有效群后，得手动再运行一次才能处理搁置的模式请求。现在可以在专用离线目录运行 `wxbridge watch --ticks 3`。第一次确认空名单，第二次发现新群，第三次按最新名单启动下一轮并处理请求。这个例子共等待约 10 秒。

## 怎样复测

在源码根目录运行以下命令。测试自行创建合成目录、名单和模式请求。

```sh
go test -count=1 -run '^Test(WatchLoop|ControlWatch)' ./cmd/wxbridge ./wxbridge
python -I -B -X utf8 scripts/wechat_watch_reload.py
```

手工观察时，按[模式和名单说明](WECHAT-WATCH-MODE.md)准备两个不同的专用绝对路径。`WXBRIDGE_HOME` 或 `--home` 指向空目录或已有的离线状态目录，`WXBRIDGE_CONTROL_DIR` 指向现有的控制目录。Unix 下使用测试用户的 `0700` 目录和 `0600` 文件。不要用客户端目录、真实账号或线上配置。

1. 在控制目录中准备 `contacts.json`，内容为 `{"private":false,"groups":[]}`。再放入 `mode.json`，内容为 `{"mode":"manual","seq":1}`。使用新的状态目录运行 `wxbridge watch --ticks 3`。
2. 看到“离线名单待更新”后，在第一次 5 秒等待内将名单更新为 `{"private":false,"groups":[{"name":"项目组","self":"助手","members":["小林"]}]}`。也可以在另一终端执行 `wxbridge status` 或 `wxbridge start`。重复启动不会处理模式请求。
3. 看到“检测到名单变化”时，状态目录仍无 `modeseq.json`。在第二次 5 秒等待内把请求序号改为 2。第三次观察会读到最新请求。此时 `pause status` 显示人工模式，`modeseq.json` 中的序号为 2。
4. 执行 `wxbridge pause off`，再运行 `wxbridge watch --once`。序号 2 已经处理过，模式仍为自动。手动操作较慢时可增大观察次数。

## 启动、计时和重开

[多轮入口](../cmd/wxbridge/watch_loop.go#L29)仅在前台执行，接受 1 到 3600 次观察。观察次数包括等待开关和发现名单变化的那一轮。启动代次只在实际进入新的合成工作循环时增加。达到次数后立即结束，不再等待。无参数、`watch`、`watch --once` 和 `start` 保留[单轮离线用法](../cmd/wxbridge/main.go#L237)。`--ticks` 是复原版的离线选项。

| 条件 | 本轮处理 | 下一次观察 |
| --- | --- | --- |
| 启动时已有 `off` | 等待管理员开启，不应用模式 | 5 秒后 |
| 名单已核实为空 | 等待任何名单文本变化，保留模式请求 | 5 秒后 |
| 当前工作循环有可用会话 | 每轮检查模式请求，按 30 秒期限检查名单变化 | 1 秒后 |
| 发现名单变化 | 记录工作循环退出码 4，下一次启动时重新读取当时的名单 | 5 秒后 |
| 运行中出现 `off` | 记录工作循环退出码 3，停止消费请求 | 仍关闭时每 5 秒检查 |

[看守锁](../wxbridge/control_watch.go#L40)由打开的 `watch.lock` 句柄持有。等待期间释放状态目录的短时写锁，其他命令可以查询状态或手动暂停。重复启动返回成功并提示已在运行。进程结束后，遗留的空锁文件不阻止下一次启动。重开时重新检查名单和开关，已处理的模式序号继续有效。

首次启动可以初始化显式指定的专用状态目录。同一看守在[两轮之间重开](../wxbridge/control_watch.go#L116)时，只打开原目录、原 `watch.lock` 和已有的存储标记。先核对目录和锁文件的身份，再取得写锁、核对标记内容和文件清单，之后才可恢复临时写入。如果状态目录已被移动、删除或换成另一个目录，看守报错退出，不会重新创建缺失路径，也不会接管替换目录。

[写锁繁忙时](../cmd/wxbridge/watch_loop.go#L57)，已启动的看守继续持有 `watch.lock`，每 50 毫秒重试，最多 20 次。重试总计最多额外等待 1 秒，不消耗 `--ticks` 观察次数。写锁恢复时再读取当前控制文件。持续繁忙时返回 1 并释放看守锁，不处理本轮请求。目录和标记核对失败直接退出。上述重试只适用于两次离线观察之间的状态目录写锁，属于本地存储的处理规则。

[每轮检查](../wxbridge/control_watch.go#L155)复用已有的 [Watch](../wxbridge/watch.go) 和[名单检查计时](../wxbridge/cycle.go#L132)。工作循环先处理模式，再检查名单变化。空名单等待分支在发现新名单时也不处理模式，须等下一次启动。[名单读取](../wxbridge/store_mode.go#L42)把 CRLF 和单独的 CR 转为 LF 后，在内存中比较名单摘要。仅修改其他空白也会触发重载。控制目录中的名单文件缺失时沿用现有回退规则。指定目录不存在、名单无法核实或保存失败时，多轮命令报错退出，可修正后重新运行。

`watch.json` 只记录看守的阶段变化与最近启动。`worker_exit` 表示模拟工作循环的退出码，`exit_code` 表示看守自身的退出码。`phase=running` 仅表示能继续检查离线控制文件。离线看守不写 `status.json`，不产生微信心跳，也不把联系人、群成员或名单摘要写进观察记录。看守结束后，最近记录仍在，不能据此判断进程存活。

## 名单短暂变化时，哪次模式申请生效

[新增时序测试](../wxbridge/control_watch_test.go#L61)可单独用 `go test -count=1 -v -run '^TestControlWatchRosterReversion$' ./wxbridge` 复测。下表时间为合成秒数，共 12 个观察点，直接跳到下一个观察时间。每次重开状态目录时保留同一个看守锁。甲、乙各代表一份包含单个私聊联系人的合法名单，空名单明确关闭私聊且没有群。

| 合成时间 | 名单与模式文件 | 应看到的结果 |
| --- | --- | --- |
| 0、10 | 甲以自动模式序号 0 启动。第 10 秒暂时换为空名单，申请人工模式序号 1 | 正常工作循环立即处理序号 1，继续使用第一轮的名单检查期限 |
| 29、30 | 恢复甲的原始文本 | 第 30 秒比较时相同，无需重启。下次比较时间推进到第 60 秒 |
| 31、59、60 | 先换成乙，再恢复甲。第 60 秒换为空名单并申请自动模式序号 2 | 前两次不重载。第 60 秒先处理序号 2，再以退出码 4 请求重载 |
| 65、70 | 第二轮从空名单启动，申请人工模式序号 3。第 70 秒换成乙 | 两次都保留序号 2 的回执，发现乙时只请求重载 |
| 75、76 | 启动前自动模式序号 4 覆盖序号 3，随后再次放入旧序号 3 | 第三轮直接处理序号 4。旧请求不会再切回人工模式 |
| 105 | 仅在乙的 JSON 末尾加一个空格 | 名单文本变了，按时请求重载。回执仍为 4 |

这里的关键是工作循环**启动时**有没有可用会话。正常循环遇到临时空名单仍先检查模式申请，到了检查期限再比较名单。以空名单启动的循环会等待名单变化，保留模式请求供下一轮读取。测试只使用可解析的名单，未模拟文件写到一半的情况。

## 原版依据和验证边界

- 原[入口脚本](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge#L53)用独占句柄防止重复启动，遇到退出码 3 等待重新开启，其他退出后等待 5 秒。[名单读取](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L184)采用文本模式，[构造工作循环](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L507)时保存名单内容。[空名单循环](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L528)先检查关闭，再检查名单变化。正常的[工作轮次](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L387)先检查关闭与[模式请求](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L307)，到期再核对名单。重载与关闭的[退出码](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L1207)不同。
- [原文对照脚本](../scripts/wechat_watch_reload.py#L30)核验归档摘要后仅编译固定的名单解析、模式请求和控制分支，使用内存存储与合成时钟。[原有 18 次](../wxbridge/control_watch_test.go#L33)和[新增 12 次](../wxbridge/control_watch_test.go#L61)分别从独立空目录开始。[脚本](../scripts/wechat_watch_reload.py#L63)逐条核对两个时间表、启动代次、运行阶段、工作循环退出码、等待时间、暂停标记与模式回执。合计 30 次观察，7 次进入原版空名单判断，21 次进入正常轮次判断，另 2 次按入口脚本的关闭规则核对。外层启动、等待间隔和代次按源码建模，没有执行原 shell、完整主循环或桌面操作。
- [入口测试](../cmd/wxbridge/watch_loop_test.go#L34)用 37 次观察覆盖合成的 60 秒、4 次启动、2 次名单重载和人工切换。[中断测试](../cmd/wxbridge/watch_loop_test.go#L182)只启动自己的测试子进程，双方通过管道握手，确认锁和模式回执已生效后，子进程自行退出并跳过延迟清理。父进程核对重开后可重新持锁，旧模式请求没有改回用户的手动选择。另已在临时目录用编译后的离线命令完成上述 3 次观察。
- [重开测试](../wxbridge/control_watch_test.go#L210)覆盖缺失的多级路径、空目录、其他已登记目录、损坏的标记和恢复原目录临时写入。[写锁测试](../cmd/wxbridge/watch_loop_test.go#L282)用合成时钟复测占用 350 毫秒后恢复、持续饱和后退出、等待期间不重复启动，以及结束后可重开。Windows 下若持有 `watch.lock` 时系统拒绝重命名父目录，[实际移位测试](../cmd/wxbridge/watch_loop_test.go#L363)会注明原因并跳过，可在无网 Linux 临时目录运行同一用例 `TestWatchLoopMovedHome`。
- 这次验证覆盖两轮观察之间的进程退出。写入途中断电、真实后台进程、诊断锁持有者、微信界面和投递仍未验证。[无署名旧群标记](WECHAT-GROUP-RESTART.md)只带时间与摘要，群槽号能关联群名，无法证明中断时的私聊主控。没有根据当前名单顺序推断旧收件人，也没有重发旧消息。
