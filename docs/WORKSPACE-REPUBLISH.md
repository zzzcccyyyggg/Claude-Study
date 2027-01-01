# 恢复算力站清单的模式和备注

在普通、无索引的合成副本里，`compute stations ws01` 可能已经保存管理设置，却因公开清单被占用而返回 6。释放文件后，对同一副本执行 `workspace-ctl --offline-root ABS -- fw-compat`，其中 `ABS` 是副本的绝对路径。检查 `data.failed` 是否仍包含该工作区，再尝试站端导入。

## 依据和恢复范围

原 [compute.py 第 537–580 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/compute.py#L537) 先保存管理清单，再尝试发布。[第 259–283 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/compute.py#L259) 在刷新上限时再次发布，即使策略没变也会核对清单。原版发布失败可返回 `False`，离线编辑命令会明确报告保存成功但发布失败。

[离线刷新](../workspace/offline_compute_limits.go) 只对已有固定任务策略的工作区补发。以 `var/lib/workspace-compute/ws01/stations.json` 的模式和备注为准，保留 `run/workspace-compute/ws01/stations.json` 中已发布的站号和过期标记。未配对的预留备注不会生成站点。到期时间必须逐号一致，已经标记过期的站点不会因补发恢复。合并后的清单先在内存中通过原有完整校验，再执行[上限刷新](WORKSPACE-COMPUTE-LIMITS.md)。同一工作区同时修改多个字段、收紧权限仍只计一次 `computeLimits`。

以下情况不做补发。

- 副本有索引或历史，缺少管理清单或有效的非空公开清单，或已发布站号在管理清单中既无备注也无到期时间。
- 两边的期限不同、额外站号带有期限、存在无对应站号的历史，或本地状态带 `pending` 或 `limitsPending`。
- 输入含不安全的链接、重复字段、非法档位，或写入前检测到文件变化。

`compute set`、站端导入和历史重放仍要求两份清单一致。公开清单写成后若策略写入失败，只回滚本次写出的内容，保留其他操作提交的策略。两份文件不具备断电时的跨文件原子性。整个流程不读取密钥、不联系网关，也不验证真实电脑身份。

## 离线复测

在仓库根目录使用本地 Go 工具链与 Python 运行以下命令。

```text
go test -count=1 ./workspace -run "^TestOfflineRootComputeLimitsRepublish"
python -I -B -X utf8 scripts/workspace_compute_limits_compare.py --roundtrip --json
```

[回归用例](../workspace/offline_compute_republish_test.go) 分别核对单字段修改、同时收紧权限、拒绝歧义和并发撤权后的回滚。[对照脚本](../scripts/workspace_compute_limits_compare.py) 从已校验摘要的归档中提取原 Python 函数。Windows 下用只读句柄占住临时公开清单，实际触发替换失败。其他平台用原函数生成相同的写入中断现场。

Windows 实测九轮改动数为 `[2,0,1,4,1,0,1,0,1]`。第七轮补发和关闭授权计 1，第八轮复跑计 0。站端七次调用中，修复前的导入遭拒，关闭与重新启用后各完成一次导入、导出、再导入，文件数均为 `8 → 21 → 21`。二、三号站和首选三号保留，一号仍只是预留备注，重新启用后任务授权仍为空。
