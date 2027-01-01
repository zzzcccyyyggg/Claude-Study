# 微信未送达原文遇到同名存档

原版在第二次切换会话失败后，先通过 [Outbox.done](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L115) 从 `sendq.json` 删除该条，再尝试[保存这一段正文](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L1168)。[Store.write_text](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/store.py#L59) 要求独占新建。同名文件已存在时，原文写入失败，收件人会看到「全文也没能存下来」。[群聊说明](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L271)发给主控，带群名且不含原文。

## 哪些结果可以直接对照

同一组 8 份合成输入分别用于原版纯逻辑、站端无历史模式和站端持久化模式，覆盖私聊、群聊各四种待发记录。

| 待发记录 | 原版与站端无历史模式的可见结果 | 站端持久化模式 |
| --- | --- | --- |
| 未指定 `kind` 或显式 `answer`，共 4 组 | 移除本段，记一次 `send-failed`。没有新增可读原文，只有一条说明。说明再失败也不会追加说明。 | 归档冲突导致第二次失败的事件未提交。会话停止接收后续操作，`session.json` 逐字节不变。 |
| 显式 `ack` 或 `notice`，共 4 组 | 移除本段，记一次失败，跳过归档和说明。 | 正常提交，重开后队列为空。 |

站端[先尝试存档，再从内存中移除该段](../cmd/station/zones_delivery.go#L235)。无历史模式对照最终队列、提示内容、收件人、失败记录和可读存档数。持久化模式额外遵守[历史提交条件](../cmd/station/zones_history.go#L728)和[写入失败后的会话锁定](../cmd/station/zones_store.go#L243)，单列为 8 组回归。正文写入冲突后重开会恢复到第一次失败，仍是同一个待发编号，未自动重投。测试再次提交同一条合成的“会话标题不匹配”观测，确认临时冲突解除后只产生一份归档和一条说明。

## 离线复测

在仓库根目录使用已安装的 Go 和 Python 运行以下任一命令。第一条同时执行原版对照和 Go 回归，第二条仅运行 Go 测试。

```powershell
python -I -B -X utf8 scripts/wechat_archive_collision.py
go test -count=1 ./cmd/station -run "^TestNativeArchiveCollision$"
```

[对照脚本](../scripts/wechat_archive_collision.py)校验归档摘要，通过 AST 提取指定的桥接、队列和写入方法，使用固定时间、内存队列与拒绝创建同名文件的模拟 `open`。[Go 测试](../cmd/station/zones_native_archive_collision_test.go)在会话私有临时目录预占下一条逻辑存档名，由[归档库拒绝覆盖](../wxbridge/archive.go#L97)，核对已有内容保持原样。测试不修改目录权限，不启动微信、桌面或外部助手。

输出中的 `paired_live=8` 是无历史模式的直接配对数。`stored_regressions=8` 由 4 次保留旧提交和 4 次豁免提交组成。这些输入沿用[上轮脚本](../scripts/wechat_failure_compare.py)的 8 组异常样例，不重复计入原版样例总数。仅验证独占新建冲突，未覆盖写入中途磁盘耗尽或断电。
