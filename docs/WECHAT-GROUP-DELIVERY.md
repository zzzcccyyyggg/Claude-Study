# 同样发给主控的两条群消息，发送失败后分别去哪里

[第 101 组 · 中断恢复](WECHAT-GROUP-NOTICE.md) · [第 102 组 · 提及](WECHAT-GROUP-MENTION.md) · [验证记录](VALIDATION-0.1.77.md)

第 104 组复现这样一次操作。先切到人工模式，队首保留原消息。恢复自动模式后，模拟两次发送都没有确认。再重开会话，查看待发、问题记录、未送达正文和收件人。

| 发到主控私聊的消息 | 原始队列的 `kind` | 连续两次失败后 | 再次失败 |
| --- | --- | --- | --- |
| 群消息处理期间程序退出，恢复后提示重发 | `notice` | 留下一次 `send-failed`，没有正文副本，也没有下一条消息 | 无待发项 |
| 有人提及小号，切入群时相关消息已滚出画面 | 没有此字段 | 留下一次 `send-failed`，全文存入 `unsent` 一次，给原主控追加一条位置说明 | 该说明本身是 `notice`，只再记一次失败，不继续存档或发说明 |

离线队列用 `restarted` 和 `mention-off-screen` 帮助定位事件。导出给原生格式时，仍按上表区分两种正文。不能把站端用于显示的名称一律写成原版的 `notice`。

## 原文和重建各自验证了什么

- [原版群中断](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L673)调用[主控私聊](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L271)时指定了消息类型。[原版屏外提及](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L631)省略类型。两种提示都没有可靠的群内发话人。
- [原版发送入口](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L1004)检查暂停状态，[失败处理](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L1168)依据类型决定是否保存、补发。脚本校验归档后只抽取必要方法，给出固定时钟、队列及内存写入替身。原版侧未执行桌面发送动作。
- [站端的处理](../cmd/station/zones_delivery.go#L95)在失败重试时保留初始归属。对照时只消除本地逻辑路径和动态文件名的差别，仍比较正文、收件人、条数和类型。普通整机迁移后重复核对，迁移前的确认编号失效，重开同一目录的编号保持不变。
- [绑定条件](../cmd/station/zones_group_notice.go#L11)和[普通导入核验](../cmd/station/zones_native_text_reply.go#L102)是离线恢复措施。交换首位联系人、修改群成员或删除群后，旧提示不再可领。恢复原名单也不会重新发放。旧存档不能转给另一位联系人。

## 复测

```powershell
python -I -B -X utf8 scripts/wechat_group_delivery.py
```

[专项脚本](../scripts/wechat_group_delivery.py)可另加 `--station` 指向本项目的离线主程序。原会话与普通迁移各跑两种消息，共 **185 次交互、23 个会话进程**。另用[旧版升级脚本](../scripts/upgrade_v76.py)验证有历史的导入。真实客户端选窗、网络送达与物理掉电仍未验证。
