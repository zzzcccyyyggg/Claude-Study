# 从离线副本核对工作区的三个核心单元文件

当工作区记录显示 `failed`、失败步骤为“工作区服务”时，可先检查副本中是否包含对应的服务文件。在 [工作区状态](WORKSPACE-RECORD-STATUS.md) 查询中加入了顶层 `units`。不用启动服务，也无需改变副本或重新导出。

```text
workspace-ctl --offline-root COPY -- status ws01
```

将 `COPY` 换成已有本地副本的绝对路径。下面是一个失败样本的部分 `data`。它有网络和转发单元，缺少主服务文件。

```json
{
  "scope": "offline-record-only",
  "state": "failed",
  "failedStep": "工作区服务",
  "units": [
    {"name": "ws01-net.service", "present": true},
    {"name": "ws01.service", "present": false},
    {"name": "ws01-proxy.service", "present": true}
  ]
}
```

## 结果怎么读

| 副本内的证据 | 返回内容 |
| --- | --- |
| 未复制 `etc/systemd/system`，该路径无法核实，或路径中有目录链接 | 省略顶层 `units`，保留原来的状态字段 |
| 目录可核实 | 始终按网络、主服务、转发的顺序列出三项。空目录也会列三项，各自为 `false` |
| 相应名称对应一个可核实的普通单链接文件 | `present: true`，即使是零字节文件 |
| 名称缺失、同名目录或末端符号链接 | `present: false` |
| 单项存在多重硬链接或元数据无法核实 | 该项仅返回 `name`，其余项照常核对 |

[原版 state.py 第 124–149、188–191 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/state.py#L124)按工作区编号生成三个文件名。自定用户名、旧清单内的 `id` 和 `units` 都不能改写这些名称。通信区用自己的编号。已拆除但仍留在清单中的记录也可以查询。桌面、文件通道、资源切片和安装单元不计入这三项。

[原版 lifecycle.py 第 648–664、691 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/lifecycle.py#L648)把 `present` 与运行状态分开。[原文件判断](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/runner.py#L106)要求普通文件且不为符号链接。多重硬链接保留未知沿用[离线文件通道](WORKSPACE-FILE-UNIT.md)的限制。查询只检查指定副本的文件元数据，不读取单元正文，不返回 `active`、`sub`、`load`，也不会依据文件是否存在改写 `state` 或判断故障原因。部分复制的目录里缺文件，只能说明副本缺件。

## 复测

使用本地 Go 1.26+ 和 Python 3.10+，在仓库根目录运行以下命令。

```text
go test -count=1 ./workspace ./cmd/workspace-ctl
python -I -B -X utf8 scripts/workspace_core_unit_compare.py --json
python -I -B -X utf8 scripts/workspace_file_unit_compare.py --json
python -I -B -X utf8 scripts/workspace_desktop_status_compare.py --json
```

[专项脚本](../scripts/workspace_core_unit_compare.py)禁用下载后编译本项目的 `workspace-ctl`，用临时合成目录逐次比对完整 JSON 及查询前后的副本字节和修改时间。[对照函数](../scripts/workspace_file_unit_compare.py)先核实归档摘要，只执行已选定的名称推导函数和经 AST 精确匹配的路径与文件判断表达式，文件判断使用内存替身。未执行原版状态命令或系统管理程序。

Windows 实测 22 次状态查询，包含三项文件有无的全部 8 种组合。直接对照原版 59 个存在标记，其中 29 个为真、30 个为假。另有 1 个共享硬链接标记保留未知，2 次未取得可信目录。文件通道 23 次、[桌面状态](WORKSPACE-DESKTOP-STATUS.md) 24 次查询也通过，均包含逐字段检查。Windows 跳过 `TestOfflineRootRecordStatusCoreUnitsSymlinks`，该项已列为 Linux 客机必跑测试。本次在无网 Linux 客机中实跑了该项。
