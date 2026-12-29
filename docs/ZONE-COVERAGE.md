# 隔离区与微信通信区的验证范围

[工作区管理](WORKSPACE.md) · [消息路由](WXBRIDGE.md) · [会话队列](ORCA.md)

当前可在离线环境中验证一条合成消息如何进入指定工作区、排入独立会话、选择可用站点，以及答复和文件如何回到原请求者。工作区来自通信区的有效配属。联系人或群名只用于核对消息归属，同名对象不会因此取得其他工作区的权限。

## 模块盘点

|范围|已验证主要离线规则|部分实现|待做|合计|
|---|---:|---:|---:|---:|
|工作区控制面|1|20|25|46|
|微信消息桥|2|16|18|36|
|合计|3|36|43|82|

按参考实现的业务模块统计，每个模块只计一次，排除包初始化、安装脚本、模板和外围服务。第一列仅指已用对照样本核实的名单、指令和附件文本规则。只检查过个别函数或仅有本地模拟的模块归入部分实现。模块的大小和职责差异很大，这些数量不能换算成项目完成率。

**纯规则对照**共 1,352 例，结果均一致。其中健康状态 1,024 例、状态迁移 90 例、名单处理 132 例、站点标记 14 例、指令 74 例、附件文本 18 例。样本主要集中在健康状态。队列恢复、文件回传和跨模块交互另由本仓库的 Go 测试检查。

## 可复核的边界

|环节|离线测试覆盖|仍缺的验证|
|---|---|---|
|[工作区授权](../workspace/routes_test.go)|区分不同通信区、工作区实例及会话与文件权限|宿主资源盘点、服务状态探测、失败回滚|
|[资源调整](../workspace/resize_test.go)与[环境检查](../workspace/preflight_test.go)|版本及架构准入、配额计算、失败时保留原值、启动时再核容量|实际单元文件、重载及回滚、软件包兼容性|
|[名单变化](../wxbridge/roster_test.go)与[消息处理](../wxbridge/bridge_test.go)|私聊和群聊分流、成员变更、确认、重复事件|真实界面识别、客户端收发及异常恢复|
|[会话队列](../orca/bridge_test.go)|独立排队、重试、中断、快照与回复确认|外部助手执行和进程退出后的完整恢复|
|[文件审批](../wxbridge/outbound_test.go)与[组合流程](../cmd/station/zones_flow_test.go)|任务往返、收件人匹配、提示与领取分离、暂存过期和撤权|真实跨区传输、接收端回执与持久化|


## 微信细项对照

在独立的 543 个合成样例中，536 个与参考实现一致。群成员提及、消息证据、表情标签、占位提示和指令均通过这一组样例。7 个差异如下。

这组测试使用 `Handle` 核对原版近似标题识别。三部分联调使用更严格的 `HandleSelected`，要求选中会话的名称与名单匹配，避免被移除的相近联系人借用仍在名单里的联系人领取文件。

| 类别 | 数量 | 影响 |
|---|---:|---|
| 同时匹配两个精确标题 | 1 | 原行为取名单首项。重建版拒绝歧义，避免投错会话 |
| Unicode 兼容字符 | 3 | 圈号数字和连字影响两次文字重试判断和一次气泡定位 |
| GB18030 文本 | 3 | 一份文本被拒绝，另两份拒绝原因不同。当前按 UTF-8 做内容检查 |

## 恢复与撤权

[组合测试](../scripts/zones.py)先在原进程重建队列，再结束进程，以合成快照恢复未确认回执、待领取文件和群请求。已确认的回复不会重新出现。[撤权测试](../cmd/station/zones_control_test.go)覆盖待发回合、文件清理和其他会话的保留。恢复边界见[快照说明](ZONES.md)。

真实微信界面操作、外部助手执行、宿主机资源配置、后台常驻服务、自动持久化和中断期间的任务接管仍待验证。这里的离线规则无法证明生产环境已经复原。

## 逐组查阅

这里按本机留存版本的模块名归类。点击链接可跳到当前对应的实现。标为“已验证”的结论仅适用于本页说明的离线规则。

### 隔离区与工作区管理

|参考模块|进度|已实现内容或缺口|
|---|---|---|
|`contacts`|已验证|[联系人与群名单](../workspace/contacts.go)，已有对照样例|
|`alloc`、`config`、`resources`|部分|[编号与配额](../workspace/manager.go)，缺少宿主资源实时清点|
|`state`、`role`|部分|[状态和角色](../workspace/lifecycle.go)，缺少系统账户与磁盘状态持久化|
|`features`、`components`、`wxmode`|部分|[能力和开关](../workspace/routes.go)，真实服务开关待核对|
|`lifecycle`、`hoststatus`|部分|[启停与健康判断](../workspace/lifecycle.go)，用合成观测值代替宿主机探测|
|`provision`、`destroy`|部分|[创建与移除](../workspace/manager.go)，系统级清理和失败恢复待做|
|`orcalink`、`filelink`|部分|[跨区配属](../workspace/routes.go)，实际跨区链路待对照|
|`setport`、`portgroup`|部分|[端口分配](../workspace/manager.go)，整组迁移和失败恢复待做|
|`compute`|部分|[站点切换和选择](../workspace/stations.go)，未连真实电脑|
|`computeproto`|部分|[站点请求与取回](../cmd/station/zones_station.go)，用进程内连接联调|
|`cli`、`validate`、`errors`、`runner`|待做|原版管理命令、参数检查与退出码。当前的 [JSON 操作](CONTROL.md)仅供测试|
|`osinfo`|部分|[版本与架构准入](../workspace/preflight.go)，未做实机探测|
|`agents`、`commpkgs`、`hostpkgs`、`setup`|待做|安装依赖、版本清点与修复建议|
|`inventory`、`hostclean`、`hostproxy`、`residue`|待做|宿主资源清单、系统残留识别和清理计划|
|`compat`、`egress`、`dns`、`mihomo`、`openports`|待做|网络配置的兼容性、解析和状态核对|
|`resize`|部分|[资源调整](../workspace/resize.go)，真实单元文件和重载待做|
|`files`、`homefile`、`rdp`、`identity`、`render`|待做|文件管理、远程桌面、身份管理与配置渲染|
|`orcaoffer`、`orcaupdate`、`pairing`|待做|消息服务的身份交接与更新。站端配对测试独立计数|

### 微信通信区

|参考模块|进度|已实现内容或缺口|
|---|---|---|
|`commands`、`attach`|已验证|[指令](../wxbridge/route.go)与[附件说明](../wxbridge/files.go)的输入输出已有对照样例|
|`run`、`bridge`|部分|[合成事件处理](../wxbridge/bridge.go)，缺少常驻服务|
|`gate`、`decide`、`sanitize`、`common`|部分|[路由判断](../wxbridge/route.go)和[文字规整](../wxbridge/text.go)，部分兼容字符处理不同|
|`seen`|部分|[已读记录](../wxbridge/seen.go)，缺真实界面历史对照|
|`inbound`、`fileguard`|部分|[附件接收](../wxbridge/files.go)与[文件校验](../wxbridge/outbound_policy.go)，未对接真实传输|
|`dispatch`、`reply`|部分|[工作区提交和回执](../orca/delivery.go)，未对接真实助手|
|`outbox`、`outfiles`、`redact`|部分|[外发与领取](../wxbridge/outbound.go)，实际客户端回执、脱敏边界待复测|
|`backend`|部分|[会话队列](../orca/bridge.go)，外部后端未接入|
|`store`|部分|[进程重启恢复](../cmd/station/zones_history.go)，未实现服务自身的持久化格式|
|`orca_client`、`screen_diff`、`xfer_client`|待做|外部会话协议、终端回复提取、跨区文件通道|
|`chat`、`ui`、`x11`、`ocr`、`layout`、`bubbles`、`probe`|待做|窗口选择、识别与交互。站端的 OCR 任务不计入这组|
|`diag`、`filediag`、`filesamples`、`groupdiag`、`mem`、`notify`、`samples`、`yieldlock`|待做|诊断、样本采集、通知、资源监测和并发协调|
