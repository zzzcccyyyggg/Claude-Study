# 从管理员请求到微信桥人工接管

[第 74 组联调](../scripts/assistant_mode_tree.py) · [模式与序号](ASSISTANT-MODE.md) · [心跳](ASSISTANT-HEARTBEATS.md) · [会话恢复](STORE.md)

管理员点了人工接管，微信桥仍显示自动，应该看哪一处？先看管理请求，再看通信区的暂停标记，最后看微信桥确认过的序号。三者分别写入，允许短时间不同步。工作区助手已取回的算力站成果在这期间仍归原会话。

在仓库根目录运行 `python scripts/assistant_mode_tree.py`。脚本只用合成消息和临时目录。共 65 次交互，三个进程分别执行 19、17、29 步。

1. 原私聊提交两份附件。隔离区助手交给二号站打包，取回 ZIP 后等待确认。管理员请求暂停。脚本先检查损坏的 JSON 和布尔序号，再用同名目录依次阻止写入暂停标记、确认序号。第一次失败后仍为自动，第二次失败后已经暂停，序号仍待确认。
2. 重启并换一个新运行目录。微信桥补记序号。桌面端恢复自动后，重复读到旧序号不会再次暂停。管理员发出更新的请求，下一轮暂停并发布心跳。
3. 再次重启。主控私聊发出 `/继续`，取回原成果并核对压缩包内容。脚本检查其他会话无法领取，确认后不能重复领取，三个进程合计只发出一次 `run`。

## 本机观察

解压 Windows 体验包，在 `station.exe` 所在目录打开 PowerShell。会话目录可复用，运行目录必须是尚未创建的独立路径。每次启动选择新目录，程序不会接管已存在的家目录。

```powershell
$case = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $case | Out-Null
.\station.exe -offline-zones-store "$case\session" -bridge-runtime "$case\first"
```

逐行输入以下事件。管理命令先写请求，此时 `pending` 为真。轮询后模式切为 `manual`，序号记入回执。桌面端恢复后，下一次轮询应返回 `stale`，实际模式保持 `auto`。

```jsonl
{"op":"admin","admin":{"argv":["wxbridge-mode","ws02","manual"]}}
{"op":"mode-status"}
{"op":"mode-poll"}
{"op":"bridge-pause","params":["off"]}
{"op":"mode-poll"}
{"op":"bridge-tick","tick":{"elapsed_ms":10000}}
```

按 Ctrl+Z 再按回车结束进程。查看文件并重新启动，输入 `{"op":"mode-status"}` 可核对上次的模式和已处理序号。

```powershell
Get-ChildItem -LiteralPath "$case\first" -Force -Recurse -File
.\station.exe -offline-zones-store "$case\session" -bridge-runtime "$case\second"
```

## 各文件何时生效

以下路径相对于 `-bridge-runtime` 指定的目录。示例中通信区编号和用户名均为 `ws02`，自定义用户名只改变家目录。

| 相对路径 | 写入者与含义 |
| --- | --- |
| `etc/workspace-mgr/wxbridge/ws02/mode.json` | 管理端写入 `mode` 和毫秒序号 `seq`。停机时也能提交。写入失败返回管理错误码 6，不替换上次请求。 |
| `home/ws02/.wxbridge/pause` | 微信桥、桌面暂停命令或主控聊天指令改变该标记。存在表示人工接管。桌面 `status` 只读取标记，不确认管理请求。 |
| `home/ws02/.wxbridge/modeseq.json` | 微信桥在成功切换后记录 `seq`。从未处理过时可接收序号 0。之后只接受更大的非负整数，同一毫秒的重复请求也会过期。 |
| `home/ws02/.wxbridge/status.json` | 主循环最近发布的心跳，供管理面板读取。暂停标记改变后，心跳可暂时保持原样。 |

`mode-status` 查询上次已知状态。`mode-poll` 显式轮询。启用运行目录时，`message`、通过校验的 `observe` 和 `bridge-tick` 在各自的处理阶段读取控制文件，沿用停机、空闲和退避判断。读到缺失或无效的请求会清空待处理项，保留当前暂停状态和有效回执。未被观察到的外部修改不会随会话恢复。

## 恢复与范围

- 参数也适用于 `-offline-zones-empty-store`、`-offline-panel-store` 和 `-offline-panel-empty-store`。参数放在存档目录之后，与 `-bridge-homes`、`-publish-homes` 三选一。事件和网页都不能传入运行路径。
- 第 30 版会话记录本轮的通信区编号、分配代次、模式、序号和两次写入的结果。中断恢复沿用当时的观察值，不重读旧目录。输入文件的额外字段、路径和系统错误文本不进入模式记录。
- 保留家目录时移除管理请求，直至删除家目录才移除该桥的暂停标记、回执和心跳。此行为在持久会话中复测，普通主机目录导出对已退役家目录的保留范围尚未核实。
- Windows 和断网 Linux 各有 247 组、1,207 步与原函数一致。另各有 6 组、15 步存在差异。离线读入上限为 4,096 字节，序号限于非负有符号 64 位整数。原函数能接受部分更长文件和更大整数。Linux 本地控制文件权限为 `0600`，原样本为 `0644`。
- [文件读写](../wxbridge/mode_tree.go)和[事件回放](../cmd/station/zones_mode_tree.go)仅操作离线目录。未接入真实微信、外部助手服务或生产主机。
