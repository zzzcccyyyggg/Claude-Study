# 在三个分区之间往返一份附件

运行 [虚拟机文件示例](../scripts/vm_files.py)，可以从两位合成私聊联系人各发送一份文本，检查通信区、隔离区和算力站能否把文件交回原会话。示例使用本机临时客机文件区，文件内容由脚本生成。全程离线，无需微信登录、远程主机或虚拟机镜像。

要从隔离区助手逐步发起操作，请看[助手查任务和客机取件](ASSISTANT-VM.md)。该入口将站端暂存、客机复制、站端成果和工作区取件分开核对。

要一次同步整批附件，请看[项目同步与备份取回](ASSISTANT-SYNC.md)。项目与文件复制共用同一份临时客机磁盘。

[客机端口登记](ASSISTANT-VM-PORTS.md)也使用这台临时客机。关机时清空端口登记，磁盘上的文件仍可在本次站端会话内重新开机后取回。

同一临时站点还支持[工具链回执](ASSISTANT-TOOLCHAIN.md)。查询只读取本轮任务的输出，未开放通用执行接口。

## 运行示例

在仓库根目录执行以下命令。需要 Python 3 和 Go 1.26 或更高版本。脚本使用标准库，构建时关闭模块下载。

```sh
python scripts/vm_files.py
```

程序先用普通 `-offline-zones` 验证三个操作都被拒绝。随后以 `-offline-zones-vm` 启动新会话，启用多站模式，让两份附件同时在不同私聊排队。

- 一号站接收「主控」的附件。模拟助手已接收请求。停机后重新取件，助手沿用原请求接收结果，文件回到「主控」。
- 二号站直接处理「乙值班」的就绪请求。两个请求有各自的编号、站号、文件名和内容。
- 脚本核对每次放取的字节数和 SHA-256，再按原收件人逐字节比对附件。用另一会话的编号、切换到错误的站、撤销客机权限后放入、撤销文件授权后取件、再次取回或重复确认，均应收到 `action=error`。

正常结束时打印 57 次离线交互、2 个会话进程。两份文本分别为 22 和 26 字节。两次确认后，`runtime-status` 返回的 `files.results` 应为 0。会话退出后脚本还会检查临时目录是否已清空。

## 逐步复测

用 `go run ./cmd/station -offline-zones-vm` 启动一个全新会话，每次输入一行 JSON。下面的 `b2sK` 是文本 `ok` 加换行符 LF 的 Base64 表示，共 3 字节。

```jsonl
{"op":"message","message":{"id":"file-demo","title":"主控","side":"L","attachment":{"name":"测试.txt","data":"b2sK"}}}
{"op":"message","message":{"id":"caption-demo","title":"主控","side":"L","text":"@codex 请核对附件"}}
{"op":"advance","seconds":4}
{"op":"dispatch-peek"}
```

保留 `advance` 返回的 `items[0].id`，它是本次文件往返的请求编号。`dispatch-peek` 返回的 `id` 用于确认「已开始处理」通知。把下面的中文占位符分别替换为对应编号。

```jsonl
{"op":"ack","id":"通知编号"}
{"op":"vm-files","mode":"put","id":"请求编号","slot":1}
{"op":"vm-files","mode":"stop","id":"请求编号","slot":1}
{"op":"vm-files","mode":"get","id":"请求编号","slot":1}
{"op":"advance","seconds":3}
{"op":"dispatch-peek"}
```

| 操作 | 返回的 `action` | 核对内容 |
| --- | --- | --- |
| `put` | `vm-stored` | `requests` 包含 `vm.ensure` 和 `vm.files.put`。`bytes` 应为 3 |
| `stop` | `vm-stopped` | 可选。保留本轮客机文件，随后取件时重新检查就绪状态 |
| `get` | `completed` | `requests` 包含 `vm.ensure` 和 `vm.files.get`。`slot`、`bytes`、`sha256` 应与放入时一致 |
| `dispatch-peek` | `outbox` | `request` 对应原请求，`to` 为「主控」，`attachment.name` 为「测试.txt」，`attachment.data` 为 `b2sK` |

`requests` 中还可能出现状态检查、普通文件放取和清理操作。上面的示例在关机状态下放取，两次都会在 `status` 后看到 `vm.ensure`。省去中间的 `stop` 时，取回已运行客机的附件只查看一次状态，跳过开机请求。取回后推进 3 秒，供隔离区出件完成稳定性检查。最后用 `outbox` 的投递编号确认。再次读取时应无待投递的结果。

```jsonl
{"op":"ack","id":"投递编号"}
{"op":"dispatch-peek"}
```

## 助手已接收请求时

前面的手动示例直接处理队首。要测试助手路径，在 `put` 前发送 `{"op":"assistant","id":"请求编号","assistant":{}}`，确认 `next=wait` 且 `can_compute=true`。在 `get` 成功后、推进 3 秒前，发送 `{"op":"assistant","id":"请求编号","assistant":{"use_result":true}}`。应在同一个助手回合看到 `next=completed`。

放取只接受已就绪的单附件请求，使用当前工作区允许的站号。可用 `{"op":"station-mode","mode":"multi"}` 在预置会话启用两站。聊天正文不能指定客机路径或触发管理操作。`stop` 用于本次会话内的复测，结束站端进程后临时目录随之清理。请仅输入合成数据。

## 三区如何协作

| 环节 | 可观察结果 | 实现 |
|---|---|---|
| 微信通信区 | 收到附件和说明，入队并确认原联系人，取件后复核出件内容与收件人 | [消息与回执](../cmd/station/zones.go)、[独立文件通道](../cmd/station/zones_transfer.go) |
| 隔离区 | 按请求号、文件授权、目标站和当前权限派发。拒绝以另一台站或另一轮请求取件 | [会话绑定](../cmd/station/zones_vm_route.go)、[站点选择](../workspace/stations.go) |
| 站点与客机 | 网关协商文件能力，站端处理临时中转文件，通过多路流访问独立的客机文件区 | [网关策略](../gate/local_vm_files.go)、[放取操作](../cmd/station/zones_vm_files.go)、[客机文件服务](../cmd/station/zones_vm_guest.go) |

留存的 `pc` 客户端在 `pc vm 放` 与 `pc vm 取` 前会检查能力并按需启动客机。状态为 `off`、`starting` 或 `configuring` 时才发出 `vm.ensure`。正在关机或状态异常时拒绝本次复制。放入时由站侧 `put` 中转到 `vm.files.put`，取回时先 `vm.files.get` 再通过站侧 `get` 读取。关机只发出 `vm.stop`，通过站端主动上报的状态确认关机。脚本返回的 `requests` 还包括状态查询、临时文件回收以及大文件的分块操作。取回时使用站端实际读出的内容，长度和摘要必须与放入时一致。

`vm-files` 是本项目用来串联三区的离线事件。来件限一份，最大 20 MiB。程序为每一轮生成独立的客机路径，回传采用通信区接收时确定的文件名。客机临时文件区的容量为 64 MiB，模拟关机后保留文件，退出站端时清理。这个入口没有快照恢复、宿主机命令执行、真实微信连接或硬件虚拟化。普通入口仍仅允许固定任务。

## 复测权限

在首次 `put` 前输入第一行，工作区仅保留固定任务权限。此时尝试 `put` 应返回 `error`。第二行恢复临时客机权限，再对同一请求放入文件。

```json
{"op":"admin","admin":{"argv":["compute","set","ws01"],"payload":{"tiers":["task"]}}}
```

```json
{"op":"admin","admin":{"argv":["compute","set","ws01"],"payload":{"tiers":["task","native"]}}}
```

通信区的文件通道单独检查。放入后发送 `{"op":"file-unlink"}`，此时 `get` 也应返回 `error`。发送 `{"op":"file-link"}` 后，同一回合可继续取件。

更多示例见[三个分区的交互](ZONES.md)、[助手请求与收取](ASSISTANT.md)和[附件交付确认](CLAIMS.md)。
