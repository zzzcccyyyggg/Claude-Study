# 微信私聊画面对不上时的重发提醒

自动模式下，微信桥会把当前画面与这个联系人的已读气泡对齐。如果整屏无法对齐，且从第二个气泡起出现至少一条未见的对方消息，发回这个私聊的提醒为

> 画面对不上，可能漏了消息；没收到「已送达」的请重发

同一屏只提醒一次。微信桥先记住整屏，不把可能遗漏的文字交给助手，也不执行画面中的命令。用户重新发来的消息按正常规则处理。首行可能只露出一部分，所以只有首行陌生、画面全是自己的长答复、对方发来的文字都已见过时，均不提醒。首次打开会话时只建立基线。

[原版 process](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L601) 和 [_maybe_missed](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L689) 区分了私聊与群聊。群聊失去对齐时仍可处理新出现的合规提及。群提醒已滚出画面的提示仍走原有主控分支。

## 状态与重开

- v41 从新观察开始按原文提示，在最近问题中加入 `lost-alignment`。`/桥` 显示“画面对不上，可能漏了消息”。提示本身不更新 `last_in` 或 `status.json` 的 `lastIn`。定时巡看其他私聊时，如果只有这条提示，按 [原版 _go_back](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L583) 切回先前的私聊。待发对象仍为发生遗漏的联系人。
- 普通通信区和普通整机迁移保留 `bubbles.json` 与已排队的普通文字。即使再次看到旧画面，也不会新建第二条提醒。导出的 `status.json` 仅是状态快照，重新导入时不拿它恢复运行计时或最近问题。带历史备份可回放当时的状态。
- v40 及以前的事件保留当时的提示文案、收件时间、最近问题和巡看结果。已存在的待发文字不会被替换。新旧历史连续回放时，进入 v41 后拒绝退回 v40。
- 自动提醒受已有的联系名单、连接状态和待发容量限制。离线人工模式继续只记住画面，不触发该提醒。

## 离线复测

从仓库根目录执行，需可用的本地 Go 工具链和 Python。

```text
python -I -B -X utf8 scripts/wechat_alignment_compare.py
go test -count=1 ./wxbridge -run '^TestSeen'
go test -count=1 ./cmd/station -run '^TestPrivateLostAlignment|^TestBridgeTickOffscreen$'
```

[对照脚本](../scripts/wechat_alignment_compare.py) 按归档清单核对三个明文文件。仅从 AST 提取 [common.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/common.py#L82)、[seen.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/seen.py#L28) 与 [bridge.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L601) 中指定的函数、方法及常量。原版侧只提供内存中的标题、气泡、状态文件与待发列表。离线站端通过标准输入读取相同的合成气泡。

8 组对照包括首次打开、已观察空会话、正常重叠、全是自己发出的消息、首行半截、已见文字的空格差异、单条未见消息和含命令的多条未见消息。每组强制复读同一屏，核对两次对齐结果、保留的气泡、最近问题、上次收件时间、待发数量和提示文案。8 个站端会话共 57 次交互。

[站端测试](../cmd/station/zones_alignment_test.go) 另验合成 PNG、私聊巡看切回、群提及、迁移后只确认一次，以及用改动前实测的四条 v40 摘要回放 v39 与 v40 记录。[气泡测试](../wxbridge/seen_test.go) 另验人工模式与未进入消息处理回调。这些不计入 8 组原版对照。未读取真实桌面或账号，未发微信，未启动外部助手。真实 OCR、客户端重登和送达回执仍需实机核验。
