# v0.1.77-offline · 群提醒、文件服务与客机状态

[首页](../README.md) · [复测记录](VALIDATION-0.1.77.md) · [上一版](RELEASE-0.1.76.md) · [未完成事项](../TODO.md)

## 微信通信区

| 发生的事 | 能观察到的结果 |
| --- | --- |
| 导入一份保有原群中断标记的旧目录 | [第 101 组](WECHAT-GROUP-NOTICE.md)按原通讯录顺序找到第一位私聊联系人。该联系人即使排在槽 4 也可收到一次提示。只有群聊、没有私聊时只记录中断。证据不足时不猜收件人 |
| 列表有提及，点开后消息已经滚出画面 | [第 102 组](WECHAT-GROUP-MENTION.md)按原版措辞提醒主控。画面中仍有未读的有效提及时不再提醒。普通迁移保留待确认正文，同时换发确认编号 |
| 连续两次发送失败 | [第 104 组](WECHAT-GROUP-DELIVERY.md)分别检查两种提醒。中断提示到此为止。屏外提及另存一份原文并告知原主控位置，后续通知失败不会递归补发 |
| 看守期间替换、半写或清空名单 | [看守重载](WECHAT-WATCH-RELOAD.md)按名单状态决定下一轮检查。另测时间边界、关闭和恢复。未操作真实窗口 |

旧目录升级保留历史措辞。站端从原画面事件恢复群的归属，不从私聊文字猜测群名。换主控、调整群成员或撤销授权后，已失效的旧确认不会因名单恢复而重新生效。普通迁移和保留历史的备份分别验证。

## 隔离区

- [第 103 组](WORKSPACE-FILE-SERVICE.md)把文件服务的启动结果与工作区本身的运行状态分开。主服务已运行时可以单独重试文件服务。工作区详情和清单同时展示服务状态及监听结果。带显式观测的状态须用带历史的备份保留，普通导出会提示先处理该状态。
- [原始记录查询](WORKSPACE-DESKTOP-STATUS.md)同时显示所保存的桌面、RDP 选择和相应服务文件的证据。在模拟目录中查不到依据的字段按兼容规则处理，不读取宿主的实时服务。

## 算力站和内置客机

- [开关机与桌面](VM-POWER-OBSERVATIONS.md)保留本次运行的内存与核数。重复收到运行状态不会提前采用新的配置。关机失败时保留已有预留，等实际关机后再释放。新准备的桌面等下次成功开机生效。
- [虚拟机命令和工具链](VM-NATIVE-JOB-MESSAGES.md)在中文任务清单中显示本次回执的退出码、实际毫秒数、超时或取消，JSON 兼容输出仍保留三个字段。
- [第 105 组](TABLE-CALENDAR.md)让内置表格统计区分日期、布尔和混合文本。明细留在任务输出，原私聊只收行列数。分数天的舍入是本地实现选择。

## 复测

```powershell
python -I -B -X utf8 scripts/wechat_group_restart.py
python -I -B -X utf8 scripts/wechat_group_mention.py
python -I -B -X utf8 scripts/workspace_file_service_replay.py
python -I -B -X utf8 scripts/wechat_group_delivery.py
python -I -B -X utf8 scripts/assistant_table_calendar.py
```

[服务器明文](ORIGINAL-DEPLOYMENT-ARCHIVE.md)继续逐字节保留。电脑端和客机使用留存的静态资料、开源组件以及本地行为复测。没有运行供应方的安装包、连接真实微信、启动外部助手或变更生产主机。跨机配对、真实桌面与掉电恢复仍在[待办](../TODO.md)中。
