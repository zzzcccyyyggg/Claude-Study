# 首段尚未送达时迁移三段私聊答复和 ZIP

在仓库根目录运行 `python scripts/assistant_resume_reply.py`。本次实测 **99 次交互，8 个外层会话**，其中 89 次为会话内请求，10 次为五轮目录导出和导入。[验收脚本](../scripts/assistant_resume_reply.py)也提供 `exercise(binary, work)`，可复用三区验收已编译的 `station`。

## 这次在哪一步中断

通信区 `ws02` 收到同一私聊的两份合成附件。隔离区 `ws01` 的助手让二号站后台打包，先等待成果路径，再显式取回 ZIP。合成答复的首段带有本次打包结果，第二段含 ZIP 的 SHA-256，第三段之后另有一条 `/取` 提示。

第一次 `dispatch-peek` 返回 `outbox` 时，正文已分好段，文件已登记为可领取。此时退出进程，**一段都不确认**。重新打开原会话后检查预览完全相同，再迁移普通目录。[首段已送达的验收](ASSISTANT-PARTIAL.md)覆盖另一个中断位置。

| 导出时点 | 目录类型 | `.wxbridge/sendq.json` 中剩余的内容 | `partial_replies` |
| --- | --- | --- | --- |
| 首次重开，首段待送 | 整机 | 正文 1、2、3 和领取提示 | `count=3` |
| 撤销再恢复文件通道，另一私聊尝试确认首段 | 通信区 | 同样四条，编号不变 | `count=3` |
| 原私聊确认第 1 段 | 整机 | 正文 2、3 和领取提示 | `count=2` |
| 原私聊确认第 2 段 | 通信区 | 正文 3 和领取提示 | `count=1` |
| 原私聊确认第 3 段 | 整机 | 仅领取提示 | 无记录 |

每轮都导入全新目录，检查来源没有被改写，随后删除导出副本。开始确认正文之前，原会话和中转会话已移除。恢复后的每条消息分别是 `notice`，按自己的编号和索引 0 调用 `drain`。每次成功后立即重试 `drain` 和 `ack` 都应失败，再推进模拟时钟 2 秒，越过 1,500 毫秒的发送间隔。

## 原版明文和恢复记录各核对什么

- [原版 reply.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/reply.py) 的 `_cut` 和 `split` 用同一份合成答复计算三段带编号的文字。脚本逐字核对离线程序的结果，也检查没有截断。
- [原版 dispatch.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py) 的 `Outbox` 读入首次导出的队列。在内存里逐次调用 `peek` 和 `done`，每确认一段就把原版剩余队列与下一份实际导出逐条比较，包括消息编号、顺序、收件人和全文。[提取助手](../scripts/wechat_source_compare.py)先检查归档清单中的长度及摘要，只编译列出的常量、函数和方法。
- `filepart-v1-` 编号前缀和 [`partial_replies` 索引](../cmd/station/zones_native_partial.go)属于本工程的恢复机制。整机目录在 `study/bridges/ws02.json` 保存索引，通信区目录在 `snapshot.json` 保存。每轮核对剩余段数、联系人槽位、文件名、摘要和授权归属，确保单独保留的领取提示没有被算作第四段正文。

原私聊最终只能领取一次。脚本比较收到的 ZIP 与首次导出的所有字节，再解包核对两份附件。另一个私聊不能代领或确认。最后一次重开进程后，旧回执和重复领取均被拒绝。

本例真实运行离线 `station` 和本地打包流程，使用临时目录、合成联系人与模拟的私聊送达观察。原版队列对照在内存完成，不启动归档服务、微信客户端或外部模型。
