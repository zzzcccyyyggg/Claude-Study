# 通信区的心跳文件和管理面板

[第 73 组联调](../scripts/assistant_heartbeats.py) · [状态字段](BRIDGE-STATUS-FILE.md) · [主循环](CYCLE.md) · [完整主机目录](HOST-FILES.md)

工作区接到微信附件后，管理面板可能暂时读不到通信区的心跳。要区分最后一次写入时间、助手是否接单、二号站是否已完成工作。状态文件用来展示微信桥的观察结果。发消息、派单、领取和确认仍须检查配属、授权及当前会话。

## 一次运行看三个阶段

在仓库根目录执行 `python scripts/assistant_heartbeats.py`。脚本创建三个会话，共 85 次交互，结束时清理临时目录。

1. 微信桥首次轮询前没有状态文件。轮询后，磁盘上的 `ws02/.wxbridge/status.json` 与 `bridge-describe` 返回的心跳相同。主控私聊提交两份附件。4 秒后的即时快照能看到排队请求，此时管理端仍读到 4 秒前的心跳。
2. 在同一存档上只读挂接旧目录。依次让状态文件损坏、缺失、报告与当前工作模式相反的观察。管理端显示对应读数，实际工作模式、配对和文件权限保持不变。隔离区助手将两个文件交给二号站打包，取回成果。停止通信区后，面板隐藏状态，管理命令还能查看旧文件。
3. 重启后把存档中已发布的心跳写入新目录。任务已有成果，无法重复执行。原私聊领取并核对 ZIP，确认后再轮询，助手队列和待发数量均为零。

## 本机复测

以下 PowerShell 示例使用已解压的 Windows 体验包。示例目录需要单独保存，第一条命令只选择一个新的临时路径。每行 JSON 是一次输入，按 Ctrl+Z 再按回车退出。

```powershell
$case = Join-Path ([IO.Path]::GetTempPath()) ([guid]::NewGuid().ToString('N'))
New-Item -ItemType Directory -Path $case | Out-Null
.\station.exe -offline-zones-store "$case\session" -publish-homes "$case\homes"
```

```jsonl
{"op":"admin","admin":{"argv":["wxbridge-status","ws02"]}}
{"op":"bridge-tick","tick":{"window":"logged-out"}}
{"op":"advance","seconds":105}
{"op":"admin","admin":{"argv":["stop","ws02"]}}
{"op":"admin","admin":{"argv":["wxbridge-status","ws02"]}}
{"op":"panel-api","api":{"method":"GET","path":"/api/workspaces/ws02"}}
{"op":"admin","admin":{"argv":["start","ws02"]}}
{"op":"panel-api","api":{"method":"GET","path":"/api/workspaces/ws02"}}
```

首次读到 `absent`。轮询后停止通信区，管理命令仍读到 `logged-out`，年龄为 105 秒。停机时详情中没有 `wxbridge`，重启后详情重新显示这份旧记录。查看状态本身不刷新时间。

关闭命令行会话后，用本机浏览器打开下列命令输出的回环地址。第一种方式可以查看已有的状态目录，包括普通整机导出中的 `home`。第二种方式在另一份新目录写入会话自身的心跳。一次只启动一个面板。

```powershell
.\station.exe -offline-panel-store "$case\session" -bridge-homes "$case\homes"
.\station.exe -offline-panel-store "$case\session" -publish-homes "$case\next"
```

打开三区联调中的“微信桥状态”。“刷新微信桥状态”仅读取主循环当前状态。“推进 10 秒并轮询”推进离线时钟、处理到期消息和出件。它会在主循环要求写入时更新可写目录。只读目录的管理读数可以和主循环状态不同。

## 读写边界

| 入口 | 行为 |
|---|---|
| `-bridge-homes 已有目录` | 按通信区实际用户名读取固定的 `.wxbridge/status.json`。忽略工作区、自选路径和状态文件中的额外字段。缺失报 `absent`，损坏、超限或不可读报 `unknown` |
| `-publish-homes 新目录` | 只在新的独立目录内写入。首次连接取存档中已发布的心跳，后续在会话提交成功后更新。延迟写入等到离线时钟到期。写入失败返回 `heartbeat_error`，下一次提交再试，已完成的工作保留 |
| 不带目录 | HTTP 读取会话内最近发布的心跳。普通 JSONL 接口在首次轮询前继续提供组件估计值，便于复现已有联调。停机时管理命令保留最后一次心跳 |
| HTTP 列表 | 首次不附带读数，同时启动读取。15 秒内复用上次结果，到期先返回旧值再刷新 |
| HTTP 详情 | 与列表共用读数。3 秒后等待本次读取，已有读取进行时保留旧值。切换人工模式请求成功后，下一次查询可立即刷新 |

两种目录参数也支持 `-offline-zones-empty-store` 和 `-offline-panel-empty-store`，位于会话目录之后、可选的 `-table-tools` 之前。目录参数只在启动时解析，事件和网页不能指定路径。第 29 版已支持这两种参数。第 30 版另提供 [`-bridge-runtime`](ASSISTANT-MODE-TREE.md)，可同步管理请求、暂停标记和已处理序号。只读文件不能改变历史回放，也不会进入下一次提交的校验数据。

管理端只采纳状态、原因、年龄、人数、群数、名单异常和人工模式。状态文件最多 4,096 字节。Linux 逐级打开目录，拒绝链接、非常规文件和与家目录属主不同的文件。Windows 拒绝重解析点，无法验证 Linux UID。HTTP 缓存使用本机经过时间，文件年龄使用离线会话时间。使用另一个测试时钟产生的文件时，年龄可能与墙上时钟不同。

## 核对范围

留存的管理函数和本机读取器共用合成文件。Linux 353 例、Windows 341 例分别一致，包含重复字段、极端时间、损坏输入和不允许的用户名。另用两个通信区对照原面板的缓存逻辑，34 条序列共 925 步。上述数量互有重叠。未连接真实微信、宿主账户或线上工作区。

```sh
go test -count=1 ./workspace ./wxbridge ./cmd/station -run 'TestReadBridgeHome|TestHomeBridge|TestHeartbeat|TestPanelHeartbeat'
```

面板脚本测试使用本机 Node.js，未安装时会跳过脚本部分。Linux 的文件属主和管道测试需要在 Linux 中运行。
