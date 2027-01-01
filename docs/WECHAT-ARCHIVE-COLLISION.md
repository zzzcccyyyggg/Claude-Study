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

输出中的 `paired_live=8` 是无历史模式的直接配对数。`stored_regressions=8` 由 4 次保留旧提交和 4 次豁免提交组成。这些输入沿用[上轮脚本](../scripts/wechat_failure_compare.py)的 8 组异常样例，不重复计入原版样例总数。这 8 组只验证独占新建冲突。部分写入由下面的独立实验覆盖。

## 部分写入失败

运行 [Linux 站端实验](../scripts/station_guest_tests.py)或在[统一入口](OFFLINE-LAB.md)选择 `--only station-tests`。另可在 Linux 本地用 `go test -count=1 ./cmd/station -run '^TestNativeArchiveShortWrite$'` 只运行 Go 部分。

[原版纯函数对照](../scripts/wechat_archive_collision.py)给 `Store.write_text` 提供内存中的文件。写入时只接受前 7 字节，随后模拟写入异常。原函数使用独占创建且不主动删除前缀。这里对照的是可见的失败标记、说明、实际收件人及不提供可用原文的行为。未在真实服务器上制造写入异常。

[Go 实验](../cmd/station/zones_native_archive_io_linux_test.go)只在单独测试子进程里把普通文件的大小软上限临时调至 7 字节。每次先用对照文件验证内核确实只接受前 7 字节，再对站端下一条未送达原文施加相同限制。验证失败后恢复原上限。复原端还会[清除刚创建的不完整文件](../wxbridge/archive_fs.go)并拒绝建立索引。

| 场景 | 对照结果 |
| --- | --- |
| 私聊、群聊各一条无类型正文和一条 `answer` | 4 组可见结果与原函数一致。提示再失败不会重复生成提示。目录中没有残留原文片段。 |
| 同样 4 组开启会话持久化 | 写入失败不改变旧提交，拒绝继续操作。重开后仍是第一次失败时的待发项。解除限制并重交同一条合成观测，只保存一份正文。 |

测试模拟单个文件的写入上限。整块磁盘耗尽、突然掉电和系统缓存落盘顺序尚未验证。

另在[专用客机内存盘](WECHAT-SESSION-ENOSPC.md)验证会话目录实际收到 `ENOSPC` 后的重开与交付。该项只限制临时内存盘，未填充主机磁盘。
