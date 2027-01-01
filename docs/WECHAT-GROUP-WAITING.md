# 群等待提示的离线迁移

群成员发起任务后，原版 [Dispatcher._collect](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L355) 首次在等待满三分钟时提醒。[群进度分支](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L228) 把提醒交给主控私聊，[Outbox.put](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L81) 写入 `id`、`text`、`to`。群成员姓名不在这条原生记录里。最终答复仍由 [Dispatcher.answer](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L404) 发回原群。

v38 的本地站端遇到这条待发提示会拒绝普通通信区和普通整机导出。即使助手已经答完，尚未确认的提示仍会挡住导出。对照组只确认提示，其他条件不变，两种导出均可完成。

## v39 的保存和恢复

[站端](../cmd/station/zones_native_group_waiting.go)仅为这种群等待提示增加普通迁移支持。`sendq.json` 保留原版三个字段，省略 `kind` 和 `target`。离线通信区的 `snapshot.json` 在 `group_waiting` 中按待发编号保存原群、成员、小号、智能体、原主控、双方槽位、通信区和工作区。整机迁移使用相应通信区的独立索引。请求仍在处理时，还需核对已提交的原队首编号和等候时间。提示可以晚于请求结束，此时恢复不会把提示交给后来的请求。

- 本地生成的编号使用保留标记和归属摘要。不同成员可能有相同提示，交换两份索引会被拒绝。[原版失败归档](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L1181)用编号的前六位参与命名，固定标记放在后面。
- 缺少绑定、槽位或成员不符、改投其他联系人、混入文件字段等情况均拒绝导入。摘要用于检查数据一致性，不提供签名认证。普通原版编号没有离线标记，即使正文恰好相同，也沿用原生私聊处理，不从正文猜测群成员。若同时替换编号并删除全部归属信息，单凭原生文字无法还原来历。
- 群成员撤权或更换主控后，不向新联系人转移提醒、失败说明或归档。两次明确的会话切换失败只保存一份原提示。首次失败仍待重试、跨收件人的失败说明等情形继续使用含历史备份。群聊禁发文件、未验证的发话人和未获恢复许可的终端均沿用原来限制。
- v38 及以前记录按[历史版本](../cmd/station/zones_history.go)回放。含历史备份继续保留完整经过。普通迁移后的旧确认编号不能消费新会话的队首。

## 复测

在仓库根目录使用已安装的 Go 和 Python 运行下列命令。

```text
go test -count=1 ./cmd/station -run "^TestGroupWaiting"
python -I -B -X utf8 scripts/wechat_answer_compare.py
```

[Go 测试](../cmd/station/zones_group_waiting_test.go)覆盖普通通信区再导出、整机重开、原队首继续收取答复、撤权与失败归档、同文不同人、缺少或篡改索引以及 v38 兼容。[既有八组原函数对照](WECHAT-ANSWER.md)中的群等待样例核对提醒文案、主控收件人和明确失败后的处理。离线索引与跨版本迁移由 Go 测试验证。全程使用本地合成消息、固定回执和临时目录，不连接真实微信、助手或计算站。

## 第 84 组群任务

在仓库根目录运行 `python -B -X utf8 scripts/group_waiting_transfer.py`。[脚本](../scripts/group_waiting_transfer.py)在临时目录里模拟三分钟等待，共 65 次交互、9 个外层会话。

1. 张三在群里请求自检。隔离区向本机二号站子进程提交一次固定任务，保存原请求、句柄与答复。等待提示的接收者是主控私聊。
2. 先导出普通整机，再从恢复的整机导出普通通信区。两次重开都核对原群、成员、主控、队首编号和二号站结果。旧确认和错误聊天标题均遭拒绝。恢复后不重新计算，不重新提交。
3. 主控确认提示后，原群拿到「张三：算力站自检已完成。」。群答复确认前重启仍能看到原答复。确认后再次启动，队列为空。
4. 从前两份副本分别撤销张三和更换主控。在两个分支里都无法确认旧提示，恢复名单也不会重发。只更换主控不会取消仍获授权的群任务。

脚本实际运行本机的离线站端子进程，群消息、助手和聊天标题回执使用测试输入。真实微信界面和外部助手仍需单独验证。
