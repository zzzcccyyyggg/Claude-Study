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
go run ./cmd/station -offline-host-import $root (Join-Path $base 'session')
go run ./cmd/station -offline-host-export (Join-Path $base 'session') (Join-Path $base 'restored')
```

导入和导出应识别两个分区和一条配属。`wxbridge-status` 会返回 `absent`，因为示例没有运行微信桥。`manual` 是发送给微信桥的请求，实时状态仍以通信区自己的心跳文件为准。给 2 号站写备注也不会新增配对。

## 对照原版

下表中的 Python 文件位于[原始部署目录](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/)。Go 入口只接受下列操作，其他子命令返回 2。成功时标准输出是一行含 `ok` 和 `data` 的 JSON，失败时含 `ok`、`code`、`step` 和固定 `message`。标准输入只供有请求体的命令使用。

| 命令 | 依据与行为 |
| --- | --- |
| `set-contacts ws02` | `contacts.py`、`state.py:710`、`role.py`。标准输入最多 16384 字节。校验私聊和群聊，并按 `limits.conf` 保留未安装功能的原名单。保存后同步 `contacts.json`、`target-home` 和 `off`，保留 `mode.json`。 |
| `fw-compat` | `compat.py:247–259`、`role.py:123–154`、`features.py:25–40`。离线仅复原通信名单文件刷新，按编号处理已有控制目录。无编号参数，无请求体。 |
| `set-component ws02 wxbridge on\|off` | `components.py`、`state.py:851`。只接受运行、停止或失败的通信区。`off` 文件存在表示关闭。`applied` 表示控制文件落盘完成。 |
| `wxbridge-mode ws02 manual\|auto` | `wxmode.py`。只写带毫秒序号的 `mode.json`。空白目录如需导入 `station`，先用名单或组件命令生成完整控制文件。 |
| `wxbridge-status ws02` | `cli.py`、`homefile.py`。从记录中的用户名找到 `home/<用户>/.wxbridge/status.json`，最多读 4096 字节，只返回允许的状态、原因、年龄和计数等字段。 |
| `compute stations ws01` | `compute.py:182,508,537,553,942`。标准输入最多 4096 字节。写入管理目录的模式和备注。已有运行目录时同步 `run/workspace-compute/ws01/stations.json`，沿用其已登记槽位，按期限重新计算过期标志。 |
| `set-resources ws01` | `resize.py`、`resources.py`、`state.py:786`。标准输入最多 512 字节。仅停止或失败状态可调整。先改已有受管单元，最后提交清单。 |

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

`station` 导入时会用当前 `limits.conf` 核对已有控制文件。示例关闭群聊后，旧 `contacts.json` 仍含群成员，直接导入会失败。第一次运行 `fw-compat` 会将 `etc/workspace-mgr/wxbridge/ws02/contacts.json` 改成仅含私聊名单和 `"group": false` 的文件。第二次运行检测到字节相同，保留原文件。两次返回的 `data` 如下。

```jsonl
{"scope":"offline-contact-files-only","commControl":1}
{"scope":"offline-contact-files-only"}
```

- `commControl` 只在有改动时出现，值为已写入的通信区数量。`scope` 和可选的 `failed` 是离线入口补充的说明。原版定时任务还处理主机配置，这里只手动运行一次名单刷新，不启动定时器、网络或防火墙命令，也不重启微信桥。
- 刷新以清单里保存的联系人和群成员为准。恢复 `COMM=private,group` 后再执行一次，之前隐藏的群名单重新生效。`COMM=group` 会隐藏私聊，`COMM=off` 或重复、无效的 `COMM` 配置会同时隐藏两类名单。`state.json`、`mode.json`、`off`、`target-home` 和其他文件都保持原样。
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

完整验收会调用 `workspace-ctl` 41 次、`station` 5 次。汇总中的 `comm_refresh` 记录六轮多区写入数，预期为 `[2,1,3,3,3,0]`。第一轮跳过一份被占用的名单，第二轮只补写它，随后依次验证仅群聊、重复配置、功能恢复和重复运行。

2027-01-01 实测原版模块版本为 `5.3.30-compute55`。当时的流程运行 `workspace-ctl` 26 次、`station` 2 次，导入 7 个文件、导出 29 个文件。6 项路径拒绝检查、链接心跳过滤、名单同步失败重试和 3 个单元的回滚及重新提交均通过，客机与 QEMU 退出码均为 0。输出另含程序和客机镜像的 SHA-256。此流程没有启动 systemd 服务、安装主机账号或进行跨机配对。

2027-01-02 复测同一版本的原版模块。客机无网卡，UID 为 1000。`workspace-ctl` 41 次和 `station` 5 次均完成，六轮刷新写入 `[2,1,3,3,3,0]`。完整流程导入 7 个文件、导出 29 个文件，筛选流程分别为 5 个和 25 个。路由顺序为 `ws02 → ws01`。路径拒绝、心跳过滤、同步重试、回滚再提交和明文对照均通过。客机与 QEMU 均正常退出。
