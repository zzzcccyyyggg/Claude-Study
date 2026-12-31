# 工作区准备和拆除

[准备](../workspace/provision.go)和[拆除](../workspace/retire.go)在同一个内存管理器上运行。步骤名称仅表示合成故障。不会执行系统命令，也不会创建或删除真实文件、账户和网络资源。

静态主机目录的版本替换由 [`-offline-host-upgrade`](HOST-INSTALL.md) 单独处理。它需要旧导出、新导出和已安装目录，先核验旧目录，再构建并核验新目录，最后在同一父目录原子换名。该流程用于离线回放，不代表真实主机服务升级。

## 准备失败后重试

启动 `go run ./cmd/station -offline-zones-empty` 后逐行输入。以下事件分配一个编号，在准备中途触发错误，然后用原编号重试。

```jsonl
{"op":"admin","admin":{"argv":["allocate"]}}
{"op":"admin","admin":{"argv":["provision","ws01"],"payload":{"failStep":"生成单元"}}}
{"op":"admin","admin":{"argv":["provision","ws01"]}}
```

| 初始状态 | 准备结果 |
| --- | --- |
| 缺少记录 | 返回错误码 7。 |
| `running` | 直接返回运行状态，不重置分配。 |
| `allocating`、`stopped`、`failed` | 检查平台，进入 `provisioning`，完成后为 `stopped`。 |
| 其他状态 | 返回前置条件错误，记录不变。 |

`osFailed` 或 `firewallFailed` 为真时在改变状态前拒绝。进入准备阶段后发生错误则保存 `failed`。原版状态文件只接受固定步骤名。通讯区专用的「通讯区软件」和「微信桥开关」故障在响应中保留具体步骤，在状态摘要中显示「内部错误」。重试成功会清除诊断，原编号、资源和已安装版本不变。

`failStep` 支持整机软件包、通讯区软件、用户、无 sudo 检查、生成脚本、渲染、单元文件冲突、生成单元、微信桥开关、重载 systemd 和内部错误。`bridgeMissing` 表示通讯区所需组件缺失。`owner` 接受 `missing`、`owned`、`foreign`、`invalid` 等归属标签。

## 拆除中断和保留记录

在同一会话继续输入。

```jsonl
{"op":"admin","admin":{"argv":["destroy","ws01","--keep-home"],"payload":{"failStep":"删除网络"}}}
{"op":"admin","admin":{"argv":["destroy","ws01","--keep-home"],"payload":{"leftovers":["desktop","files"]}}}
{"op":"admin","admin":{"argv":["destroy","ws01","--keep-home"]}}
{"op":"admin","admin":{"argv":["destroy","ws01","--delete-home"]}}
```

1. 进入 `destroying` 后先撤销与该分配相关的文件互传、算力站和会话配对。后续失败会记录 `failed`，已撤销的授权保持关闭。其他工作区的授权不变。
2. 保留时清除模拟区域身份和待选出口标记，记录为 `destroyed`、`homeKept=true`。编号、端口和归属继续保留。再次保留时省略 `leftovers`。
3. 对已保留的记录选择删除时，仅核对最后的归属和移除结果。成功后释放编号。失败则回到 `failed`，保留标记仍在。再次拆除时会走完整流程。相同编号重新分配后不能继承旧通讯区的授权。

拆除的 `failStep` 可选停止转发、停止服务、停止网络、删除网络、停用单元、单元文件冲突、删除单元文件、重载 systemd 或删除用户。`unitsMissing=true` 跳过停用步骤。`owner=foreign` 表示自定义归属不符，`owner=remaining` 表示最终核对未通过。`leftovers` 只接受约定的逻辑类别。保留时不会把有意留下的 `owner` 或 `home` 记作残留。

## 验证

运行 `go test -run 'TestProvisionObserved|TestRetireObserved|TestZoneRetire' ./workspace ./cmd/station`。旧版日志仍使用 `Provision` 和 `Destroy` 的原调用约定。新接口通过不写入 JSON 的 `Changed` 和 `ChannelsRetired` 告知调用者何时记录中断、更新关联对象。

本地差分比对选取原版状态分支、失败步骤归一化和授权清理函数。步骤结果来自合成观测。一个步骤名包含多个检查时，模型按该步骤首次失败处理。没有推断真实机器上的资源残留。
