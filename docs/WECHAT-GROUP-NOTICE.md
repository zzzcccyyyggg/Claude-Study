# 群消息中断后，谁会收到提示

原始群目录中的 `inflight.json` 只记录处理时间 `t` 与摘要 `text`。离线站端导入有可靠归属的目录时，向当时保存的首位私聊联系人排入一条提示。群内没有这条消息，也不会根据摘要重发原任务。

例如，通讯录顺序是「编辑、主控」，但编辑使用私聊槽 4，主控仍占用槽 1。项目组使用群槽 7。对新鲜的「核对数据」中断标记，只有编辑能在私聊确认如下正文。

> [群「项目组」] 微信桥处理群里的「核对数据」时意外停了（多半是通讯区内存不够，被系统停掉了），已经重新起来。这条可能没有转给智能体，需要的话请重发

## 复测

在源码根目录选择一个命令。第一条会用本地 Go 禁下载构建本站端，第二条使用已编译的本项目离线程序。

```sh
python -I -B -X utf8 scripts/wechat_group_restart.py
python -I -B -X utf8 scripts/wechat_group_restart.py --station ./station.exe
```

[专项脚本](../scripts/wechat_group_restart.py)自行建立临时目录。以 [Lab](../scripts/host_files.py#L36) 的统计口径，单次为 **103 次交互、15 个会话进程**。其中 90 次为会话内请求，13 次为独立的普通整机导入或导出。脚本不读取已有微信目录，不执行原版启动器，不连接客户端、网络或智能体。

### 原版依据

- [配置顺序](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L365)先列私聊，再列群。[主控选择](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L219)取第一个非群联系人。已有槽号只定位各自的历史记录。
- [恢复判断](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L673)先移除旧标记，再核对时间。超过 24 小时的标记被忽略。有效标记记录 `restarted`，摘要为空时用「一条消息」。[群提示](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L271)按 `kind=notice` 发送给主控私聊。没有主控时仅记录问题。
- 脚本核验归档摘要和上述主控选择语句，仅提取 `_recover_inflight`、`_tell` 与 `INFLIGHT_STALE`，向内存存储、时钟和收件箱传入和站端相同的合成名单与标记。每组恢复两次，确认第二次不再生成提示。没有运行整份原模块。

### 离线验收

以普通导出作为合成材料，最小正例只选 8 份主机和控制记录，加两份原槽表和一份群中断标记，共 11 份文件。包含 `COMM=private,group`、原有 `etc/workspace-mgr/wxbridge/ws02/contacts.json`、`home/ws02/.wxbridge/peers.json`、`group-slots.json` 和 `peers/g7/inflight.json`。不带主机索引、路由索引、会话历史或已生成的发送队列。全部目录由脚本临时构造。

| 受限原文和站端共用的输入 | 对照结果 |
| --- | --- |
| 10 秒前的标记，摘要为「核对数据」 | 一个 `restarted`，只提示「编辑」 |
| 同一标记，摘要为空 | 仍只提示「编辑」，正文使用「一条消息」 |
| 24 小时前再多 60 秒 | 无提示、无中断记录 |
| 保留群聊，关闭私聊 | 只有一项中断记录，发送队列为空 |

另有四组离线加严检查。缺少旧控制目录、缺少原私聊槽表、另一旧名同占私聊槽 4、另一旧群同占群槽 7 时，均不排入提示。即使能从主机清单重建当前名单，也不能由此推断当时的主控。相关判定见[导入条件](../cmd/station/zones_host_restore.go#L140)和[原槽号归属](../cmd/station/zones_native_group_inflight.go#L38)。

正例重开时保留同一回执。群标题和槽 1 的联系人都无法代为确认。普通冷迁移移除已消费的中断标记，保留原槽表及唯一的 `sendq.json` 项，原生格式为 `kind=notice`，离线领取为 `kind=restarted`。冷迁移换发确认编号，旧确认和重复确认都被拒绝。确认后重开并再次冷迁移，队列仍为空。另在原合成副本上只交换两名联系人的排列顺序，已排入的提示立即撤销，恢复原顺序也不重发。整个过程没有待执行任务、附件或算力站投递，原始输入文件逐字节不变。

这里验证的是离线目录和合成回执。原标记不提供群成员署名，无法识别实际发话人，也无法判断原任务当时是否已经送达。旧状态另见[升级验证](../scripts/upgrade_v76.py)。重试失败后的处理另见[第 104 组](WECHAT-GROUP-DELIVERY.md)。真实客户端行为不属于本脚本的验收范围。
