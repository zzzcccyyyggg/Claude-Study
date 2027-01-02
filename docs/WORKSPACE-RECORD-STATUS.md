# 只读查询离线工作区记录

对已有的合成目录运行 `workspace-ctl --offline-root ABS -- status ws01`。把 `ABS` 换成该目录的本地绝对路径。查询通信区时改用它的编号，例如 `ws02`。命令一次只接受一个编号，允许查询 `station -offline-host-export` 生成的带索引副本。

成功时返回一行 JSON。`data.scope` 固定为 `offline-record-only`。它表示查询只覆盖清单与指定副本中的可读样本。`state: running` 表示保存的状态，端口号表示配置值，均不能证明实际服务正在运行或监听。

## 字段和来源

副本提供处理器、内存、内核或系统名称等样本时，增加 [`identity.facts`](WORKSPACE-STATUS-FACTS.md)。`hostCpus` 从合成 `cpuinfo` 的处理器编号统计。没有样本时保持旧字段结构，不读取宿主机或任何机器标识。

对照[原版状态入口](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/lifecycle.py)第 648–710 行。除范围标记外，基础查询返回以下 14 个原版字段。副本另有可读的 `setup/agents.conf` 时，会附加 [`agents` 和 `agentsBroken`](WORKSPACE-AGENT-STATUS.md)，分别表示静态安装结果和异常编号。能核对[文件通道的服务文件](WORKSPACE-FILE-UNIT.md)时还会附加 `files`。文件缺失时 `unit.present=false`，目录未提供或无法核实时省略整个 `files`。

| 字段 | 解释 |
| --- | --- |
| `id`、`port`、`state`、`failedStep` | 来自 `var/lib/workspace-ctl/state.json`。没有已记录的失败步骤时返回 `null`。仍保留在清单中的已拆除记录也可以查询。 |
| `cpus`、`memoryMB`、`memoryNow` | 旧记录缺少配额时默认 2 核、3072 MiB。仅保存状态为 `running` 时尝试读取同编号的内存样本。 |
| `rdpPort`、`novncPort` | [原版编号推导](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/state.py)采用基数 33890、35890，加上编号减一。自定义用户名和清单中的路径不影响结果。 |
| `setupVersion`、`setupMissing` | 已保存的环境安装版本和按原版顺序排列的缺项。缺少安装记录时分别返回 0 和空数组。 |
| `components`、`link`、`xfer` | 工作区报告 `desktop`、`rdp`、`files` 三个开关，两项通道均为 `null`。通信区还报告 `wxbridge`、`link.enabled/paired` 和 `xfer.enabled/keyed`。没有通信区通道记录时，相应开关为 `false`。 |
| `units` | 有可信单元目录时依次列出[网络、主服务和转发文件](WORKSPACE-CORE-UNITS.md)，不根据文件猜测服务是否运行。 |
| `desktop` | [桌面状态](WORKSPACE-DESKTOP-STATUS.md)把安装记录、原开关和四个单元文件分开。仅安装前的记录才会返回空单元列表。 |

### 内存样本

[原版内存读取](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/resources.py)第 255–284 行使用三个文件。这里仅在显式目录内读取 `sys/fs/cgroup/wsNN.slice/` 下的 `memory.current`、`memory.high`、`memory.pressure`，最多分别取前 64、64、512 字节。文件缺失、路径经链接跳转、硬链接不唯一、格式异常或工作区没有运行记录时，`memoryNow` 返回 `null`。普通 `station` 导出没有内存样本。

有效样本返回 `usedMB`、`highMB`、`fullAvg60`、`fullAvg300`。用量和软上限按 MiB 取整数，`memory.high` 为 `max` 时 `highMB` 为 `null`。后两个值是 `full` 行的 60 秒和 300 秒压力百分比。

### 范围和错误

命令不读标准输入，不创建写锁，不改写文件或索引。它不读取宿主机的 cgroup、系统账号、密钥或连接信息，也不执行管理命令。响应省略实时推断状态、服务运行状态、监听、防火墙、桌面健康、代理出口、智能体现场、文件通道现场和开放端口状态。用户名、联系人、群成员及主机路径也不在响应中。索引一致性仍由 `station -offline-host-import` 检查。

编号格式或数量错误返回 2，清单损坏返回 6，合法编号没有对应记录返回 7。单个内存样本不可用不会掩盖清单中的其他字段。

## 复测

`python -I -B scripts/workspace_record_status_compare.py --roundtrip --json` 在新临时目录禁下载编译两个程序。[对照脚本](../scripts/workspace_record_status_compare.py)校验归档摘要后提取编号推导、资源、组件和通道的纯函数，使用内存中的合成文件作为原版输入。不会运行原版服务探测逻辑。

实测 13 次只读查询，其中 11 次成功，缺失编号和损坏清单各拒绝一次。恢复清单后再次读取成功。另用这批查询中的四次检查工作区和通信区在目录迁移前后的结果。`station` 导入 4 个初始文件，导出 19 个文件，查询后重新导入全部 19 个文件。脚本逐项比较文件字节、修改时间和目录索引。

`go test -count=1 ./workspace -run '^TestOfflineRootRecordStatus'` 另测资源变更后的复查、超限前缀、跨区隔离、失败和拆除记录、硬链接拒读与恢复。目录符号链接子例仅在 Unix 运行。
