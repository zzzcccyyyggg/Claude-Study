# 在本机跑通历史消息、附件、独立算力站和回执

在源码根目录运行 `python scripts/runtime.py`。脚本会用两个合成会话建立气泡记录，经过两次重启，核对站端打包、领取和临时目录释放。全程 32 次交互。

Windows 体验包中的 `runtime.cmd` 是一次连续运行的 17 步短示例。下表的步骤号对应短示例。浏览器面板中的自检和文件打包也会显示实际的站端进程状态。

| 步骤 | 核对项 |
| --- | --- |
| 1–4 | 微信通信区按[原版气泡记录](SEEN.md)恢复两个会话。私聊上一屏最后一条是“已处理”。新屏的 `alignment` 为 `overlap`，只接收后续的文件和说明。 |
| 5–9 | 隔离区助手接收任务，通信区确认开始回执。`files.in` 为 1，`files.bytes` 为 8，尚未启动算力站。 |
| 10–11 | 首次计算创建独立站端进程。`process` 与 `connected` 均为真，临时结果目录内有一个 ZIP。 |
| 12–17 | 助手读取原任务结果，通信区生成待领提示。确认后 `files.results` 归零，收件目录仍有一个文件，最终待办和通知数均为零。 |

## 运行边界

- `-offline-zones` 系列命令和本机面板按通信区配属、站点编号分开创建工作进程。站端子进程只运行当前程序内置的站端入口。网关与站端使用匿名管道通信，按原控制协议发送任务和区域设置。收到策略后，通过单独的观察管道回报实际解析的区域，不给原协议加消息类型。
- 常规模式下，通信区和工作区管理器在主进程运行。[可单独重启管理进程的模式](REATTACH.md)将两者放入同一个子进程。父进程持有会话目录的单写锁、网关与各活跃站端。收到 `restart-workspace` 时，它先停止管理子进程，再通过匿名管道连接新的管理子进程。
- 每个收件目录、工作区出件目录和任务的结果目录由独立的[文件进程](XFER-PROCESS.md)通过[磁盘文件通道](XFER-DISK.md)管理。目录置于系统临时位置。文件只接受本次测试输入。名称不会用作宿主路径。
- `runtime-status` 还显示当前配属的[助手和文件进程](WORKERS.md)状态。由 `in`、`workspace`、`results` 分别统计收件、工作区出件与任务结果，`bytes` 是可见条目的字节总量。列表受协议分页上限约束，截断时返回 `truncated`。撤销文件权限后省略整组文件统计。
- `seen-load` 只能初始化还没有基线的精确会话。`seen-export` 返回原始气泡文字，仅在本机命令行开放。导入值最长 256 KiB，最多 512 条有效气泡。群标题须包含人数，另给出 `group: true`。勿输入私人聊天内容。
- 正常退出时主进程关闭各管道，站端退出，分别清理本次临时目录。异常退出可能留下临时文件。持久会话从记录重建文件，已完成任务不重跑。独立站端进程在后台任务领取前退出时，`wait` 会返回 `lost`，原会话收到结果未知的提示。待领取作业处理完毕后，新的计算请求可以启动新进程。
- 这是本地进程边界。它不提供宿主账号隔离、真实微信控制、远端认证和虚拟机启动。进程间传输可用[测试](../cmd/station/zones_process_test.go)核对。独立的 Linux 客户端及虚拟机协议对照见[验证记录](VALIDATION.md)。

## 从新的示例环境逐行输入

运行 `go run ./cmd/station -offline-zones`，然后送入下面的 JSON 行。编号针对空白会话历史且使用内置示例配属。

```jsonl
{"op":"seen-load","seen":{"title":"主控","bubbles":[{"side":"L","text":"前一条消息"},{"side":"R","text":"已处理"}]}}
{"op":"seen-load","seen":{"title":"项目组(3)","group":true,"bubbles":[]}}
{"op":"bridge-tick","tick":{"elapsed_ms":1000,"screen":{"title":"主控","rows":[{"side":"L","text":"前一条消息"},{"side":"R","text":"已处理"},{"side":"L","ocr":"材料.txt","attachment":{"name":"材料.txt","data":"ZXhhbXBsZQo="}},{"side":"L","text":"@codex 请打包这份材料"}]}}}
{"op":"seen-export","seen":{"title":"主控"}}
{"op":"advance","seconds":4}
{"op":"assistant","assistant":{}}
{"op":"dispatch-peek"}
{"op":"ack","id":"notice-req-000000000002-1"}
{"op":"runtime-status"}
{"op":"compute","id":"req-000000000002","task":"ZIP打包"}
{"op":"runtime-status"}
{"op":"assistant","id":"req-000000000002","assistant":{"use_result":true}}
{"op":"advance","seconds":3}
{"op":"dispatch-peek"}
{"op":"ack","id":"out-000000000003"}
{"op":"runtime-status"}
{"op":"status"}
```
