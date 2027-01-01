# 微信桥的离线复核

本轮对照以仓库内的[微信桥原始明文](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/)为准。所有输入均为合成数据。测试没有启动微信、连接账号、截取真实屏幕或操作生产目录。

## 复跑跨语言对照

在仓库根目录运行下列命令。若 Go 不在 PATH 中，可给脚本追加 `--go` 和本机 Go 可执行文件的完整路径。

```text
python -I -B scripts/wechat_source_compare.py
```

[对照脚本](../scripts/wechat_source_compare.py)先按[归档清单](ORIGINAL-DEPLOYMENT-ARCHIVE.md)检查九个源文件的长度和 SHA-256，再从 AST 中只提取指定的函数、方法和常量。脚本不会导入整个原版模块。它通过标准输入向 [Go 适配器](../wxbridge/testdata/source_compare/main.go)提供同一批样本，关闭 Go 模块下载。出现缺项、差异或归档校验失败时，进程返回非零退出码。

| 对照项 | 样本数 | 原版函数 | Go 核对内容 |
|---|---:|---|---|
| 名单 | 18 | [parse_contacts 与 parse_groups](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L205) | 私聊显示名、群名、成员、小号、智能体、模型、强度和名单错误标志 |
| 文本取舍 | 18 | [decide](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/decide.py#L35) | 重试、采用的来源、正文、是否自动转发 |
| 群聊动作 | 15 | [group_incoming](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/gate.py#L141) | 忽略理由、重试、回复、发话人和去除点名后的正文。待确认消息通过合成主控的 `/确认` 取回实际正文 |
| 交互确认 | 11 | [confirmed](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L619) | 空输入、大小写、空白和中文答复 |
| 状态时效 | 8 | [fresh_status](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L667) | 90 秒边界、启动时间下限和时间戳类型 |
| 助手交接 | 37 | [submit 与 collect](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/backend.py#L186) | [模拟队列](../wxbridge/testdata/source_compare/backend.go)的发送参数、接收确认、重试编号、等待、探测和答复正文 |

本轮实测 `checked=107`，`differences=[]`。群聊对照向原版判定函数提供已经取得的复制结果。重定位、复制计时、文件收取、暂停标记和重启均由下述 Go 测试另行验证。

助手对照直接执行原版的 [for_agent](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/attach.py#L37)、[回执解读](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/orca_client.py#L135)和[正文提取](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/screen_diff.py#L157)。双方使用同一组合成屏幕和固定回执。Python 的客户端调用只消费预置回执，Go 只生成参数列表。双方逐项核对读取、等待和发送顺序、超时值、收到的回执、3 秒空屏重读、10 秒确认等待、30 秒空屏界限与最终答复。测试预设了已归属的终端标识，未执行终端创建、真实命令或外部连接。调度层的提示去重和两次提交之间的退避时长不计入这 37 组对照。

## 有原版依据的行为

- [run.py 的名单处理](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L239)只对配置里的群成员和小号昵称去掉前导 `@` 或 `＠`。管理名单保留原文。实际发送者、私聊联系人和群标题沿用原匹配规则。去前缀后为空或出现重复成员的群名单不能取得授权。
- [bridge.py 的复制与重取](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L698)允许第二次复制返回文字。首份复制为空时，可在同一气泡上提供 `retry_copy`。合成时钟对普通文字和带文字的群消息推进 1 秒，对私聊媒体推进 1.5 秒。调用方负责提供同一气泡的重取结果。桥接仍核对会话、发送者和 OCR。私聊媒体两次均未取得时返回未取到提示。
- [bubbles.py 的像素占位](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bubbles.py#L308)保留在画面历史里用于去重。没有 OCR 行的私聊块即使复制到文字也先请求确认，提示展示实际文字。群聊直接忽略无字图片。附件说明沿用[原版批次时限](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/attach.py#L22)，首次可见时间可跨重试保留，命令和确认时效仍使用当前时间。
- [入口开关](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge#L83)关闭时，`pause`、`start`、`diag` 和 `calibrate` 在处理输入前返回 3。[暂停命令](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L632)采用 `pause` 文件的存在状态，兼容既有离线 `pause.json`。`pause --here` 仅在明确确认后切换，`on` 和 `off` 可重复执行。`status` 的错聊提示只列有效且启用的私聊联系人。`worktree` 复用[原版选择器规则](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/orca_client.py#L38)，并保留离线工具原有的 `..` 限制。

## 历史与队列归属

队列原文与助手实际接收的文字分开保存。新版按已绑定的引擎处理路径前的 `@`，使用保存的 `before.text` 排除问题回显。旧快照保留已记录的原文，不能凭相同终端名替换其他请求。[快照与回放测试](../cmd/station/zones_submitted_text_test.go)覆盖旧版读取、新版导出、别名引擎及篡改拒绝。详见[助手交接](ORCA.md)。

[复制回放测试](../cmd/station/zones_copy_evidence_test.go)、[群聊回放测试](../cmd/station/zones_group_names_test.go)和[助手回放测试](../cmd/station/zones_submitted_text_test.go)固定了从 `f605049` 的 v34 代码实际取得的十条合成回执摘要。v35 沿用旧记录的判定，拒绝回退记录版本，也拒绝把新版首次空复制证据标成旧版本。

旧名单里的字面量 `@张三` 在原历史和带历史的备份中仍属于原发送者。重新安装名单时，系统分别按旧规则和新规则检查归属，撤销失效任务与通知，保留其他成员的请求。若旧名单按新规则会改变身份，独立原生目录缺少恢复旧解释的版本信息，此时不能单独导出。保留历史的备份可正常恢复。安装新名单完成归属核对后，独立导出恢复可用。

```text
go test -count=1 ./workspace ./wxbridge ./cmd/wxbridge
go test -count=1 ./orca -skip "^Test(CLIProcess|WorktreeProcessCopy)"
go test -count=1 ./cmd/station -run "^Test(ZoneGroupNames|ZoneMedia|ZoneRoster|HostContacts|OCRRevision|ReplyDelivery|ZonesControl|ZoneSubmittedText|NativeConnectionAliasSent|BridgeCollect|AssistantRoundTrip|AssistantProcess)"
go vet ./workspace ./wxbridge ./cmd/wxbridge ./orca ./cmd/station ./wxbridge/testdata/source_compare
```

上述结果限于列出的样本与离线模拟。CLI 使用带本地索引的离线状态目录。`start` 和 `watch` 只模拟一轮看守。图像测试读取生成的像素与指定 OCR 行，未测真实客户端的菜单定位、剪贴板、登录状态或实际送达。
