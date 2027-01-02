# 首次配属尚未开启文件通道时的私聊提示（第 100 组）

面板新建通讯区并配对会话后，文件通道仍要另行开启。现在私聊助手答复“整理完成，见 `data/transfer/out/报告.txt`”时，原联系人先收到正文，之后收到一条说明。

> 答复里提到了 out/ 里的文件，但文件通道没打开（管理页面里这个通讯区的「文件通道」开关），发不回来

同一答复提到多个文件也只补一条。提示只提通用的 `out/`，不带具体文件名、文件状态、附件或领取编号。手动发送 `/取 报告.txt` 仍会得到通道未开启的回复。要传送文件，需要另行开通文件通道。

## 原文依据

- 原 [run.py 第 511–514 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py#L511) 把私聊联系人交给发送文件的线程。[dispatch.py 第 416–430 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L416) 先将显示正文排入发件箱，再把原答复交给回调。
- [outfiles.py 第 197–205 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/outfiles.py#L197) 保留原收件人。[第 303–308 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/outfiles.py#L303) 在通道未配置且答复明确提到文件名时，使用[第 51 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/outfiles.py#L51)的原因提示，随后直接返回，未列目录。
- 修复前用空白会话新建工作区和通讯区，私聊答复上述内容。正文确认后 `dispatch-peek` 无可用记录。[答复处理](../cmd/station/zones_output_dispatch.go#L332) 在尚无出件目录且未获文件授权时提前返回，现在仅在该分支尝试排入[固定文字](../cmd/station/zones_missing_channel.go)。没有调用目录读取、附件传输、站端任务或领取操作。

## 本地范围与恢复

原版检查 `configured()`。本地的文件开关关闭也可能表示曾经撤权，因此额外要求以下证据。

1. 这对配属在本次会话或可回放历史中由[面板成功创建](../cmd/station/zones_collection.go#L272)，文件通道初值为空，工作区文件组件可用，当前会话、私聊联系人和原目标仍有效。默认演示中的文件通道已经开启，先关掉它不能模拟首次配属。
2. 仅接受明确的相对路径 `data/transfer/out/文件名.扩展名` 或 `transfer/out/文件名.扩展名`。排除裸 `out/`、绝对路径、URI、嵌套路径、百分号编码、隐藏名、受限名称和敏感内容。文件名仅用于判断，程序不会打开答复中的路径。群聊没有此提示。
3. 文件通道开通、明确关闭或拆除时，撤销该配属的提示资格和仍待发的标记提示。撤下联系人会丢弃其待发提示。更换主控不会转交其他私聊的排队消息。每条提示使用已有文字回执，确认后重复确认失败。

[历史](../cmd/station/zones_history.go#L40) 仍为第 44 版。只有实际排入提示的事件才保存 `MissingChannel`，并将标记计入结果摘要。没有标记的旧事件按原行为重放，不补发旧提示。回放能核实原面板创建、后续没有文件通道操作时，新答复可以触发提示。

带历史备份可恢复上述判断依据。普通整机导出在 `sendq.json` 中保留已排队的纯文字，由[离线索引](../cmd/station/zones_native_text_reply.go#L78)核对收件槽位、文案及通道状态。普通导入缺少完整创建历史，后续新答复不会仅凭关闭状态再生成提示。新增标记只保证新版能读旧记录，不保证旧程序能读带新标记的记录。

## 离线复测

[独立脚本](../scripts/wechat_missing_channel.py)在两个临时目录跑 109 次交互和 6 个会话。只提交合成文字，不创建提到的文件，不登记算力站。另从校验过的归档中提取 `answered` 和 `_mention`，用内存队列、未配置的文件客户端分别检查多次提名、单文件、只有目录和普通文字共 4 例。原正文还在等待确认时，后面的提示已经排队，无法抢先领取。

```sh
python -I -B -X utf8 scripts/wechat_missing_channel.py
go test -count=1 -v ./cmd/station -run '^TestMissingChannel'
```

[六项测试](../cmd/station/zones_missing_channel_test.go)以合成消息和临时目录核对同名联系人跨区、主控变化、错误标题、重复确认、撤权、同号重建、普通迁移、完整备份与升级续写。历史用例保留修复前实测的七个第 44 版结果摘要，另验标记误加和丢失。未启动真实微信、管理服务、文件服务或外部助手。
