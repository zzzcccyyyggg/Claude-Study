# 离线副本的管理端口组

`workspace-ctl --offline-root COPY -- host-status` 现在能从合成副本的 `opt/workspace-mgr/config.json` 读取 `portGroup`。把 `COPY` 换成已有的本地绝对目录。只在测试副本中提供最小 JSON 即可，无需复制现场管理配置。

## 空清单如何核对预留端口

下面三份文件都相对于同一份测试副本。

| 文件 | 合成内容 |
| --- | --- |
| `var/lib/workspace-ctl/state.json` | `{"version":1,"workspaces":{}}` |
| `opt/workspace-mgr/config.json` | `{"portGroup":2}` |
| `etc/workspace-mgr/limits.conf` | `RESERVED_PORTS=8768,8775` |

执行查询后，`data.capacity.reservedPorts` 应为 `[8768,8775]`。此前空清单只能按第 0 组推断，错误显示为 `[]`。组号改成 `true` 后，查询和写入命令都应返回下面这一行，进程退出码为 3。此前即使配置已坏，`wxbridge-mode ws02 manual` 仍可能写出模式文件。

```json
{"code":3,"message":"端口组配置无效","ok":false,"step":"端口组"}
```

## 原版依据

- [配置常量和分组计算](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/config.py#L199)第 199–239 行规定了四组工作区端口。每组从 `6768 + 1000 × 组号` 开始，连续 8 个编号。
- [原版命令入口](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/cli.py#L187)第 187–196 行在参数校验后、调用处理函数前应用端口组。第 218–220 行返回固定的错误结构。[错误码](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/errors.py#L3)将参数错误和前置条件错误分别定义为 2 和 3。
- [端口组读取](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/portgroup.py#L16)第 16–35 行只认精确拼写的 `portGroup`，要求是 0 到 3 的整数。缺键默认 0。布尔、字符串、浮点数、越界值和非法 JSON 均失败。
- [清单读取](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/state.py#L476)第 476–482 行允许已有记录暂时使用旧组端口。[整机状态](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/hoststatus.py#L152)第 152–173、263 行按配置组读取所有预留行，去重并排序。某行有非法或跨组值时，展示空数组。

## 副本规则和边界

[离线入口](../workspace/offline_control.go)只检查已支持的副本命令。无效参数优先返回 2。配置错误发生在打开状态目录、创建写锁和读取请求体之前。写操作在进入实际写入分支前再次比较配置文件是否存在及有效组号，防止等待输入时换组。此次复查不锁定管理配置，也不提供跨文件事务。

| 场景 | 结果 |
| --- | --- |
| 有管理配置 | 只取组号。空对象按第 0 组处理。其他字段不进入输出或工作区状态。 |
| 普通副本尚未迁移 | `host-status` 按配置组核对预留端口。单区 `status` 仍显示记录中的端口。多组未拆除记录混在一起时沿用离线拒绝规则。 |
| 缺少整个管理配置文件 | 原版部署按第 0 组处理。旧离线导出未包含该文件，所以继续由未拆除记录推断。空清单使用已有索引的 `empty_port_group`，没有依据时回到第 0 组。 |
| 管理配置和索引推断冲突 | 拒绝相冲突的整机容量查询。索引和历史副本的写保护保持不变。站端导入范围不变，额外配置只用于副本命令。 |

[配置读取](../workspace/offline_port_group.go)复用离线目录检查。父目录和文件不得经过链接，文件限一个硬链接、普通文件、有效 UTF-8、最多 1 MiB。沿用副本 JSON 对象检查，顶层最多 48 项，拒绝重复键。这些限制属于离线副本。配置样本只参与校验和整机容量展示，不迁移工作区，不调整算力或文件授权，不查询端口占用、不访问服务或系统账户。

## 复测

在项目根目录运行以下命令。

```text
go test -count=1 ./workspace -run '^TestOfflineRootPortGroup' -v
go test -count=1 ./cmd/workspace-ctl -run '^TestOfflineRootCLI'
python -I -B -X utf8 scripts/workspace_port_group_compare.py --roundtrip --json
```

[对照脚本](../scripts/workspace_port_group_compare.py)先用归档清单校验源文件，再分别提取参数解析、端口组和容量读取所需的常量及纯函数。配置读取使用内存替身，命令入口只做静态次序核对。复原程序禁用下载并在临时目录内运行。

- 默认 56 次副本命令，含 20 次原文成功结果、32 次原文错误结果及 4 次离线边界检查。
- 加 `--roundtrip` 后合计 59 次副本命令，分别为 21、32、6 次，另有 4 次站端调用。由站端创建第 2 组空清单、导出、导入和再读。配置一致和冲突的试验仅使用额外复制的导出目录。
- 本轮 Windows 上 6 项专项 Go 测试全部通过，硬链接实测拒绝。仅 `TestOfflineRootPortGroupLinks/symlinks` 留给 Unix 环境，用同一命令检查两级父目录及文件指向另一合成目录的情形。
