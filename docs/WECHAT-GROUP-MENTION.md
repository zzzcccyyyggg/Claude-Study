# 切到群聊时，提及已经滚出画面

会话列表提示「有人 @ 我」。切到这个群时，新画面和已读记录完全对不上，也没有一条新收到的消息含 `@` 或 `＠`。这时离线站端给原主控私聊排入一条提醒，建议联系发言人重发。

> [群「项目组」] 有人 @ 了小号，但那句话已经被后面的消息顶出屏幕，没看到。要的话请他再 @ 一次

提醒不进入群聊，不附加已滚出画面的正文，也不推断发言人。它与[群消息处理中断](WECHAT-GROUP-NOTICE.md)的触发条件和原生格式不同。

## 怎么复测

在源码根目录运行[专项脚本](../scripts/wechat_group_mention.py)。以下两条命令任选一条。默认使用本地 Go 禁下载构建，第二条可复用本项目已编译的新站端。

```sh
python -I -B -X utf8 scripts/wechat_group_mention.py
python -I -B -X utf8 scripts/wechat_group_mention.py --station ./station.exe
```

一次复测共 **136 次交互、18 个会话进程**，包括 129 次会话内请求和 7 次独立的普通导入或导出。脚本只创建临时合成目录，输入是名单、未读标志和气泡文字。原文部分核验归档摘要后，提取指定的纯方法，时钟、窗口、发送队列和存储均用内存替身。它不运行原程序，不登录微信，不调用识别程序或真实智能体。

### 最小复现

用全新 `-offline-zones-store` 状态，设置私聊「主控」和群「项目组」，群内小号叫「助手」，成员为张三和李四。连续输入五次 `bridge-tick`，无需推进时钟。

1. 打开主控私聊，画面为空。
2. 打开「项目组(3)」，只有张三的「前天的发言」。建立群基线。
3. 切回主控私聊。
4. 传入 `mentions=["项目组"]`。列表选择为 `switch-unread`，目标是项目组。
5. 群内只剩李四的「今天新发言」「第二行」。结果为 `alignment=lost`，没有新任务，主控待收一条提醒。

脚本强制再读同一画面，确认不重复处理。以下七组同时核对原文的对齐结果、已读基线、提醒正文和收件人。

| 画面和进入方式 | 提醒 |
| --- | --- |
| 列表提示后进入，整屏换新，没有新提及 | 一条 |
| 已读过的旧消息仍含 `@`，新消息没有 | 一条 |
| 只有小号自己发出的文字含 `@` | 一条 |
| 直接进入群聊，没有列表提及 | 无 |
| 新消息含全角 `＠`，指向另一个人 | 无 |
| 名单外的人在新消息里写了 `@助手` | 无 |
| 新画面仍可与旧基线对齐 | 无 |

[原版列表切换](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L539)记录这次因提及切入的群。[处理画面](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L619)只对当前群消费该标志，先记住新基线，再从未见过的对方消息中查找 [两种提及符号](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/gate.py#L126)。该判断不代表消息有权触发任务。脚本在原文侧停用气泡业务处理，另在站端独立确认无待执行任务。

### 文件和回放

原版 [`_tell`](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L271)把提醒送往主控私聊，没有传入种类。[发件箱](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L82)仅在有值时写 `kind`。因此离线 `dispatch-peek` 虽返回 `kind=mention-off-screen`，普通导出的 `sendq.json` 中却只有 `id`、`to` 和 `text`。脚本用受限的 `Outbox.put` 和 `PeerOutbox.put` 比对实际字段，编号单独检查。

- 新站端可以在未确认时先迁移整机，再迁移通讯区。两次普通迁移均保留原主控、正文和唯一待发项，每次换发确认编号。旧确认、错群确认及重复确认均被拒绝。直接重开同一会话不换编号。
- 三条独立分支从同一普通整机目录导入。分别把另一位联系人放到首位、调整群成员、删除群。提示即时撤销。恢复原名单后重开，旧确认仍不能生效。相关条件见[主控和群的绑定](../cmd/station/zones_group_notice.go#L7)与[原生文本复核](../cmd/station/zones_native_text_reply.go#L102)。
- v0.1.76 离线基线使用缩写「群「项目组」的提醒已不在当前画面，请联系发言人再 @ 一次。」实测此项待确认时普通整机导出失败，确认后同一目录可导出并重新导入 26 份文件。新版本用[事件标记](../cmd/station/zones_history.go#L337)区分新旧行为。脚本检查新触发帧带 `MentionNotice` 且版本至少为 44，普通帧不带。缺少标记的旧历史保留[原先的简写](../cmd/station/zones_group_notice.go#L35)。[旧程序升级复测](../scripts/upgrade_v76.py)确认，在新程序重开旧目录后，原文和原确认号保持不变，此时可直接做普通迁移。先按旧规则回放并核对历史，再从原始画面事件恢复群和主控。下一个持久事件以 `MentionUpgrade` 记下转换。迁移后换发确认号。如果历史中途换过主控或群成员，恢复原名单也不会恢复旧提醒。

以上仅验证合成画面与离线文件。没有通过真实客户端测量列表出现、切换及送达延迟。
