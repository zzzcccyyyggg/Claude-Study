# 用 workspace-ctl 管理离线副本

`workspace-ctl --offline-root ABS [--] 子命令` 会读写显式指定的本地合成目录。目录中须已有 [v1 工作区清单](WORKSPACE-STATE.md) `var/lib/workspace-ctl/state.json`。`--offline` 仍只输出计划。离线副本命令不会启动系统服务、变更账号或权限归属、读取密钥、联系网关或访问网络。

## 可直接复测的例子

在仓库根目录打开 PowerShell 7，用以下命令创建一个新的临时目录。示例中的工作区和通信区都是合成记录。

```powershell
$base = [System.IO.Directory]::CreateTempSubdirectory("workspace-demo-").FullName
$root = Join-Path $base 'host'
$state = Join-Path $root 'var/lib/workspace-ctl'
$config = Join-Path $root 'etc/workspace-mgr'
New-Item -ItemType Directory -Path $state, $config | Out-Null
@'
{"version":1,"workspaces":{
  "ws01":{"user":"lab_work","port":6768,"state":"running","createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"},
  "ws02":{"user":"lab_comm","port":6769,"state":"running","role":"comm","target":"ws01","contact":"示例","link":{"enabled":true,"paired":true},"createdAt":"2026-01-01T00:00:00Z","updatedAt":"2026-01-01T00:00:00Z"}
}}
'@ | Set-Content -LiteralPath (Join-Path $state 'state.json') -Encoding utf8NoBOM
@('COMM=private,group','COMPUTE=task','COMPUTE_STATIONS=3') |
  Set-Content -LiteralPath (Join-Path $config 'limits.conf') -Encoding utf8NoBOM
$ctl = Join-Path $base 'workspace-ctl.exe'
go build -o $ctl ./cmd/workspace-ctl
'{"contacts":[{"name":"示例","agent":"codex"}],"groups":[{"name":"项目组","self":"助理","members":["甲"]}]}' | & $ctl --offline-root $root set-contacts ws02
& $ctl --offline-root $root wxbridge-mode ws02 manual
& $ctl --offline-root $root set-component ws02 wxbridge off
& $ctl --offline-root $root set-component ws02 wxbridge on
& $ctl --offline-root $root wxbridge-status ws02
@('COMM=private','COMPUTE=task','COMPUTE_STATIONS=3') |
  Set-Content -LiteralPath (Join-Path $config 'limits.conf') -Encoding utf8NoBOM
& $ctl --offline-root $root fw-compat
& $ctl --offline-root $root fw-compat
'{"mode":"multi","labels":{"2":"预留"}}' | & $ctl --offline-root $root compute stations ws01
& $ctl --offline-root $root compute status ws01
& $ctl --offline-root $root status ws01
go run ./cmd/station -offline-host-import $root (Join-Path $base 'session')
go run ./cmd/station -offline-host-export (Join-Path $base 'session') (Join-Path $base 'restored')
& $ctl --offline-root (Join-Path $base 'restored') compute status ws01
```

导入和导出应识别两个分区和一条配属。`wxbridge-status` 会返回 `absent`，因为示例没有运行微信桥。`manual` 是发送给微信桥的请求，实时状态仍以通信区自己的心跳文件为准。给 2 号站写备注也不会新增配对。

## 对照原版

下表中的 Python 文件位于[原始部署目录](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/)。Go 入口只接受下列操作，其他子命令返回 2。成功时标准输出是一行含 `ok` 和 `data` 的 JSON，失败时含 `ok`、`code`、`step` 和固定 `message`。标准输入只供有请求体的命令使用。

| 命令 | 依据与行为 |
| --- | --- |
| `set-contacts ws02` | `contacts.py`、`state.py:710`、`role.py`。标准输入最多 16384 字节。校验私聊和群聊，并按 `limits.conf` 保留未安装功能的原名单。保存后同步 `contacts.json`、`target-home` 和 `off`，保留 `mode.json`。 |
| `fw-compat` | `compat.py:185–206,236–259`、`role.py:123–154`、`features.py:25–40`。按编号刷新通信名单和[已有的固定任务策略与站点清单](WORKSPACE-COMPUTE-LIMITS.md)。无编号参数，无请求体。 |
| `set-component ws01 desktop\|rdp\|files on` | [components.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/components.py#L59) 中停止和失败状态只保存选择的分支。`applied` 固定为 `false`，不执行单元操作。 |
| `compute set ws01` | [compute.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/compute.py#L816) 的固定任务授权。标准输入最多 4096 字节，写入 `policy.json`。 |
| `set-component ws02 wxbridge on\|off` | `components.py`、`state.py:851`。只接受运行、停止或失败的通信区。`off` 文件存在表示关闭。`applied` 表示控制文件落盘完成。 |
| `wxbridge-mode ws02 manual\|auto` | `wxmode.py`。只写带毫秒序号的 `mode.json`。空白目录如需导入 `station`，先用名单或组件命令生成完整控制文件。 |
| `wxbridge-status ws02` | `cli.py`、`homefile.py`。从记录中的用户名找到 `home/<用户>/.wxbridge/status.json`，最多读 4096 字节，只返回允许的状态、原因、年龄和计数等字段。 |
| `compute stations ws01` | `compute.py:182,508,537,553,942`。标准输入最多 4096 字节。写入管理目录的模式和备注。已有运行目录时同步 `run/workspace-compute/ws01/stations.json`，沿用其已登记槽位，按期限重新计算过期标志。 |
| `compute status ws01` | `compute.py:211,508,553,1011,1131–1211`。只读设置、已登记电脑和历史传输，兼容原面板的一号站顶层字段。允许查询带索引的离线副本。 |
| `status ws01` | [只读查询指定工作区](WORKSPACE-RECORD-STATUS.md)，返回 14 个存档字段和范围标记。可读取带索引副本和内存样本，有配置时另列[智能体安装状态](WORKSPACE-AGENT-STATUS.md)。 |
| `set-resources ws01` | `resize.py`、`resources.py`、`state.py:786`。标准输入最多 512 字节。仅停止或失败状态可调整。先改已有受管单元，最后提交清单。 |

## 停机组件和固定任务授权

在普通合成副本上操作。下面的例子假定 `ws01` 已经安装过桌面，当前记录为 `stopped` 或 `failed`，且主机配置明确允许 `COMPUTE=task`。示例的最后一条写入会清空这个工作区的已选档位。

```powershell
& $ctl --offline-root $root -- set-component ws01 desktop on
& $ctl --offline-root $root -- set-component ws01 rdp on
& $ctl --offline-root $root -- set-component ws01 files on
& $ctl --offline-root $root -- status ws01
'{"tiers":["task"]}' | & $ctl --offline-root $root -- compute set ws01
& $ctl --offline-root $root -- compute status ws01
'{"tiers":[]}' | & $ctl --offline-root $root -- compute set ws01
```

- `desktop` 和 `rdp` 需要 `setupVersion ≥ 1`，打开远程桌面前要先选中桌面。`files` 独立。成功返回 `on=true`、`applied=false`。关闭组件或在运行状态改变这三项需要实际操作服务，因此当前目录入口拒绝。微信桥有自己独立的控制文件。
- [策略写入](../workspace/offline_task_policy.go)只允许 `[]` 或 `["task"]`。启用或清空不会创建站点、写入密钥、改变已有备注、配对期限、首选站号或伪造在线状态。主机上限不明确、输入无效、旧清单冲突、索引已存在、读入过程中清单或上限变化时拒绝写入。
- 原版可以先有授权文件，再配对电脑。[首次导入](../cmd/station/zones_host_policy.go)仅给普通、无索引且没有其他站点记录的独立策略补一份内存空登记表。源目录不变。首次导入必须明确声明任务上限。如果已明确关闭，策略里的两份权限列表必须同时为空。已有索引、历史和角色模板沿用原校验，不猜测缺失站点或配对。
- [组件对照](../scripts/workspace_component_compare.py)共 9 组原版输入，保存 5 次、拒绝 4 次。另测 3 个关闭请求和 2 次索引保护，往返文件数为 4 → 19 → 19 → 19。[策略对照](../scripts/workspace_task_policy_compare.py)共 15 组输入，5 次写入与归档函数的文件字节一致，10 次拒绝。另测 5 次索引保护。三轮独立策略往返各 5 → 20 → 20，二号站已有登记的两轮各 9 → 21 → 21。

```powershell
python -I -B -X utf8 scripts/workspace_component_compare.py --roundtrip --json
python -I -B -X utf8 scripts/workspace_task_policy_compare.py --roundtrip --json
```

## 查看 Windows 电脑对应的算力站

`workspace-ctl --offline-root ABS -- compute status ws01` 对应[管理面板查询](ORIGINAL-MANAGEMENT-API-AUDIT.md)生成的命令。可在修改模式后复查，也可直接查看 `station -offline-host-export` 生成的副本。查询不读标准输入，不创建锁或目录，不改写清单、历史和索引。完整备份的摘要校验仍由 `station -offline-host-import` 负责。

**离线结果中的 `online` 固定为 `false`。** [原版控制器](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/compute.py)会向网关查询实时状态。此入口仅复原网关不可用时可由目录证明的部分，不把先前记录的在线、暂停或负载状态当作实时读数。

| 要核对的信息 | 读取位置和解释 |
| --- | --- |
| 整机功能与已选档位 | `limits.conf` 提供 `enabled`、`valid`、`server` 和 `maxStations`。`var/lib/workspace-compute/ws01/policy.json` 提供 `set`。关闭功能后仍能查到原选择。显示某一档不会开启相应执行权限。 |
| 模式、备注和登记 | 管理目录的 `stations.json` 保留模式、备注和到期日。`run/workspace-compute/ws01/stations.json` 中的槽位作为离线登记依据。仅有备注不会显示已配对。有效期按查询时的 UTC 时钟重新计算，管理记录和发布记录的期限相互矛盾时返回 6。 |
| 等待配对 | 仅采用通过校验的 `study/stations/ws01.json` 里的合成申请，按期限判定 `waiting`。超出当前上限的已登记或仍在等待的槽位也会显示。不会打开 SSH 密钥、真实配对文件或网关套接字。 |
| 最近活动 | 仅给已登记的槽位读取管理目录中的 `seen.json`、`seen-2.json`、`seen-3.json`。保留合法的 `lastOnline` 和 `last_xfer`，不显示路径。顶层只镜像一号站。例如二号 Windows 电脑最后一次下载在 `stations` 中 `slot=2` 的记录内。 |

执行 `python -I -B scripts/workspace_compute_status_compare.py --roundtrip --json` 复测。[对照脚本](../scripts/workspace_compute_status_compare.py)校验归档摘要后只提取配置常量和状态计算函数，向原版函数提供内存文件、合成登记记录和不可用的网关。六组对照覆盖空配置、一号站、超出上限、功能关闭、无效设置和等待配对。另用离线 `station` 导入 7 个合成文件，导出带索引的 21 个文件，查询后重新导入全部 21 个文件。脚本另复制一份目录，截断发布清单，确认拒绝查询且不自动修改文件，再还原原字节并重试。共执行 9 次只读查询。

另用[留存的隔离区查询直接读取复原网关](COMPUTE-PROTO.md#原隔离区查询复原网关)。三次进程启动中对照五次在线回复和六次套接字不存在的情况。固定测试路径，不解析真实主机登记。

## 名单重名检查和导入后的归属

[原版管理器](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/state.py)的 `check_contacts`、`check_groups` 与[微信桥](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/run.py)的 `parse_contacts`、`parse_groups` 都用 Python `str.lower()` 检查重名。私聊名和群名共用一份名单，每个群各自检查成员。微信桥还会先去掉成员名开头多写的 `@` 或 `＠`。群名单有冲突时，原版微信桥会停用全部群，包括原有正常群。

`set-contacts`、清单导入、工作区路由和微信桥连接配置共用[名单比较规则](../workspace/roster_lower.go)。小写只用于比较，文件保留原文。以下第二列按 JSON 转义书写。

| 第一个名字 | 第二个名字 | 原版管理器的判定 |
| --- | --- | --- |
| `İstanbul` | `i\u0307stanbul` | 重名。大写带点 I 转成 `i` 和组合点 |
| `İstanbul` | `istanbul` | 可区分。两个联系人可分别配置助手 |
| `AΣ` | `aς` | 重名。这个位置使用词尾小写形式 |
| `AΣ` | `aσ` | 可区分。两个群成员保留原名 |

用合成目录实测，前述两种重名请求都返回 2，`state.json` 和 `contacts.json` 逐字节未变。用 `station -offline-host-import` 和 `-offline-host-export` 往返两份拒写后的目录和一份普通对照目录，均保留联系人、群成员及原工作区配属。名单能区分两个名字时，实际屏幕标题仍须通过独立的识别检查，标题无法区分时拒绝派发。

运行 `go test -count=1 ./workspace ./wxbridge -run 'Test(RosterNameKey|OfflineRosterLower|ConnectionRosterLower)'` 可复测拒写、路由归属、重复导入和标题冲突。测试还按仓库已有的 Python 3.12 Unicode 15 表核对全部标量的小写映射及词尾上下文区间边界。

## 功能变更后刷新通信名单

如果副本还含固定任务策略，同一次刷新还会按 `limits.conf` 裁剪权限并更新已有的站点清单。此时 `scope` 为 `offline-contact-and-compute-files-only`，另按发生改动的工作区计 `computeLimits`。详见[关闭、恢复和失败重试的 8 轮原版对照](WORKSPACE-COMPUTE-LIMITS.md)。下面的例子只含通信名单。

`station` 导入时会用当前 `limits.conf` 核对已有控制文件。示例关闭群聊后，旧 `contacts.json` 仍含群成员，直接导入会失败。第一次运行 `fw-compat` 会将 `etc/workspace-mgr/wxbridge/ws02/contacts.json` 改成仅含私聊名单和 `"group": false` 的文件。第二次运行检测到字节相同，保留原文件。两次返回的 `data` 如下。

```jsonl
{"scope":"offline-contact-files-only","commControl":1}
{"scope":"offline-contact-files-only"}
```

- `commControl` 只在有改动时出现，值为已写入的通信区数量。`scope` 和可选的 `failed` 是离线入口补充的说明。原版定时任务还处理主机配置，这里手动刷新名单和已有的[任务上限](WORKSPACE-COMPUTE-LIMITS.md)，不启动定时器、网络或防火墙命令，也不重启微信桥。
- 刷新以清单里保存的联系人和群成员为准。恢复 `COMM=private,group` 后再执行一次，之前隐藏的群名单重新生效。`COMM=group` 会隐藏私聊，`COMM=off` 或重复、无效的 `COMM` 配置会同时隐藏两类名单。`state.json`、`mode.json`、`off`、`target-home` 和其他通信区文件都保持原样。
- 缺少控制目录时跳过。已有目录缺少名单时补写该文件。正在拆除的 `destroying` 区仍有目录就刷新，已拆除的 `destroyed` 区跳过。新文件沿用离线副本的私有写入方式，已有文件替换时保留原权限。
- 单个区域无法安全读写时，其他区域继续处理。即使返回 `ok: true`，也应检查 `data.failed`。例如 `"failed":["ws02"]` 表示该区的名单没有完成刷新。修复占用或链接后重试即可。若 `set-contacts` 已保存新选择但同步失败，这一步能补写名单。其他控制文件若也缺失，应重试原命令。

## 资源修改和故障恢复

在单独的资源测试目录中准备已停止工作区的清单、`proc/cpuinfo` 的 `processor` 行和 `proc/meminfo` 的 `MemTotal` 行。`etc/workspace-mgr/limits.conf` 可用 `HOST_RESERVE_MB` 指定保留量，默认 768 MiB。以下命令需要四核及至少 6144 MiB 可分配内存。

```powershell
'{"cpus":4,"memoryMB":6144}' | & $ctl --offline-root $resourceRoot set-resources ws01
```

与[归档模板](../recovered/original-deployment/usr/local/lib/workspace-mgr/templates/)对照，只有主服务、切片和文件服务使用资源占位符。该入口只替换这三个现有文件的对应配额项。缺失单元保持缺失，管理标记缺失或配额重复时拒绝写入。它保留其余配置，不重建整套模板，不执行 `daemon-reload`。含 `proc` 或普通单元文件的目录超出了 `station` 的[整机导入范围](HOST-FILES.md)。

- 单元写入或状态提交失败会按逆序恢复已替换的单元。如果回滚时又检测到文件变化，命令会报告回滚未完成。
- 名单和组件按原版先保存选择。若后续控制文件写入失败，修复离线目录后可重复同一命令。站点模式与备注也可重试发布。管理和运行清单出现到期时间冲突时需先核对来源。
- 目录必须是本地绝对路径，不能是卷根、网络共享或经链接跳转的路径。受管文件拒绝多重硬链接。写入时使用同目录临时文件和重命名。`.offline-ctl.lock` 串行化同目录的写命令，遇到占用返回 5。进程被强制终止后可能留下锁或未完成的多文件更新。
- 为保护带摘要或回放历史的备份，发现 `study/host.json` 或 `study/session.bin` 时拒绝写入。此入口只接受 `LoadNativeState` 支持的清单，不处理实际外部出口或凭据。

执行 `go test -count=1 ./workspace ./cmd/workspace-ctl -run OfflineRoot` 可复测目录读写、模式和名单往返、跨区配属、站点到期与补发、原模板字节对照、回滚和并发拒绝。Windows 账号缺少创建符号链接权限时，真实符号链接用例会跳过，重解析点属性和硬链接检查单独运行。

## 无网 Linux 客机复测

在 Windows 主机执行 `python -B scripts/workspace_qemu_smoke.py`。脚本沿用 [qemu_lab.py](../scripts/qemu_lab.py)，通过 `--runtime` 或 `REPRO_QEMU` 选择本机已有的 QEMU、内核、固件和 `base.cpio.gz`，可用 `--go` 指定 Go。缺少运行环境时会输出 `skipped: true`。显式指定的目录不完整时退出码为 1。

[客机验收脚本](../scripts/workspace_qemu_smoke.py)交叉编译 Linux amd64 的 `workspace-ctl` 和 `station`，在 RAM 中新建一次性客机。测试进程和两个程序都使用 UID/GID 1000，测试前确认没有附加组和有效特权，网络接口仅有 `lo`。以下检查只用客机内临时合成目录。

- 导入原版 `workspace_ctl` 包的解析与渲染函数，对照联系人和群名单、功能选项、清单规范化、微信桥心跳、算力站备注及三个单元模板。另以纯内存文件接口调用 `compat._refresh_comm_control`，对照多区刷新、错误隔离、重试、旧式名单、拆除中和已拆除状态的写入计数与名单字节。原版程序不执行管理命令。
- 用真实的 `station -offline-host-import` 和 `-offline-host-export` 检查旧名单导入失败，刷新后可往返导入导出，保留隐藏的群成员及独立模式请求。再核对启用全部功能后的 `ws02 → ws01` 配属、名单、已配对电脑及预留槽位。尝试写带索引的导出目录应被拒绝。
- 创建根目录、父目录和文件符号链接、硬链接和 FIFO，检查拒绝结果及原文件。借助管道在读取清单和提交之间制造状态冲突。保持原文件描述符打开，确认三个恢复后的单元与旧文件编号不同，字节和权限相同，且另一位编辑者的清单被保留。再提交一次有效资源请求并与原版 `render.render_text` 的输出逐字节比较。

完整验收会调用 `workspace-ctl` 72 次、`station` 9 次。原有五次 `compute status` 覆盖普通目录、带索引副本、合成历史记录的符号链接和硬链接拒绝，以及换回普通文件后恢复。客机内检查查询前后目录的文件内容相同。汇总中的 `comm_refresh` 记录六轮多区写入数，预期为 `[2,1,3,3,3,0]`。第一轮跳过一份被占用的名单，第二轮只补写它，随后依次验证仅群聊、重复配置、功能恢复和重复运行。

2027-01-01 实测原版模块版本为 `5.3.30-compute55`。当时的流程运行 `workspace-ctl` 26 次、`station` 2 次，导入 7 个文件、导出 29 个文件。6 项路径拒绝检查、链接心跳过滤、名单同步失败重试和 3 个单元的回滚及重新提交均通过，客机与 QEMU 退出码均为 0。输出另含程序和客机镜像的 SHA-256。此流程没有启动 systemd 服务、安装主机账号或进行跨机配对。

v0.1.65 在 2027-01-02 复测同一版本的原版模块。客机无网卡，UID 为 1000。`workspace-ctl` 57 次和 `station` 6 次均完成。新增的 11 次 `status wsNN` 查询后，含 29 个文件的目录通过索引复导入。停用不可信内存样本的四种情形和五个 Go 测试均通过，六轮刷新写入 `[2,1,3,3,3,0]`。完整流程导入 7 个文件、导出 29 个文件，筛选流程分别为 5 个和 25 个。路由顺序为 `ws02 → ws01`。路径拒绝、心跳过滤、同步重试、回滚再提交和明文对照均通过。客机与 QEMU 均正常退出。

v0.1.66 保留上述 57 次和 6 次调用，新增 15 次控制器调用及 3 次站端导入导出。额外的副本先拒绝单独开启远程桌面，再依次保存三个开关，按启用、清空、再启用的顺序核对授权。归档前后文件数为 5 → 20 → 20，始终没有已配对电脑。14 个顶层工作区测试和其中 6 个链接子例均实跑，无跳过。

v0.1.67 在无网 Linux 客机完成 80 次 `workspace-ctl`、15 次 `station` 及 19 个工作区顶层测试，包含 8 个链接子例。新增的[任务上限刷新](WORKSPACE-COMPUTE-LIMITS.md)在未配对副本中先关闭，再重新启用，分别重复运行一次。四次改动计数为 `[1,0,1,0]`。两轮均检查初次导入、带索引的导出与复导入。没有新增配对或恢复旧授权。

v0.1.68 增加[混合配置 23 组](WORKSPACE-INSTALLED-PROFILE.md)和[未发布清单恢复](WORKSPACE-REPUBLISH.md)。工作区客机检查另含资源配置、初次预留端口和过期保护，详见[本版复测](VALIDATION-0.1.68.md)。

v0.1.69 可从普通和带索引的副本[只读列出静态通道](WORKSPACE-FILES-LIST.md)。[第 85 组](WORKSPACE-FILES-DELIVERY.md)把这份结果作为演示脚本的数据源，验证两区的收件人和成果归属。

v0.1.70 增加只读 [`host-status`](WORKSPACE-HOST-STATUS.md)，从已保存的目录核算容量、装机功能和端口组。缺少处理器或内存样本时不读取运行复原程序的电脑。

[已拆除目标的汇总](WORKSPACE-RETIRED-SUMMARY.md)只适用于有明确关闭证据的历史记录。站端导入和单区管理仍须完整的有效关联。
