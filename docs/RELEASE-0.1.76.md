# v0.1.76-offline · 任务排队、失联与配属

[首页](../README.md) · [复测记录](VALIDATION-0.1.76.md) · [上一版](RELEASE-0.1.75.md) · [未完成事项](../TODO.md)

## 任务已经提交，接下来怎么办

| 当时发生了什么 | 现在怎样处理 |
| --- | --- |
| 虚拟机占满了二号站的额度，另一位助手提交后台自检 | 保留原任务号。机主关机或调高内存上限后，原任务继续。用[第 98 组](STATION-VM-CAPACITY.md)可观察到相差 1 MB 的两次调额产生不同结果 |
| 暂时失去任务权限，期间切换了电脑 | 空清单不再导致删除尚未领取的检查记录。恢复权限并切回原站后，才可以按[原任务号](PC-JOB-REGRANT.md)继续领取 |
| 运行原任务的进程已结束，重开后任务无法查询 | [第 99 组](ASSISTANT-LOST-JOBS.md)验证每个请求只提示一次结果未知。相同文字按私聊和助手分别确认，不代替原用户重新提交 |
| 客机权限撤销后又恢复 | 撤销时关闭客机，归还内存。重新授权后保持关闭。需再次明确启动才能读取原客机结果，见[第 50 组](ASSISTANT-EXEC.md) |
| 上传途中断开，或文件发布后收不到回执 | [网关](GATE-UPLOAD-INTERRUPT.md)按管道实际接收的字节计量。再次上传时以大小、完整摘要和最终回执判断是否交付 |

## 隔离区和微信通信区

- 两次刷新之间，原工作区可能被拆除，又有新区使用同一编号。[管理面板](PANEL-TARGET-ALLOCATION.md)核对本地分配标记。提交冲突时保留草稿、清空旧选择，过期列表也不能恢复原选择。只提交编号的旧客户端不具备这项检查。
- [离线工作区](WORKSPACE-FILE-UNIT.md)从副本核实服务文件。目录可核实而文件缺失时返回 `false`，缺少目录或无法判断时省略。此项不改变授权，也不能证明服务在运行。
- [微信看守](WECHAT-WATCH-RELOAD.md)按合成时间检查模式和名单。短时写锁会重试，期间只保留一个看守。原目录丢失或被替换时退出，避免在新路径创建另一份状态。
- [第 100 组](WECHAT-MISSING-CHANNEL.md)验证新配属的私聊只开启会话、未开文件通道时的行为。助手明确提到输出文件，先显示正文，再单独解释无法发回的原因。旧版答复不补发。写入提示的新存档未验证降级兼容性。
- 单独重开工作区与完全重开算力站的恢复条件不同。两条路径均通过合成消息、进程和临时目录复测。

## 怎样核实

```powershell
python -I -B -X utf8 scripts/assistant_vm_capacity.py
python -I -B -X utf8 scripts/assistant_lost_jobs.py
python -I -B -X utf8 scripts/workspace_file_unit_compare.py --json
python -I -B -X utf8 scripts/wechat_watch_reload.py
python -I -B -X utf8 scripts/wechat_missing_channel.py
```

[归档的服务器明文](ORIGINAL-DEPLOYMENT-ARCHIVE.md)保持原样。[计算机端内存规则](STATION-VM-CAPACITY.md#样本依据)有本地样本和 IDA 静态依据。合成初态校验、面板分配标记和失联重开提示的验收范围是本地离线实现。真实微信、外部助手、跨机配对、虚拟机桌面与整机部署仍需在专用环境验证。
