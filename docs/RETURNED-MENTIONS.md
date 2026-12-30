# 助手在答复中提到已取回的文件

私聊助手从算力站取回文件后，可能在答复中直接写出 `data/transfer/out/交付件.txt`。通信区按**实际取回的本地文件名**核对这条路径。该文件已随本回合答复交付，或已留给同一联系人领取时，只走原来的投递或领取流程。再次提及不会另发一份，也不会延长领取期限。

## 在仓库根目录复测

运行 `python scripts/assistant_receipts.py` 可单独复测[完整联调](../README.md#运行联调)的第 55 组，共 64 次交互、6 个外层会话。[脚本](../scripts/assistant_receipts.py)在每次重启后检查聊天对象和附件内容。

1. 给二号站提交列数不齐的 CSV。[助手终端](ASSISTANT-TABLES.md)收到退出码 1 和具体原因，原私聊收到修正建议。
2. 查询 20 行、64 列的表格。预览经过 JSON 编码后超出历史记录上限，终端仍能显示行列数。逐格核对全部 1,280 个值，确认完整的 CSV 已经交付。
3. 助手从 ZIP 取出 `汇总.txt`，改名为 `核对后的汇总.txt` 并在答复提及新名称。确认联系人的领取提示后，队列不应再出现同名缺件通知。其他联系人无法代领。

只检查文件名与权限规则时可运行以下测试。

```sh
go test -count=1 -run '^TestReturnedMention' ./cmd/station
go test -count=1 ./wxbridge
```

[回归测试](../cmd/station/zones_returned_mentions_test.go)用合成私聊、独立临时目录和本地算力站实际生成、解包及取回 ZIP 内容。`TestReturnedMentionLocalName` 可以复现原先的误报。

1. 设置 `outAuto=false`，用 `workspace-output` 的 `poll` 建立空清单。把含 `子目录/汇总.txt` 的 ZIP 交给助手，由站端解包。
2. 运行 `pc get 成果/unpacked-<任务号>/子目录/汇总.txt data/transfer/out/交付件.txt`。若目的地只写 `data/transfer/out/`，则保留 `汇总.txt`。
3. 重启后让助手答复“请看 data/transfer/out/交付件.txt”，推进合成时钟 3 秒。通过 `dispatch-peek` 查看原私聊的领取提示，确认并重启。
4. 修复前，再次查看会得到同名 `not-found` 通知。现在该队列为空，发送 `/取 交付件.txt` 仍能拿到与解包内容一致的字节。

## 如何区分已取回的文件和其他文件

留存客户端的 `cmd_get` 和 `get_single` 以本地目的地决定最终文件名。留存通信区的 `OutFiles.watch_answers` 为私聊注册答复回调，`_mention` 从工作区 `out/` 清单匹配文件。离线重建分别保存[本回合的站端成果](../cmd/station/zones_transfer.go)和[工作区的独立文件](../cmd/station/zones_output.go)。只核对后一份清单，可能在成功交付后又报告同名缺件。

[通信区核对](../cmd/station/zones_output_dispatch.go)只向[文件名匹配逻辑](../wxbridge/outbound_mentions.go)补充本回合已取回的文件名和当前私聊在该工作区仍可领取的成果名。匹配后排除已有交付流程的文件，再计算独立文件的发送和缺件提示上限。这个步骤不下载文件，不新建领取权，不把其他联系人的清单带入匹配。

- [多件取回](ASSISTANT-MULTI-GET.md)按选择顺序交付。重复引用、路径转义、四个已取回文件加一个真正缺件、名称互为前缀等情况均有检查。
- [先等待再取回](ASSISTANT-DEFERRED.md)允许另取本地名。取回后、答复前通过普通通信区与整机目录迁移，继续核对本地名。只在原私聊领取，不能重复领取。群聊不会继承私聊文件。
- [工作区出件](ASSISTANT-OUTPUTS.md)中独立生成的文件仍照常处理。仅在解包目录存在的源文件名不能代替已改名的本地成果。领取提示发出后满 24 小时，再次提及不再享有该提示的匹配资格。
- [完整历史](../cmd/station/zones_history.go)保留版本 18。只有核对结果发生改变的事件才带 `ReturnedNames`。旧历史保留原队列及已生成的缺件提示，恢复后的新事件使用新规则。

这项对照核验了本地目的地和提及匹配的组合行为。第 26 版及以前的记录在尚未建立出件清单时跳过检查。第 27 版起，已获授权的私聊按空清单检查，仍排除已经返回的文件，并对[符合显示限制的子目录路径](ASSISTANT-GET-SERIES.md#为什么不能直接领取子目录)提示缺件。未运行原版服务、外部助手或真实微信，也未核验真实机器上文件出现与消息发送的先后时延。
