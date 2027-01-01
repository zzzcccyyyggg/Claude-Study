# 目标工作区拆除后查看副本汇总

如果工作区已拆除并保留家目录，通信区可能仍记着它的编号。旧版离线读取会因这条配属返回错误码 `6`，连其他工作区的清单和容量也看不到。现在只有以下两条命令能在满足条件的普通副本上返回 `scope=offline-record-only`。

```text
workspace-ctl --offline-root ABS -- files-list
workspace-ctl --offline-root ABS -- host-status
```

把 `ABS` 换成合成目录的绝对路径。每个已拆除目标都必须有工作区记录，且 `state=destroyed`、`homeKept=true`。引用它的每个通信区都要明确保存 `link={"enabled":false,"paired":false}` 和 `xfer={"enabled":false,"keyed":false}`。不读取家目录，不重建配属，不写入文件。

例如，`ws01` 已拆除，`ws02` 是仍指向它的停机通信区，`ws03` 正在运行并分配 4096 MiB。文件清单只列 `ws02` 和 `ws03`，已分配内存为 4096 MiB。若后两者已迁移至第 1 组，`ws01` 的旧端口 6768 不影响保留端口 7775 的显示。

## 依据与限制

原文位于 `recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/`。

- `destroy.py:237–255` 先撤通道，保留家目录时把目标记作已拆除。`orcalink.py:402–412`、`filelink.py:249–263` 和 `state.py:733–784` 显示关闭通道会清除配对或交付标记，通信区仍保留目标编号。
- `state.py:319–334,442–510,576–597` 按记录核对目标编号、角色和通道。`files.py:454–461` 跳过正在拆除和已拆除的记录。`resources.py:176–193` 在没有运行现场输入时只计算占用资源的普通工作区。
- 原版能把缺失或空通道按关闭处理。离线查询对已拆除目标要求显式声明。目标缺失、仍在拆除、关闭证据不全、存在另一条未知配属或副本带 `study/host.json`、`study/session.bin` 时，均不能使用这条例外。单区查询、管理、持久化和站端导入仍按原有规则拒绝失效配属。有效索引副本的原有读取规则不变。

## 复测

```text
go test -count=1 ./workspace -run "^TestOfflineRootRetiredSummary"
python -I -B -X utf8 scripts/workspace_retired_summary_compare.py --roundtrip --json
```

脚本只用临时合成目录。核对归档摘要后，选取原版角色和通道解析、文件清单筛选、静态元数据和容量计算，不运行拆除或现场探测。带 `--roundtrip` 时共 33 次查询，其中 10 次对照原函数，23 次预期拒绝。另有 5 次站端调用，验证两种异常导入均未生成存档，以及有效目标的导入、导出、重开。Linux 链接用例另用无网卡临时客机、UID 1000 运行。
