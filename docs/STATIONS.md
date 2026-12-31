# 算力站授权、期限与选站

[第 76 组联调](ASSISTANT-REGISTER.md)将电脑端配对预览、工作区登记和微信附件交付串起来，包含换机后旧回执和旧登记的处理。

[第 75 组联调](ASSISTANT-PAIR-CANCEL.md)验证更换电脑的申请如何影响旧站任务，并核对取消、等待和交付。

启动 `go run ./cmd/station -offline-zones` 后可按行输入下列测试。预置环境包含两台合成电脑，第三个槽位为空。

```jsonl
{"op":"admin","admin":{"argv":["compute","status","ws01"]}}
{"op":"admin","admin":{"argv":["compute","renew","ws01"],"payload":{"slot":2,"days":1}}}
{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces/ws01/compute/tiers","body":{"tiers":[]}}}
{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces/ws01/compute/tiers","body":{"tiers":["task"]}}}
{"op":"select","slot":2}
{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces/ws01/compute/disconnect","body":{"slot":1}}}
{"op":"status"}
```

最后一次断开只影响一号站。查询 `compute status` 时，顶层在线和配对字段始终对应一号站，`stations` 列出各槽位。`op=status` 显示当前实际派发目标，两者可以不同。

- `compute set` 校验 `task`、`script`、`native` 三个档位并排序。非空授权须包含 `task`。普通三区入口仅公布固定任务能力。临时入口 `-offline-zones-vm` 另提供[客机操作](VM-FILES.md)和[受控程序样本校验](ASSISTANT-SCRIPTS.md)，默认授权 `task` 和 `native`，`script` 需要显式开启。每次设置会替换当前授权，清空档位会阻止新任务，仍可处理普通文字回复。
- `compute renew` 要求 1 至 3 的编号和 0 至 3650 的整数天数。从当前模拟 UTC 时刻计算，0 表示长期，时间到达上限即停止分派。`advance` 每次最多推进一小时。
- `compute remove` 可指定槽位，也可用 `{}` 全部断开。最后一个槽位断开时会清空授权。槽位备注保留，相关临时目录、配属和期限会清空。管理面板勾选站点模拟重新登记。明确撤销的任务权限在重新登记后仍然关闭，需点击「恢复任务授权」。离线选择偏好按槽位保存，首选槽位暂缺时使用其余已登记槽位中编号最小者，重新登记后仍优先原槽位。这个偏好针对槽位，无法证明电脑身份。
- `compute stations` 修改模式和备注。单站切换会核对未完成作业，多站模式可以显式指定其他就绪站点。未提供实时负载或连接质量数据时保留空值。

## 续期、空备注与停用

`compute stations` 返回已经保存备注或到期时间的槽位。删除备注时本次响应显示空字符串。若还有期限，后续读取也有该槽位，直至改成长期有效且备注仍为空。管理员可为未配对的编号预设备注，助手的列表只显示已配对站点的名称。

整机没有安装算力站或配置无效时，将先拒绝模式、备注、档位和续期变更。仍可查询和清理原有登记。备注在去除首尾空白前最多 16 个字符。非空名称以中文、英文字母或数字开头，其余位置还可使用空格和 `._-`。

[续期与交付](ASSISTANT-POLICY.md)复测管理端和助手读取同一份期限、到期时拒绝投递、恢复授权后按原站领取。原函数对照使用内存中的模拟配对和观测，覆盖 10 个场景，合计 344 项。真实设备注册与网关断线仍需独立验证。

## 任务后的站点状态

[工作区中的站点状态](TELEMETRY.md)会合并原有槽位和本机独立网关的回报。内联文件传输在收到应答后记录方向、字节数和耗时，时间单位为毫秒，最小记录为 1。最近一次传输和站点版本写入任务结果，重新打开会话时无需重跑任务。断开站点会清除该槽的观测，不影响其他站点。

## 区域生效与恢复

[区域设置](LOCALE.md)由工作区决定。网关与独立站端通过匿名管道协商 `workspace-region`。固定任务开始前，[网关](../gate/replay.go)通过 `policy` 消息发送时区和语言，[站端](../cmd/station/main.go)在接收并校验后报告结果。只有设置变化时才重复下发。桌面分辨率单独保留在隔离区。

[站端测试](../cmd/station/zones_compute_test.go)和[管理测试](../cmd/station/zones_maintenance_test.go)覆盖撤销档位、到期、续期、断开、区域切换和快照恢复。检查点只保存已完成的结果，回放时不重新运行算力任务。真实密钥登记、配对文件、设备续期及自动重连仍在范围之外。
