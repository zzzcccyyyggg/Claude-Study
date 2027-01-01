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
'{"contacts":[{"name":"示例","agent":"codex"}]}' | & $ctl --offline-root $root set-contacts ws02
& $ctl --offline-root $root wxbridge-mode ws02 manual
& $ctl --offline-root $root set-component ws02 wxbridge off
& $ctl --offline-root $root set-component ws02 wxbridge on
& $ctl --offline-root $root wxbridge-status ws02
'{"mode":"multi","labels":{"2":"预留"}}' | & $ctl --offline-root $root compute stations ws01
go run ./cmd/station -offline-host-import $root (Join-Path $base 'session')
```

最后一条命令应识别两个分区和一条配属。`wxbridge-status` 会返回 `absent`，因为示例没有运行微信桥。`manual` 是发送给微信桥的请求，实时状态仍以通信区自己的心跳文件为准。给 2 号站写备注也不会新增配对。

## 对照原版

下表中的 Python 文件位于[原始部署目录](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/)。Go 入口只接受下列操作，其他子命令返回 2。成功时标准输出是一行含 `ok` 和 `data` 的 JSON，失败时含 `ok`、`code`、`step` 和固定 `message`。标准输入只供有请求体的命令使用。

| 命令 | 依据与行为 |
| --- | --- |
| `set-contacts ws02` | `contacts.py`、`state.py:710`、`role.py`。标准输入最多 16384 字节。校验私聊和群聊，并按 `limits.conf` 保留未安装功能的原名单。保存后同步 `contacts.json`、`target-home` 和 `off`，保留 `mode.json`。 |
| `set-component ws02 wxbridge on\|off` | `components.py`、`state.py:851`。只接受运行、停止或失败的通信区。`off` 文件存在表示关闭。`applied` 表示控制文件落盘完成。 |
| `wxbridge-mode ws02 manual\|auto` | `wxmode.py`。只写带毫秒序号的 `mode.json`。空白目录如需导入 `station`，先用名单或组件命令生成完整控制文件。 |
| `wxbridge-status ws02` | `cli.py`、`homefile.py`。从记录中的用户名找到 `home/<用户>/.wxbridge/status.json`，最多读 4096 字节，只返回允许的状态、原因、年龄和计数等字段。 |
| `compute stations ws01` | `compute.py:182,508,537,553,942`。标准输入最多 4096 字节。写入管理目录的模式和备注。已有运行目录时同步 `run/workspace-compute/ws01/stations.json`，沿用其已登记槽位，按期限重新计算过期标志。 |
| `set-resources ws01` | `resize.py`、`resources.py`、`state.py:786`。标准输入最多 512 字节。仅停止或失败状态可调整。先改已有受管单元，最后提交清单。 |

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

- 导入原版 `workspace_ctl` 包的解析与渲染函数，对照联系人和群名单、功能选项、清单规范化、微信桥心跳、算力站备注及三个单元模板。原版程序不执行管理命令。
- 用真实的 `station -offline-host-import` 和 `-offline-host-export` 往返检查 `ws02 → ws01` 的配属、名单、独立模式请求、已配对电脑及预留槽位。尝试写带索引的导出目录应被拒绝。
- 创建根目录、父目录和文件符号链接、硬链接和 FIFO，检查拒绝结果及原文件。借助管道在读取清单和提交之间制造状态冲突。保持原文件描述符打开，确认三个恢复后的单元与旧文件编号不同，字节和权限相同，且另一位编辑者的清单被保留。再提交一次有效资源请求并与原版 `render.render_text` 的输出逐字节比较。

2027-01-01 实测原版模块版本为 `5.3.30-compute55`。最终一轮运行 `workspace-ctl` 26 次、`station` 2 次，导入 7 个文件、导出 29 个文件。6 项路径拒绝检查、链接心跳过滤、名单同步失败重试和 3 个单元的回滚及重新提交均通过，客机与 QEMU 退出码均为 0。输出另含程序和客机镜像的 SHA-256。此流程没有启动 systemd 服务、安装主机账号或进行跨机配对。
