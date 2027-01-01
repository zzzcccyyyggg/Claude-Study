# 同一份安装配置中的资源和功能

[整机副本](HOST-FILES.md) · [功能预览](HOST-FEATURES.md) · [已有授权刷新](WORKSPACE-COMPUTE-LIMITS.md) · [站点清单补发](WORKSPACE-REPUBLISH.md)

普通副本中的 `etc/workspace-mgr/limits.conf` 可以同时写通信功能、固定任务和主机资源。例如下列配置允许最多同时运行三个工作区和一个通信区，为主机留出 2,048 MiB。第一组端口中，6771 和 6773 不用于新分配。

```ini
COMM=private,group
COMPUTE=task
COMPUTE_STATIONS=2
MAX_RUNNING=3
MAX_SHARED=1
HOST_RESERVE_MB=2048
RESERVED_PORTS=6771,6773
```

## 原函数怎样读取

[主机状态](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/hoststatus.py#L123)和[内存预留](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/resources.py#L133)读取相同文件。[原始文件读取](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/runner.py#L85)直接解码字节。保留换行才能复现不同字段对回车的处理。

| 字段 | 归档读取 | 离线导入与状态 |
| --- | --- | --- |
| `MAX_RUNNING` | 1 至 2 位 ASCII 数字。省略返回 `None` | 省略时模拟主机默认 4，导出仍省略。显式 0 停止新启动。99 可显示和导出，模拟主机仍只有 8 个编号 |
| `MAX_SHARED` | 0 至 8，默认 1 | 通信区单独计数。保留显式 0 |
| `HOST_RESERVE_MB` | 0 至 65536，默认 768 | 用于新分配和启动检查。超出模拟内存时可分配量为 0 |
| `RESERVED_PORTS` | 空行允许，多行合并，去重。端口必须属于同组 | 导出按升序写成一行。显式空集合与省略分开保存 |

`MAX_RUNNING` 和 `RESERVED_PORTS` 能识别测试中的 CRLF 行尾。`MAX_SHARED`、`HOST_RESERVE_MB` 的行尾只允许空格和制表符，带回车会读成无效值。建议这份文件使用 UTF-8、LF 换行。

## 导入、变更与重开

- [新读取器](../workspace/installed_profile.go)只分离这四个资源字段，其余沿用固定任务导入规则。总长不超过 4,096 字节。注释、顺序和数字前导零不参与规范化导出。除保留端口外，重复资源字段、负值、超出范围的值和未知键均拒绝。`compute set` 和 `fw-compat` 不改写原配置。
- 原版 `compute.set_tiers` 可以在资源行异常时仍写任务策略。离线副本同时校验资源和功能，拒绝含糊的写入。原版可从重复行中选出有效值。这里的额外拒绝在[对照脚本](../scripts/workspace_installed_profile_compare.py)中单列。省略资源字段的兼容轮询保留当前容量，若附带资源字段，必须与现有资源设置完整一致。更换容量需要重新导入。
- [端口组切换](../workspace/portgroup.go)后首次增加的预留会写入新清单。[整机导出](../cmd/station/zones_host_files.go)从尚未销毁的记录确认当前组，已销毁记录仍保留原端口。没有活动记录时，离线索引字段 `empty_port_group` 保存非零组。这个字段不能覆盖已有工作区的端口。部分工作区还没迁移完成时，普通导出会拒绝，含历史备份可以恢复后继续迁移。
- v38 及以前的历史按原来的三项功能读取器和端口推断方式回放。复原程序不会从旧版已丢失的字段推测资源。普通副本的编辑、带索引的整机迁移和含历史备份各有独立验证。

## 在仓库根目录复测

```sh
python -I -B -X utf8 scripts/workspace_installed_profile_compare.py --roundtrip --json
go test -count=1 ./workspace ./cmd/station -run "^Test(InstalledProfile|OfflineRootTaskResourceLimits|HostTaskPolicyResource)"
```

23 组对照中，6 组有效配置各经历导入、查看、导出、再导入和再次查看。另有 13 组原函数读到无效资源，4 组被离线端额外拒绝。总计调用 41 次 `workspace-ctl`、47 次 `station`，其中含 12 次主机状态查询。[模拟分配](../workspace/installed_profile_test.go)与[整机回放](../cmd/station/zones_host_resources_test.go)还核对了新建、启动、轮询、端口组切换和拒绝降版。

测试只在合成副本和离线进程中运行。没有修改宿主机内存、监听端口、系统服务或真实配对。
