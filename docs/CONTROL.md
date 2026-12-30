# 离线三区控制事件

[工作区模型](WORKSPACE.md) · [事件处理](../cmd/station/zones_control.go) · [回归测试](../cmd/station/zones_control_test.go)

在仓库根目录运行 `go run ./cmd/station -offline-zones`，按行输入 JSON。以下示例读取工作区状态，暂停通讯区，完整替换名单，再恢复通讯区和切换站点策略。操作只修改本次会话的内存状态。聊天正文不会作为控制事件执行。

```jsonl
{"op":"zone-status","zone":"work"}
{"op":"zone-stop","zone":"comm"}
{"op":"roster","roster":{"contacts":[{"name":"主控"},{"name":"联系人乙"}],"groups":[{"name":"项目组","self":"助手","members":["张三","李四"],"agent":"codex"}]}}
{"op":"zone-start","zone":"comm"}
{"op":"station-mode","mode":"multi"}
{"op":"select","slot":2}
{"op":"station-mode","mode":"single"}
```

| 操作 | 返回值与限制 |
|---|---|
| `zone-status`、`zone-start`、`zone-stop` | `zone` 取 `work` 或 `comm`。返回区域编号、运行状态、当前授权是否可用和站点策略。任一区域停止时暂缓处理和交付。重启保留原配对，主动解除的配对仍需另行恢复。 |
| `roster` | 传入 1 到 5 个联系人和最多 5 个群。省略群列表会移除全部群。返回联系人及群数量、撤销的回合数 `discarded` 和清理的待领文件数 `removed_files`。名单校验或聊天标题匹配失败时保持原状。 |
| `station-mode` | `single` 只允许当前站。切到 `multi` 后可显式指定其他就绪站点。两种策略保留已选站点、在线状态、暂停标志和作业清单。返回实际策略和当前站号。工作区停止时站号返回 0。 |

撤权会清除该联系人的待处理请求、待确认回复、待领附件及已暂存的发送副本。重新加入名单也无法领取旧附件。移除一位群成员后，其他成员已排队的消息保留。群附件按群存放，成员被移除时会清除该群尚未领取的附件。Orca 在有限的去重历史内仍识别旧消息编号。

## 从管理面板或参数数组操作

[面板请求](PANEL.md)和 [CLI 参数](CLI.md)指向同一份管理状态。`admin` 覆盖 **40/40 个命令名**，`panel-api` 有 **47/47 个方法与路径组合**的本地示例。两组数分别统计入口，部分入口只返回合成观测或预览。在 `-offline-zones` 中按顺序输入以下合成请求，观察端口变化如何影响配对。

```jsonl
{"op":"admin","admin":{"argv":["set-port","ws01","6770"]}}
{"op":"status"}
{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces/ws02/orcalink","body":{"on":true}}}
{"op":"status"}
{"op":"admin","admin":{"argv":["compute","stations","ws01"],"payload":{"mode":"multi","labels":{"2":"离线二号"}}}}
{"op":"panel-api","api":{"method":"GET","path":"/api/workspaces/ws01/compute"}}
```

第一次查询的 `linked` 为假，面板成功执行两步后恢复为真。最后一条查询能看到两个站点以及更新后的备注。录入未登记槽位的备注不会自动添加新站。面板写入模式成功后若读不到最新状态，会保留模式并返回缺少实时信息的默认视图。单独读取状态失败时则报告错误。

| 本地支持的管理参数 | 行为 |
|---|---|
| `host-status`、`status`、`allocate`、`provision`、`start`、`stop` | 读取[合成资源清单与容量](INVENTORY.md)，按编号预留、[准备](PROVISION.md)、启动或停止。新分配的记录不会接管既有聊天 |
| `host-packages`、`comm-packages` | 用 `payload` 提供[合成依赖清单](PACKAGES.md)，返回缺失项与准备状态。只计算计划，不安装软件 |
| `fw-compat` | 读取[兼容性报告](HOSTCHECKS.md)。可传入合成链和标记，统计缺项及通道数量，不生成或应用宿主规则 |
| `setup`、`agent`、`repair-agents` | [环境准备与智能体维护](SETUP.md)。通过 `payload` 注入安装器忙、缺依赖等状态，保留用户主动卸载的选择 |
| `destroy` | 指定 `--keep-home` 或 `--delete-home`，[部分失败与重试](PROVISION.md)保留已发生的撤权。编号重用不会自动恢复配属 |
| `files-list`、`files-info` | [检查文件通道](FILES.md)的工作区、配属和状态 |
| `set-sshkey`、`clear-sshkey` | 用 1 至 99 的 `fixture` 编号登记或移除[模拟文件授权](../workspace/access_state.go)。清除时省略编号会清空该工作区的模拟操作员授权。无需密钥材料 |
| `rdp-password` | 只预览桌面就绪状态。可用 `observed` 指定合成结果，不读取或返回实际口令 |
| `port-group` | [批量切换端口组](PORTGROUP.md)，已完成的调整和故障位置可从本地会话恢复 |
| `set-port`、`set-resources`、`set-component`、`set-contacts` | 更新端口、配额、[组件](COMPONENTS.md)和名单。关掉桌面或微信桥时暂停接收消息和聊天指令 |
| `wxbridge-mode`、`wxbridge-status` | 写入指定通信区的[模式请求](ASSISTANT-MODE.md)或读取实际状态。停机也可写。模拟时钟按毫秒编号，同毫秒写入覆盖请求文件，已处理的序号不会再次执行 |
| `orcalink`、`filelink` | 可以分别关闭、添加及配对。后一条链路只记录模拟就绪状态 |
| `compute stations/status/set/remove/renew` | [站点配置及期限](STATIONS.md)。状态顶层字段对应一号站，完整列表含空槽位。用 `{"op":"status"}` 查看实际选中站 |
| `link`、`pair-offer` | 检查[入口及一次性配对状态](ACCESS.md)，不提交凭据 |
| `orca-runtime status/update/run/restart-stale` | 查看[版本和作业](ORCA-RUNTIME.md)，提交、执行模拟更新或重启旧版本实例 |
| `set-identity`、`clear-identity` | 停机后更新或清除[工作区区域配置](LOCALE.md) |
| `mihomo` | 维护[合成来源目录](CATALOG.md)、默认项与工作区引用。数据由样例提供，不下载订阅 |
| `set-egress`、`clear-egress`、`test-egress` | 设置或清除[模拟出口选择](EGRESS.md)，根据传入观测判断状态与超时，不发起网络探测 |
| `set-open-ports`、`open-ports-list` | 校验、保存和查看[模拟开放端口](OPENPORTS.md) |
| `host-clean scan/run/auto` | 预览和清理[内存中的模拟磁盘条目](HOSTCLEAN.md) |

`admin` 收到参数错误时返回固定错误码和步骤，不会把参数作为外部程序执行。请只使用合成数据，勿传入真实地址、凭据或配置。命令与面板示例覆盖了本地处理分支，真实服务的副作用、异步执行和权限判断仍需单独验证。可用[管理操作测试](../cmd/station/zones_admin_test.go)和[面板执行测试](../cmd/station/zones_api_test.go)查看失败分支。

在已准备的演示环境中可以依次测试下面的动作。需要从零开始时，见[空白主机示例](BOOTSTRAP.md)。

```jsonl
{"op":"admin","admin":{"argv":["agent","ws01","uninstall","codex"]}}
{"op":"admin","admin":{"argv":["repair-agents","ws01"]}}
{"op":"admin","admin":{"argv":["agent","ws01","install","codex"],"payload":{"npmBusy":true}}}
{"op":"admin","admin":{"argv":["agent","ws01","install","codex"]}}
{"op":"admin","admin":{"argv":["files-list"]}}
{"op":"admin","admin":{"argv":["files-info","ws01"]}}
```

这些 JSON 事件是本地复现实验的输入格式。临时停机时保留未完成请求、名单校验失败时回退，以及撤权后清理待发结果，均为离线联调的处理规则。可在仓库根目录运行 `go test -count=1 ./cmd/station ./workspace ./orca -run 'TestZonesControl|TestStationMode|TestDiscard'` 复验。
