# 答复中的附件、模型提示和进度消息

在仓库根目录使用已安装的 Python 和 Go 执行以下命令。第一条同时运行跨语言对照和相关 Go 回归，第二条可单独复测站端。Go 未加入 PATH 时，可在第一条命令后加 `--go` 和可执行文件的完整路径。

```text
python -I -B -X utf8 scripts/wechat_answer_compare.py
go test -count=1 ./cmd/station -run "^TestAnswerSource"
```

[对照脚本](../scripts/wechat_answer_compare.py)按[原版归档清单](ORIGINAL-DEPLOYMENT-ARCHIVE.md)核对五个源文件的长度和 SHA-256，通过 [AST 提取器](../scripts/wechat_source_compare.py)只编译指定函数、方法与常量。它使用固定时钟、内存队列和预设回执，关闭 Go 模块下载。测试使用合成消息和临时目录，不连接微信、账号、外部助手或远端工作区。

## 八组逐项对照

| 情形 | 组数 | 原版依据 | 对照字段 |
|---|---:|---|---|
| 独立的 `Saved to:` 行、生成图片过程块、正文和过程重复提及同一文件、缺件 | 4 | [Dispatcher.answer](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L404)、[strip_process](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/reply.py#L37)、[OutFiles.answered](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/outfiles.py#L197) 和 [_mention](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/outfiles.py#L303) | 显示正文、收件人、每个提及对应的文件或缺件名称、缺件提示 |
| 私聊模型不可用 | 1 | [模型提示的写入和生成](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L423) 和 [model_trouble](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/orca_client.py#L242) | 普通目录的提示正文、收件人、目标智能体、缺省 `kind`，以及失败后保存的正文和说明 |
| 私聊排队、私聊等待三分钟、群聊等待三分钟 | 3 | [submit](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L176)、[_collect](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L355) 和 [_tell](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L234) | 进度文案、实际收件人、失败归档和说明。群等待提示发往主控私聊 |

后四组都向原版 [Bridge._send_failed](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L1168) 和站端输入两次明确的会话切换失败。首次保留原条目，第二次终止投递、归档一份 `unsent` 正文并提示一次。两边的归档路径和文件编号规则不同，对照时只替换说明里对应的文件位置。脚本用 SHA-256 比较正文和说明，缺样本、重复样本、测试未通过或字段不一致都返回非零退出码。

原版侧使用给定的非敏感输入，将列目录和发送文件替换为内存清单和记录器，只比较文件选择与提示。Go 侧另验实际合成文件字节、文件授权和重启后的确认。测试未验证真实客户端送达、远端文件传输或真实模型可用性。

## 站端边界与回放

- [答复完成](../cmd/station/zones_dispatch.go)时只消费一次已有的临时原文。[文件选择](../cmd/station/zones_output_dispatch.go)仅在该私聊有权领取的合成 `out/` 清单中匹配。答复中的 URI 不会被打开。群聊、敏感答复和已撤销的文件授权不会产生附件。此改动没有给事件历史、快照或日志增加原文副本，现有合成输入事件和超长答复归档规则保持原样。
- [原生队列](../cmd/station/zones_native_queue.go)普通导出把私聊模型提示写成带 `target` 的无 `kind` 文本。独立的 `snapshot.json` 通过 `model_hints` 记录队列编号、私聊对象、槽位和目标。只有索引与队列、联系人、路由都匹配才恢复内部预览标签。正文相似不能推断标签。含历史备份保留既有投影。自 v39 起，[群等待提示](WECHAT-GROUP-WAITING.md)也能通过普通迁移保留双方归属。
- [失败处理](../cmd/station/zones_delivery.go)只新增私聊模型提示、私聊排队和私聊或群转主控的等待提示这几种普通文字。离线进度条目沿用已有预览标签和目标字段，本轮只对照其文本、归属和失败语义。显式 `ack`、`notice`、失败说明与其他进度分类保持原规则。`unsure` 不触发失败归档。群成员或主控撤权后，旧归档不可转给他人。
- [历史版本 38](../cmd/station/zones_history.go)按每条记录的版本回放。[站端测试](../cmd/station/zones_answer_source_test.go)用修复前实测的六条 v37 结果摘要复验导入、v38 续写、再次恢复与拒绝降版。另用合成 v37 队列检查跨版本重试，已结束的旧失败不会补存，旧答复不会追发附件。普通通信区、普通整机和含历史备份各有重开测试。

## 第 83 组明细复核

在仓库根目录运行 `python scripts/assistant_hidden_output.py`。第 83 组包含 43 次交互和 4 个会话。[脚本](../scripts/assistant_hidden_output.py)先在二号站对合成 CSV 执行表格查询，再由测试中的助手把同样的三条明细存成 `明细复核.csv`。两份文件均核对实际字节。复核副本由脚本明确写入隔离区，未连接真实助手。

1. 私聊收到「明细已复核。」。原始答复在独立的 `Saved to:` 行中提到副本，显示的正文不含该行。确认正文后，文件排到队首。
2. 把此时的整机按普通目录导出并导入。副本中没有完整会话历史和过程行，微信队列中只有一份待发附件。工作区原件与通信区暂存内容和索引摘要全部相符。
3. 用另一会话的标题验证交付会失败。文件通道撤权后不能看到或确认待发文件。恢复权限并重启，原私聊拿到同一条待发记录。确认一次后拒绝重复确认。另一位联系人无法领取。
4. 再次启动并推进模拟时钟，出件状态保持 `sent`，没有新的投递或站端任务。
