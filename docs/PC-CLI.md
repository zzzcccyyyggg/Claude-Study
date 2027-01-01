# `pc` 命令行

[返回首页](../README.md) · [站端功能表](COVERAGE.md) · [待办清单](../TODO.md#p2-原版差异与兼容性)

仓库现在包含一个 Linux 用户端 `cmd/pc`。它连接当前工作区的 `compute-gate` Unix 套接字，使用与原版 `/usr/local/bin/pc` 相同的长度前缀 JSON 帧。命令只提交预定义的站端操作，不执行用户提供的 Shell 字符串。

[原版入口对照](PC-SOURCE-PARITY.md) · [传输复测](PC-TRANSFER.md) · [原版 Python 与 Go 联测](PC-TRANSFER-LAB.md) · [客机环境变量来源](VM-AGENT-ENVIRONMENT.md)

## 支持的操作

```sh
pc status
pc --站 2 status
pc --json --站 2 status
PC_STATION=2 pc status
pc tasks
pc run [--bg] 任务 [参数 ...]
pc run 图片批量 转格式 png 素材/a.jpg 素材/b.jpg
pc exec [--bg] [--timeout 秒] -- 命令 参数 ...
pc exec -- printenv TZ LANG LANGUAGE
pc exec -- env
pc wait 任务编号
pc cancel 任务编号
pc sync [--dry-run] [--with-git] 项目目录
pc --json status
pc 站
pc 用 2
pc jobs
pc ls [路径]
pc du [路径]
pc mv 来源 目标
pc rm [-r] [-f] 路径…
pc put [-rf] 本地来源... 算力站路径
pc get [-ryf] 算力站来源... [本地路径]
pc vm ensure
pc vm stop
pc vm connect
pc vm 打开 http(s)://127.0.0.1[:端口]/路径
pc vm 放 [--yes] 素材/文件 虚拟机文件或目录/
pc vm 取 [--yes] 虚拟机文件
pc port
pc port --列出
pc port 8123
pc port 8123 --关
pc port list
pc port open 8123
pc port close 8123
pc toolchain list
pc toolchain add go@1.26
pc toolchain rm go@1.26
pc toolchain apt jq sqlite3
pc toolchain apt --组 基础
pc toolchain apt --组 浏览器
```

套接字默认是 `/run/compute/gate.sock`，也可以用 `PC_SOCKET` 或 `COMPUTE_GATE_SOCKET` 指定绝对路径。`pc --站 N 命令…` 和 `PC_STATION=N pc 命令…` 只为当前命令选择一到三号站，不写当前站状态。没有一次性选择时，`pc 用 N` 会把当前站号保存到用户状态目录，并把连接映射到 `gate.sock`、`gate-2.sock` 或 `gate-3.sock`。Linux 默认状态文件是 `~/.local/state/pc/station`，目录和文件使用私有权限。状态文件缺失或损坏时回到一号站。

命令退出码与原版一致。成功为 `0`，参数或用法错误为 `2`，本地算力站不在线为 `3`，其他失败为 `1`。工具链输出等待读取时收到中断会返回 `130`。`PC_SOCKET` 和 `COMPUTE_GATE_SOCKET` 仍优先于站点选择，便于测试时指定明确的套接字。

[`toolchain`](PC-TOOLCHAIN.md) 先核对当前站和能力，再提交一次请求。`add` 附带客户端固定版本和 SHA-256。读取按 256 KiB 分块，每次调用最多接收 32 MiB 原始输出。文本模式被中断后，用同一站的 `pc wait 任务编号` 续读。`--json` 从头读取整份结果，不消费文本进度。超时、取消、非零退出在两种格式下均返回失败。工具可用性由客机版本和策略决定。`port` 只管理虚拟机回环端口。

`exec` 的直接 CLI 只开放无项目、无环境的固定检查。允许 `pwd`、`true`、`false`、`sleep` 0 到 30 秒，总长度受限的字面量 `echo`，以及 `printenv` 和无参数 `env` 查询。它们只读取客机生成的环境，不暴露调用端进程的环境。必须用 `--` 结束选项，禁止项目目录、自定义环境注入、Shell、脚本解释器和其他程序。前台调用会读取 `exec.read` 分段直到终态，核对连续偏移、任务编号、用时和退出状态，最多保留 32 MiB 输出，`--bg` 返回 `vm-` 任务编号，随后可用 `pc wait` 或 `pc cancel`。项目文件核验仍由助手回合按联系人、工作区和站点授权提交。

`ls`、`du`、`mv` 和 `rm` 直接使用算力站文件夹协议。路径在客户端先按相对路径清洗，根目录不能移动或删除。`ls` 显示本地修改时间、大小和特殊项，`du` 单独提示部分统计。`mv 素材/甲.txt 成果/` 会保留文件名，目标已存在时拒绝覆盖。`rm -r` 才能删除文件夹，也接受 `-R` 和 `-Rf`。`rm -f` 只忽略站端明确返回的缺失项。多个路径会先一起检查，再逐项执行。普通拒绝后继续下一项，断线、超时或回执矛盾则停止。用 `--` 分隔以连字符开头的文件名。查询时加 `--json` 保留站端的 JSON 字段，多路径删除的扩展 JSON 按成功项逐行返回结果。全局 `--json` 可以放在命令前，也可以与 `--站 N` 一起放在一次性站点选择之前。

`put` 和 `get` 处理共享目录。`-r` 递归遍历普通文件，`-f` 允许覆盖。多来源按顺序传送，目标应为目录。`get` 默认按本次命令累计最多 100,000,000 字节，`-y` 或 `--yes` 可明确放宽。下载仍会检查本地剩余空间。

超过 256 KiB 后协商最多四条数据连接，逐块检查 SHA-256。支持压缩、断线续传和最终整文件校验。服务端以配额、文件系统和分块记录上限共同约束文件，详见[传输与数据范围](PC-TRANSFER.md)。

`vm ensure` 和 `vm stop` 只发送虚拟机开关机控制请求。普通输出分别是启动请求已发送或虚拟机已关机，`--json` 返回站端的确认对象。站端会根据当前权限、文件复制、项目同步和任务状态拒绝不安全的关机。

[`vm 放` 和 `vm 取`](PC-VM-FILE.md)保留 `vm put` 和 `vm get` 两个英文别名。两者使用 `vm.files.put/get` 协议，把算力站共享目录中的单个文件复制到虚拟机，或把虚拟机文件复制回算力站的 `成果` 目录。虚拟机路径默认位于 `/home/dev`，禁止目录穿越和私有控制目录。大于 100 MB 的复制需要 `--yes`，单文件上限为 8 GiB。回执中的路径、大小和安全文件名会在客户端再次核对。复制中按 Ctrl+C，客户端通过原站的第二条控制连接发送 `vm.files.cancel`，以退出码 130 结束。取消请求获接受、任务已结束和未能确认会分别提示。

[`vm connect`](PC-ROUTING.md) 默认先确认其他已配对站的能力，再从当前站开始检查各站。`--站 N` 或 `PC_STATION=N` 仅选择一站。流尚未就绪时只允许在安装命名空间内以普通账号、净化环境和固定 `/usr/local/bin/pc-agent --socket <path>` 交给代理维护。每站最多轮询 70 秒，现有流可以直接复用。

[`pc port`](PC-ROUTING.md) 查询和关闭只联系目标站。开启前查询其他有效站的登记，避免让同一端口归属两台机器。原版数字、`--列出`、`--关` 和英文别名均可用。流未就绪时先单独运行连接命令。离线回执沿用原版显示文字，实际只维护登记状态。

`vm 打开`（也支持 `vm open` 和 `vm 开`）先核对站端能力和虚拟机运行状态，只接受虚拟机回环地址，并通过 `vm.desktop.open` 交给已连接的虚拟机桌面。外部域名、用户信息、控制字符和非法端口会在客户端拒绝。

[`sync`](PC-SYNC.md) 扫描本地项目后先确认目标站、原生权限、同步能力和虚拟机状态，通过才锁定事务。试运行也会检查。默认排除 `.git` 和凭据目录，拒绝符号链接、特殊文件、路径穿越和超出项目上限的文件。`--dry-run` 只执行清单与计划，`--with-git` 才会纳入 `.git`。不超过 192 KiB 的文件使用内联 blob，更大的文件通过 `sync.put` 和 `xfer.pc` 分块、多路上传。提交前会核对计划中的摘要、删除项和备份项，提交失败不会自动重传不确定的事务。

`tasks` 输出 34 项固定任务清单，不会启动算力站。`run 图片批量` 将 2 至 20 份输入依次拆成固定图片任务，支持前台和后台回执。使用默认本地站点且工单号明确时，`wait` 和 `cancel` 可在本站明确回复查无任务后尝试其他已配对的可用站。显式选站和连接中断均不会触发跨站查找。详见[图片批量与选站](PC-SOURCE-PARITY.md)。

[回执和取件](PC-TASK-OUTPUT.md)列出前台、后台及延后取件的差异。`status` 会区分缺少配置目录和网关离线。`run`、`wait`、`cancel` 收到成功终态后校验成果，文件名须与任务编号和任务类型一致。

## 与原版 `pc` 的入口边界

当前用户端刻意分成两层。可以直接从终端调用的命令只依赖本地工作区套接字和当前站点状态。需要通信区、联系人、入件清单或助手回合授权的命令，仍由三区助手入口提交，避免脱离会话后把任意文件或任务发到错误的站点。

| 原版入口 | 当前复原位置 | 说明 |
| --- | --- | --- |
| `status`、`站`、`用` | 直接 `pc` CLI | 已实现站点选择、状态和活动任务数查询 |
| `ls`、`du`、`mv`、`rm`、`put`、`get` | 直接 `pc` CLI | 已实现共享目录管理、多个来源、递归、去重与断点续传 |
| `vm`、`port`、`toolchain`、`tasks` | 直接 `pc` CLI | 已实现受控请求和回执校验，真实 VM、工具链和跨机环境仍待实机验收 |
| `run`、`wait`、`cancel` | 直接 `pc` CLI，也可由 `cmd/station` 助手入口调用 | 直接 CLI 只接受固定任务并依赖当前工作区套接字。客户端拒绝空编号、控制字符、未知状态、任务类型不一致和 VM 范围编号。助手入口额外核对本轮联系人、入件和站点授权 |
| [`jobs`](PC-JOBS-DETAILS.md) | 普通客户端、受限的助手查单 | 终端显示编号、任务、状态与非空的步骤、说明。客户端 JSON 扩展和工作区管理查询保留前三项。 |
| `sync` | 直接 `pc` CLI，也可由 `cmd/station` 助手入口调用 | 直接 CLI 只读取本地项目目录并依赖当前工作区套接字。真实客机、跨机断点和工作区授权仍待实机验收 |
| `exec` | 直接 `pc` CLI，也可由 `cmd/station` 助手入口调用 | 直接 CLI 只接受无项目的固定检查和客机环境查询，禁止环境注入。助手入口可在本轮授权下核验项目文件。两者都禁止通用 Shell |
| `script` | 直接 `pc` CLI，也可由 `cmd/station` 助手入口调用 | 直接 CLI 支持单程序、`--bg`、`--并行 N` 和 `:::` 批次，仍只提交固定任务并核对回执。助手入口额外核对本轮文件、联系人和站点授权 |
| `vm connect` | 受控启动 `pc-agent` | `pc` 先核对已安装的 gate.sock 路由，再以固定 `/usr/local/bin/pc-agent --socket <path>`、普通账号和净化环境启动后台代理，轮询 `status.stream_connected` 最多约 70 秒。连接仍由 `pc-agent` 的 `stream.pc` 常驻流维护，依赖真实部署身份、配对令牌和跨机流。详见 [VM 连接审计](VM-CONNECT-AUDIT.md)，不能用本机回放代替 |

需要操作合成状态目录时使用 [`workspace-ctl --offline-root`](ISOLATION-PARITY.md)。仓库提供 `workspace-ctl --offline` 作为独立的计划检查入口。它只解析命令并输出 JSON 计划，明确标记 `execution: not-executed` 和 `hostEffects: none`，不会读取主机、调用 systemd 或改变账号、网络、挂载和文件状态。原版的真实执行仍依赖 root、系统账号、挂载、systemd 和真实主机状态，当前由主机安装与站端管理入口承载。上述差异和验收条件集中记录在 [TODO.md 的 S7](../TODO.md#p2-原版差异与兼容性)。

## 边界

当前命令已经覆盖状态、站点选择、作业查询、固定任务生命周期、受控 `exec`、项目同步、文件夹管理、`put/get` 文件传输、虚拟机开关机与单文件复制、端口控制和工具链请求。项目文件核验由三区助手入口授权，固定脚本批次另有直接 CLI 与协议测试。直接 `exec` 只允许固定本地检查，通用 Shell 执行不会开放。真实 Unix 套接字、真实账号和跨机器配对需要按 [TODO](../TODO.md) 的实机项目验收。`pc-agent` 在连接前还会核对 gate 套接字为 0660 单链接，并要求套接字与运行目录属主属组一致。
