# v0.1.78-offline · 电脑端设置与三区回执

[首页](../README.md) · [复测记录](VALIDATION-0.1.78.md) · [上一版](RELEASE-0.1.77.md) · [未完成事项](../TODO.md)

## 本机试用

解压后双击 `demo.cmd`，打开窗口打印的本机网址。要看机主视角，在「电脑端设置演示」里选择 Windows 或 macOS。要看指定站点处理某个工作区的任务，仍从工作区详情进入「本地算力站」。

独立体验可以双击 `owner.cmd` 或 `owner-mac.cmd`。两种样例的权限、工具和临时盘相互独立。它们使用[相同的 18 条设置路径](STATION-UI-PARITY.md)，另有两条固定演示回执。**结束演示进程后不保留电脑端设置。** 真实安装、外部授权和桌面画面仍需在专用环境核验。

| 可以试的操作 | 应看到的结果 |
| --- | --- |
| 将 CPU 上限调成 3 核，改内存，刷新页面 | 8 核样例将上限存为 38%，显示 3 核。运行中的客机保留旧分配，重启后应用新配置 |
| 关机后，从两个标签页先后确认清空工作盘 | 第一个确认只清空演示盘。更换工作盘后，旧确认会被拒绝 |
| 断开后重新连接 | 本机偏好保留。模拟服务器确认后恢复授权。换服务器时，提交配对、配对完成、上线各有独立状态 |
| Windows 和 macOS 两个页面分别检查更新 | macOS 样例可在空闲时提交安装请求。Windows 样例没有原生安装窗口。两者都不会安装软件 |

完整步骤见[电脑端使用说明](STATION-OWNER.md)，接口证据见[HTTP 对照](OWNER-HTTP-CHECK.md)。

## 按原版修正的三处行为

- **隔离区**　[原配置副本](WORKSPACE-PORT-GROUP.md)中有 `portGroup` 时，主机状态能正确显示对应组的预留端口。类型错误或越界在名单、模式等写入前报错。没有这份配置的旧副本保持原来的推断方式。
- **微信通信区**　[第 106 组](WECHAT-ECHO.md)复现了提问和终端回显使用不同字形的情形。识别当前回显后，不把上一问的答复或缺件提示带给新请求。私聊、群聊的正文和归属保留原值。旧记录依照旧语义重开。
- **算力站**　[第 107 组](FIXED-TABLE-RECEIPTS.md)检查概览、统计、查询和转 Excel 四类表格任务的完成提示。普通单项请求缺文件、指向目录、为空或超过 32 MiB 时会在取得新任务号前被拒绝。排队成功仍须在执行时复核，原批处理路径和处理器可用范围保持不变。

## 验证入口

```powershell
python -I -B -X utf8 scripts/owner_http_smoke.py --json
python -I -B -X utf8 scripts/workspace_port_group_compare.py --roundtrip --json
python -I -B -X utf8 scripts/wechat_echo_compare.py
python -I -B -X utf8 scripts/assistant_table_receipts.py
```

本轮仍以[服务器明文归档](ORIGINAL-DEPLOYMENT-ARCHIVE.md)、开源算力站和留存的电脑端静态资料为依据。界面代码为本地重建，按钮触发本项目离线逻辑。未在生产系统安装组件、操作真实微信或连接外部助手。
