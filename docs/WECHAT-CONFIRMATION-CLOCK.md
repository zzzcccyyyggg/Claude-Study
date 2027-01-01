# 微信 OCR 待确认的十分钟有效期

私聊只识别到 OCR 文字，或者群成员点名后未能复制原文时，微信桥会请私聊联系人确认。群消息由主控确认。待确认记录从微信桥处理该条消息并写入待确认槽位开始计时。处理确认时已满 600 秒，旧正文就不能再交给助手。

## 用哪个时刻判断

[原版会话](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L157) 为 [Pending](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/commands.py#L124) 提供当前时间。私聊在 [gate.incoming](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/gate.py#L58) 中检查裸确认、登记候选，再由 [_command](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/gate.py#L87) 取出或取消。群聊由 [apply_group](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L853) 写入主控的待确认槽位。两种会话都保留原来的联系人与发话人约束。

屏幕刚开始变化的时间另有用途。[原版读取](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L624) 用它记录消息首次出现的时刻，[附件说明](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L874) 也依此合批。

v41 在[稳定读屏](../wxbridge/seen.go)时分别记录这两个时间。检查或创建待确认消息时，[文字处理](../wxbridge/bridge.go)也会计入同一屏中已经发生的模拟复制和附件等待。确认有效期不从提醒实际送达时重新起算。

| 合成输入 | 修复前实测 | v41 和原函数 |
|---|---|---|
| 第 0 秒创建待确认记录。第 599 秒画面变化，第 601 秒才稳定读到 `/确认` | 转发了过期的正文 | 返回没有待确认消息 |
| 第 0 秒画面变化，第 5 秒才读到 OCR。第 601 秒读到 `/确认` | 提前过期 | 已经过 596 秒，正常转发 |

如果没有未过期的候选，单独回复“确认”或“确定。”依原规则作为新文字处理。此时 `/确认`、`/取消` 则回复“没有等确认的消息（10 分钟内有效，可能已经过期）”。

普通通信区与整机导出仍用 `pending.json` 的 `at` 保存创建时间。已存在的时间戳不重算。回放 v40 和更早的记录时沿用旧逻辑。旧历史结束后，新观察改用当前规则，已经保存的待确认项保持原到期时间。与[丢对齐提醒](WECHAT-ALIGNMENT.md)共用 v41。

## 离线复测

从仓库根目录运行，需要本地 Go 和 Python。

```text
python -I -B -X utf8 scripts/wechat_confirmation_clock.py
go test -count=1 ./cmd/station -run '^TestConfirmationClock'
```

[跨语言脚本](../scripts/wechat_confirmation_clock.py) 对私聊和群聊主控各跑 8 组输入，逐项核对提示、回复或转发、正文和目标会话。合计 16 组、84 次站端交互、16 个独立会话。原版侧只从校验过的明文中提取固定函数、方法和常量，使用内存中的候选槽位及合成时钟。Go 侧通过离线站端输入变化中和已稳定的合成画面。两边均不登录微信、不截屏、不发送微信，也不启动外部助手。

[站端测试](../cmd/station/zones_confirmation_clock_test.go) 另验 599999 与 600000 毫秒边界、同屏前序附件耗时、首次出现时间、重复确认、三种迁移、旧回执摘要和升级时仍在变化的画面。迁移和旧回执测试属于离线实现校验，未计入 16 组原函数对照。

## 群内每分钟三条与超限提醒

原版 [handle_group](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L825) 在复制、重试和检查群成员及点名后，才对需要处理的消息调用 [GroupLimit.allow](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L179)。同一群、同一成员最近 60 秒内已通过三条就拒收。只有拒收时才调用 [tell](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L188)，超限提醒间隔至少 60 秒。两次判断各自读取[单调时钟](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L222)。群内命令会收到“群里不能用命令”的答复，也占用一次额度。

| 合成群消息 | 按首次出现时间判断 | v41 和原函数 |
|---|---|---|
| 前三条在第 0 秒通过，第四条第 59 秒出现，第 61 秒稳定 | 拒收并提醒 | 转发，首次出现时间仍为第 59 秒 |
| 前三条第 0 秒出现，第 5 秒才稳定，第四条第 61 秒读到 | 提前转发 | 只经过 56 秒，拒收并提醒 |
| 前三条第 0 秒通过，第 59 秒同屏先为另一成员重试复制 1 秒 | 拒收下一条 | 在第 60 秒转发下一条 |

v41 的[群消息判断](../wxbridge/route.go)在稳定读屏时用合成时钟分别取样，包含同屏前序复制耗时。直接输入事件沿用调用方给出的时刻。转发仍按原版 [apply_group](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L842) 保留首次出现时间。附件合批与 OCR 到期规则不变。原版群计数仅驻内存，普通迁移没有新增计数字段。离线历史回放可重建当时的判断，v40 及更早记录依旧使用原到达时刻。

```text
python -I -B -X utf8 scripts/wechat_group_clock.py
go test -count=1 ./wxbridge ./cmd/station -run '^TestGroupClock'
```

[群时钟脚本](../scripts/wechat_group_clock.py) 将原版群处理和限流函数接到内存队列与合成画面，同站端逐项核对转发、提醒、静默拒收、正文和目标群。8 组配对共 45 次交互、8 个独立会话。复制失败用同一合成气泡重新定位。另有 1 组原函数独立取样，与 [Go 测试](../wxbridge/group_clock_test.go) 分别验证第 59.999 秒拒收、第 60 秒允许再次提醒、下一条可以转发。该组不计入站端配对次数。Go 另验直接输入、跨群和跨成员隔离。[历史测试](../cmd/station/zones_group_clock_test.go) 验证 v39、v40 的固定回执摘要、画面变化中升级、重开及重复画面不再次转发。

## 私聊中无法读出内容的提醒

[原版私聊判断](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/gate.py#L47) 返回 `no-text` 后，[Bridge.apply](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L863) 在自动模式下读取当前单调时钟。距上次这类提醒满 60 秒才能再次提醒。所有私聊共用这个间隔，人工模式不提醒，也不占用下一次提醒。

v41 的[私聊处理](../wxbridge/bridge.go) 在稳定读屏后判断间隔。第一条在第 0 秒读完，第二条在第 59 秒出现、第 61 秒读完，旧版漏掉第二次提醒，修复后会提醒。第一条在第 0 秒出现、第 5 秒才读完，第二条在第 61 秒读完，实际只隔了 56 秒，修复后会静默跳过。两种情况都不转交助手。已读画面、附件和工作区未连接时的提示规则不变。

```text
python -I -B -X utf8 scripts/wechat_notice_clock.py
go test -count=1 ./cmd/station -run '^TestNoticeClock'
```

[私聊脚本](../scripts/wechat_notice_clock.py) 将原版 `gate.incoming` 与 `Bridge.apply` 接到合成时钟和内存提醒列表，逐项核对离线站端的提醒正文、收件人或静默跳过。两种滚动延迟、59999 毫秒、60000 毫秒及人工模式恢复共 5 组，30 次交互、5 个独立会话。[站端测试](../cmd/station/zones_notice_clock_test.go) 另验首次读屏、重开后不重读、v39 和 v40 的固定回执摘要、旧提醒的既有到期时间及画面变化中升级到 v41。
