# 仅群模式下旧接收标记的恢复

旧主机目录可能仍在管理端名单里保留主控，但 `COMM=group` 只启用群聊。第 44 版在首次导入这一类旧目录时，对核实过的有效群标记记录一条 `restarted`。用 `bridge-status` 查看 `notes`，或用 `delivery-status` 查看 `problems`。这条记录本身不会生成待发消息或助手请求。

## 原始依据

- [run.py 第 205–215 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L205)在私聊关闭时返回空名单。[第 339–342 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L339)把群编号保存在 `group-slots.json`，群目录使用 `peers/g编号/`。
- [bridge.py 第 656–686 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L656)处理消息前写入 `inflight.json`，只有整数秒 `t` 和[短摘要](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L64) `text`。恢复时先移除标记，对有效期内的标记记下 `restarted`，再尝试提醒。[第 271–279 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L271)在没有私聊主控时停止发送。
- 原 [Go 导入路径](../cmd/station/zones_native.go#L437)按旧文件传入空发话人。[成员校验](../wxbridge/inflight.go#L69)正确地拒绝了无署名群通知，也导致旧版的两个状态列表都为空。

## 验证和范围

[主机恢复入口](../cmd/station/zones_host_restore.go#L190)只处理第 44 版起的无索引主机初始数据，要求群聊开启、私聊关闭。[群标记检查](../cmd/station/zones_native_group_inflight.go)还要求通信区无索引、没有生效的主控、在册群名与已保存的唯一槽号一致，且不与私聊槽同名。自动补出的槽号不算证据。标记必须是[合法的两字段记录](../wxbridge/inflight.go#L174)，`text` 允许空字符串，非空时必须符合短摘要规则。沿用既有的时间判断，恰好 24 小时仍有效，超过后忽略。

仅记录问题码，不推断发话人、向原主控或群发送提醒，也不重派消息。普通导出省略已消费标记，重新导入不会产生新提醒。携带历史的备份按 `SeedRevision` 复原。第 43 版及以前的初始记录仍按旧逻辑读取，随后续写第 44 版事件不会回头改变旧状态。有署名的 `session.json` 和私聊接收恢复仍沿用原有规则。v0.1.77 起，启用私聊、有可靠的原主控与原群槽表时走[独立的主控提示分支](WECHAT-GROUP-NOTICE.md)。

[专项测试](../cmd/station/zones_native_group_inflight_test.go)用合成的 `peers/g7/inflight.json` 和保留主控的主机清单复现。修复前，两个状态列表都为空。修复后，两个列表各有同一条 `restarted`，待发和待处理均为零。涵盖检查点、普通迁移、带历史备份、版本回退、索引、槽号归属及时间和摘要边界。未运行原版程序、微信或外部助手。

[升级脚本](../scripts/upgrade_v73.py)还将同一组合成目录分别交给 v0.1.73 和本版。旧程序导入过的会话在升级后仍沿用原种子，新程序第一次导入时记录中断。两个分支都重开两次，核对收件状态、请求数、发件队列以及事件版本。

```powershell
go test -count=1 -run '^Test(NativeGroupInflight|Inflight|ZoneInflight|NativeUnaddressed|HostRefresh|GroupHint|GroupWaiting|ModelStatus|ZoneHistory)' ./cmd/station ./wxbridge
```
