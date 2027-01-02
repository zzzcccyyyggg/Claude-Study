# 从工作区副本列出文件通道

运行 `workspace-ctl --offline-root ABS -- files-list`，把 `ABS` 换成已有合成副本的本地绝对路径。命令无需工作区编号，可用于普通副本和 `station -offline-host-export` 生成的带索引副本。先从结果中选出工作区，再用 [`status wsNN`](WORKSPACE-RECORD-STATUS.md) 查看组件开关和保存的资源设置。

命令返回一行 JSON。下面的单工作区示例中，工作区用户是 `lab_work`，通道用户是 `ws01f`。

```json
{"ok":true,"data":{"scope":"offline-record-only","workspaces":[{"id":"ws01","state":"running","user":"lab_work","files":{"unit":{"name":"ws01-files.service"},"address":"10.200.0.2","port":2222,"user":"ws01f","workspaceUser":"lab_work","syncDir":"data"}}]}}
```

`scope=offline-record-only` 表示这份目录只描述保存的记录和按编号推导的配置。`running`、通道地址和端口都不能证明服务已安装或当前可用。该命令不枚举用户文档。

## 字段依据

- [原版 files.py 第 454–461 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/files.py#L454)按编号排序，跳过 `destroying` 和 `destroyed`。其余状态都保留，包括分配中的记录、通信区和文件组件已关闭的工作区。没有符合条件的记录时 `workspaces` 为 `[]`。
- [原版 state.py 第 124–190 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/state.py#L124)按编号推导名称和地址。`user` 与 `files.workspaceUser` 采用清单中的工作区用户，旧记录缺省时用编号。`files.user` 为编号加 `f`，`files.unit.name` 为编号加 `-files.service`。`files.address` 的第三段等于编号减一，不依赖自定义用户名或清单中的路径和地址。
- [原版 files.py 第 327–348 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/files.py#L327)和 [config.py 第 328–333 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/config.py#L328)给出通道字段，`files.port` 固定为 2222，`files.syncDir` 为相对目录名 `data`。

## 只读边界

读取副本内的 `var/lib/workspace-ctl/state.json`，复用 [v1 清单校验](WORKSPACE-STATE.md)。副本提供 `etc/systemd/system` 时还会核对[服务文件](WORKSPACE-FILE-UNIT.md)，能确定时才返回 `files.unit.present`。不读取标准输入、家目录、功能配置、授权、密钥或服务状态，不创建写锁。响应省略 `files.ok`、`files.unit` 下的 `active`、`sub` 以及 `files.keys` 和 `files.hostKey`。外层 `ok` 仅表示命令成功。站端 [模拟文件通道](FILES.md) 仍可单独报告合成观测。

额外参数返回 2。`files-info wsNN` 在此入口仍返回 2，因为[原版查询会准备文件通道](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/files.py#L444)。状态目录缺失或不可用返回 3，清单缺失、损坏、超出 512 KiB 或清单文件经链接跳转返回 6。查询不校验目录索引，整份备份的一致性由 `station -offline-host-import` 检查。

## 复测

`python -I -B -X utf8 scripts/workspace_files_list_compare.py --roundtrip --json` 在临时目录禁下载构建两个程序。[对照脚本](../scripts/workspace_files_list_compare.py)校验归档摘要，提取原版 `files_list`、`derive_for`、`derive` 和用户名校验。原版 `snapshot` 用内存中的静态投影代替，字段直接取自 `files.status` 返回字典的源码表达式，未运行服务、监听或密钥检查。

实测 9 次 CLI 调用，含 3 次预期拒绝。8 条混合记录中保留 6 条。站端导入 4 个文件，导出并重新导入 19 个文件。查询前后核对目录和文件的修改时间、文件内容及索引。另在初次导入和重开后各调用一次站端 `admin files-list`，检查公共字段一致和模拟观测仍存在。

`go test -count=1 ./workspace -run '^Test(OfflineRootFilesList|FilesListAndInfo|FilesObservation)'` 另测忽略伪造地址、忽略无关文件、保留已有锁、拒绝重复用户和超大清单、拒绝链接及清单修复后恢复。

Windows 测试通过了硬链接子项，符号链接子项仅在 Unix 上运行。另在无网卡的一次性 Linux 内存客机中以 UID 1000 执行 `^TestOfflineRootFilesList`，4 个测试和其中的硬链接、符号链接两个子项均通过。`--roundtrip` 本身不启动客机。
