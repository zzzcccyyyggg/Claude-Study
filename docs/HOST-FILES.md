# 同时恢复工作区、通信区和算力站

从主机清单开始，保留原来的编号、自定义用户名及配属。每个通信区使用自己的名单、队列、微信画面基线和待确认记录，站点选择归对应工作区。所有操作都在用户指定的本机合成目录内进行。

## 先验证四个分区

在仓库根目录执行 `python -B scripts/host_files.py`。需要 Go 1.26+ 和 Python 3.10+。这个[示例](../scripts/host_files.py)会创建临时目录，结束后自动清理。

| 路径 | 开始时 | 恢复后核对 |
| --- | --- | --- |
| 甲通讯区 ws02 → 甲工作区 ws01 → 二号站 | 保留待确认的文字，文件通道关闭，通讯区停机 | 开机后确认消息，仍使用二号站。不能领取乙区回执 |
| 乙通讯区 ws04 → 乙工作区 ws03 → 一号站 | 文件通道已授权，助手已收到附件任务 | 从等待继续，检查一号站返回的文件摘要。重启后原回执只能确认一次 |

测试分别通过原格式和附带历史的备份恢复。它会移除源仓和中转目录，再打开目标会话。另用只有主机配置和控制文件的目录检查旧记录兼容性。

## 选择保存内容

| 命令 | 保留什么 | 适用场景 |
| --- | --- | --- |
| `-offline-host-export` | 原版文件格式和本机辅助索引，不含操作历史 | 检验原版字段、名单、站点与支持的队列状态。导入后重新累计事件 |
| `-offline-host-backup` | 上述主机配置及本机会话历史 | 保留原任务编号、原回执及可重放的事件。仍受原会话容量限制 |
| `-offline-bridge-export` | [单个通信区](BRIDGE-FILES.md) | 只检查一个通信区，将它放入默认演示配属 |

关闭占用记录的面板或命令行。Windows 下可在解压的体验包目录执行下列 PowerShell 命令。假设已经用 `resume.cmd` 运行过一次，两个输出目录均需尚未创建。

```powershell
$src = Join-Path $env:LOCALAPPDATA 'Claude-Study-Session'
$copy = Join-Path $env:LOCALAPPDATA 'Claude-Study-Backup'
$new = Join-Path $env:LOCALAPPDATA 'Claude-Study-Restored'
.\station.exe -offline-host-backup $src $copy
if ($LASTEXITCODE -ne 0) { throw '备份失败' }
$result = .\station.exe -offline-host-import $copy $new
if ($LASTEXITCODE -ne 0) { throw '恢复失败' }
$restored = $result | ConvertFrom-Json
.\station.exe $restored.panel $new
```

需要原格式时将第一条程序命令中的 `-offline-host-backup` 改为 `-offline-host-export`，另选空闲的输出路径。也可以用 `go build -o station.exe ./cmd/station` 自行构建。导入返回的 `panel` 和 `cli` 指明正确的启动参数。原格式恢复采用 `-offline-panel-store` 与 `-offline-zones-store`，含历史的备份还原原始启动方式。由空白主机开始的备份需用 `-offline-panel-empty-store` 或 `-offline-zones-empty-store`。

面板中的「详情 → 选用此通讯区」可以切换当前配属。两个页面共用同一台模拟主机。切换后，旧页面仍携带原来的通信区编号和分配代次，发送、派发、计算、领取和推进时间都会先检查这两个值。若提示选区改变，请刷新并确认当前联系人。即使另一页删除并重建了同编号的通信区，旧页点击的工作区出件也不会提交给新用户。

## 文件与归属

以下路径均相对于导出的目录。只接受专门构造的合成资料。程序不会读取系统中的同名路径，不应将主机根目录或真实用户目录传给导入命令。

| 相对位置 | 内容 |
| --- | --- |
| `var/lib/workspace-ctl/state.json` | [工作区清单](WORKSPACE-STATE.md)。按编号和用户建立工作区、通信区、目标关系、独立的消息与文件通道 |
| `etc/workspace-mgr/limits.conf` | 通信功能、固定任务能力和每个工作区的站点数量上限 |
| `etc/workspace-mgr/wxbridge/wsNN/` | [控制目录](NATIVE-CONTROL.md)。再次核对联系人、群、目标用户家目录、组件开关和模式请求 |
| `home/<通信区用户>/.wxbridge/` | [通信区原文件](BRIDGE-FILES.md)。按用户分开保存槽号、基线、批次和助手队列 |
| `home/<工作区用户>/data/transfer/in/` | 已有批次或队列索引明确引用的入件。拒绝无主文件及不同通信区共用一个入件路径 |
| `var/lib/workspace-compute/wsNN/` | [站点管理清单和策略](NATIVE-STATIONS.md)。模式、标签、期限与固定任务授权 |
| `run/workspace-compute/wsNN/stations.json` | 工作区可见的登记站点清单。保留高于当前新登记上限的原有编号 |
| `home/<工作区用户>/.local/state/pc/station` | 电脑端最后一次明确选用的编号 |
| `study/` | 本项目附加的文件。保存模拟时钟、显示名、选区、文件摘要、任务入件绑定和模拟站点观测。只有历史备份才含 `session.bin` |

只有原始清单也能建立主机。缺少整个控制目录时按清单重新生成。已有控制目录若指向错误目标或包含不匹配的名单，导入会失败。原格式没有活动区索引时选取首个可用通信区。缺少站点观测时不推断在线。缺少任务授权时不能靠登记状态获得任务权限。缺少任务附件索引时不从聊天文字猜测路径。

## 安装选项

本地示例导出的三行配置如下。

```ini
COMM=private,group
COMPUTE=task
COMPUTE_STATIONS=3
```

- `COMM` 可选私聊、群聊、两者或 `off`。未声明时两者均开启。控制目录只展示已启用部分，主机清单保留完整名单。无效或重复声明关闭通信功能。
- `COMPUTE` 没有声明、值为 `off` 或无效时不能派发。支持固定任务 `task`，其他执行档位不在此次迁移范围内。
- `COMPUTE_STATIONS` 可设为 1、2、3。缺省为 3，重复或无效时为 1。降低上限后已登记的高编号可继续使用，移除后不能重新登记。
- 这里只读取上述三项配置。仅使用本机测试目录，避免放入含其他宿主设置的文件。

## 失败与恢复

- 文件及历史可包含明文消息和附件，保存在个人目录，不要提交到仓库。只支持普通文件和私有目录。Linux 下目录用 0700，文件用 0600。导入不接受跳转链接、未知路径、凭据文件及大小写冲突。
- 源和目标不能相互包含，目标父目录应已存在。写入前先预检，最后写入主机清单。若写入中断，保留源记录并换新目录再试。
- 文件总量最多 8 MiB、最多 1,200 份文件和 1,600 个目录项。原格式种子要放入 4 MiB 会话历史，并保留重启空间。各通信区另受单区容量限制。
- 已配对且停机的通信区可以保留文字队列，恢复期间不启动服务。两区重新就绪后仍需通过正常授权检查。进行中的附件传输、退避、未完成的领取等状态可能无法单独表示，优先使用历史备份。历史备份会在 `replay_only` 标明需要从记录恢复的区，并重新生成文件对照，避免原始清单与回放结果冲突。
- 以上操作不迁移操作系统账户、真实网络出口、登录状态、运行中的进程、外部模型或虚拟机镜像。真实主机部署与本地模拟有独立的[验证边界](ZONE-COVERAGE.md)。
