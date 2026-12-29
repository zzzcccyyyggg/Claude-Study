# 隔离区与微信通信区的验证范围

[工作区管理](WORKSPACE.md) · [消息路由](WXBRIDGE.md) · [三部分联调](ZONES.md) · [会话队列](ORCA.md)

现在可以从离线 PNG 或合成消息开始，核对选中会话与配属，按线程排队，解析助手回执，选择算力站执行固定任务，检查返回文件，并在原会话内领取。显式启用本地存储时，新进程也能恢复已保存的会话。**真实客户端收发、外部助手执行和宿主机管理仍未验证。**

## 各项对照结果

各组测试检查的对象不同，部分输入也有重叠。下表分别给出结果，避免将大量端口或状态枚举当成完整业务流程的覆盖率。

|对照对象|结果|核对了什么|
|---|---:|---|
|[工作区状态与消息规则](WORKSPACE.md)|1,352 / 1,352|健康派生 1,024、状态迁移 90、名单 132、站点标记 14、指令 74、附件文本 18|
|[宿主资源清单](INVENTORY.md)|456 / 456|容量、运行角色、占用与候选端口等合成记录|
|[依赖检查](PACKAGES.md)|183 / 183|主机 120 例、通信区 63 例|
|[会话选择和发送核对](CHAT.md)|464 / 464|窗口、布局、未读和发送后的局部画面判断|
|[通信区诊断](DIAGNOSTICS.md)|939 / 939|菜单、窗口分类、提及、内存和通知|
|[管理参数](CLI.md)|11,706 / 11,706|40 个子命令。775 个合法参数数组和 10,931 个拒绝样例，核对解析字段、错误码和消息|
|[微信文字、路由及文件判断](WXBRIDGE.md)|539 / 543|标题、群提及、来源判断、文字规整、历史对齐、文件处置。剩余差异见下文|
|[布局和气泡](BUBBLES.md)|440 / 440|窗口偏移、同行拼接、时间分隔、颜色与缩放、媒体块、群昵称及正文重判|
|[助手回执](BACKEND.md)|693 / 693|列举、创建、读取、发送和等待五类合成回执的选定字段|
|[终端答复提取](SCREEN.md)|439 / 439|已解码文本中的回显、工具记录、正文、敏感标记、人工确认提示与等待决策|
|[跨区文件协议](XFER.md)|290 / 290|请求、文件名、头部解码、上传、取回、列举及过期清理等规则|

[可选 OCR](OCR.md) 单独用 RapidOCR 1.4.4 的 CPU 模型推理。6 张合成中文图、8 个识别区域的 18 行输出与参考坐标处理函数一致，含文字、分数及矩形。这组结果衡量相同模型输出的处理方式。群聊图片里提及后的空格被模型漏读，姓名及正文仍正确分离。整窗、裁剪私聊和群聊均验证了首屏建档、新消息待确认及重复画面不再投递。

### 微信对照中仍有 4 处差异

- 同一画面分行精确命中两个联系人时，原行为选名单首项。复原包拒绝这种歧义，保留这一处行为差异。
- 三个 GB18030 文件样本中，一份文本在 UTF-8 检查时被拒绝，另两份在两端均被拦截，拒绝原因不同。

带圈数字、字母和常见连字现在可参与文字相似度比较，原有两处重试和一处历史对齐差异均已消除。正文保留原字符。完整 Unicode 兼容规范化仍是缺口。

标题对照使用 `Handle` 的近似识别。站端的 `message` 和 `observe` 使用 `HandleSelected` 和 `ObserveSelected` 核对选中会话的精确名称。即使移除一位近名联系人，剩余候选也不能凭近似标题领取文件。

## 如何判断一条链路是否跑通

|环节|已验证的离线行为|验证边界|
|---|---|---|
|[管理入口测试](../cmd/station/zones_admin_test.go)和[参数解析](../workspace/cli_test.go)|[14 条面板路由](PANEL.md)映射到管理步骤。`admin` 将参数数组交给解析器，17 个命令名有可执行的离线操作，包括资源、名单、配属、组件、模式和站点设置|完整参数表通过校验不代表每种操作都能执行。宿主命令和真实服务未接入|
|[画面与消息](../cmd/station/zones_panel_test.go)|按布局关联气泡，选中会话必须匹配。OCR 本身不生成独立复制证据|实际聊天身份、桌面交互、剪贴板和图片内容无法由标题证明|
|[权限与撤权](../cmd/station/zones_control_test.go)|会话和文件权限分开核对。联系人移除后清理对应待办、待发和待领取项，保留其他回合|未验证外部身份、服务端撤销传播和网络连接|
|[会话与答复](../orca/backend_test.go)|从合成回执判断是否送达、等待、重试或暂停，提取答复并检查敏感内容|真实终端的创建、发送及求助提示由调用者模拟|
|[任务与文件](../cmd/station/zones_transfer.go)|每回合独立传输空间，站端在本机临时目录执行固定任务，取回时核对摘要，再做审批、提示和领取|内存通道无法验证远端认证、磁盘权限或真实接收回执|
|[保存与中断](../cmd/station/zones_store_test.go)|专用目录恢复待确认回复与附件。已记录执行意图、尚未保存结果的固定任务按结果未知处理，不自动重跑|不接管旧任务，不迁移原客户端目录，断电持久性未验证|

[组合脚本](../scripts/zones.py)和[调用示例](ZONES.md)可用于复核。进程内 `recover` 只替换队列。`-offline-zones-log` 依赖显式快照导出和恢复。`-offline-zones-store` 才会在指定的[专用目录](STORE.md)中保存成功事件并在重启时装载。测试记录可能含明文消息、图片及附件，只使用可信的合成输入。

## 按原模块盘点

|范围|主要离线规则已对照|部分|待做|模块数|
|---|---:|---:|---:|---:|
|工作区控制面|2|25|19|46|
|微信通信区|3|29|4|36|
|合计|5|54|23|82|

每个顶层业务模块只计一次，不含包初始化、安装脚本、模板和外围服务。**已对照**表示主要离线输入输出有原函数差分和回归测试。**部分**表示仅覆盖局部规则或用模拟输入替代外部动作。**待做**表示该模块的主要职责尚缺对应实现。模块数不代表项目完成率。

### 工作区控制面

|参考模块|进度|对应实现和缺口|
|---|---|---|
|`contacts`|已对照|[名单](../workspace/contacts.go)的输入约束与更新，未核对宿主文件写入及通知|
|`validate`|已对照|[参数验证](../workspace/cli.go)的名称、参数顺序、编号、端口及错误优先级|
|`cli`、`errors`|部分|[离线分派](../cmd/station/zones_admin.go)支持部分管理动作。各命令实际执行错误与退出状态待核实|
|`runner`|待做|宿主命令执行与进程错误处理|
|`alloc`、`config`、`resources`|部分|[编号与配额](../workspace/manager.go)，缺少宿主资源实时清点|
|`state`、`role`|部分|[状态和角色](../workspace/lifecycle.go)，缺少系统账户与原状态文件的持久化|
|`features`、`components`、`wxmode`|部分|[能力和开关](../workspace/routes.go)，真实服务开关待核对|
|`lifecycle`、`hoststatus`|部分|[启停与健康判断](../workspace/lifecycle.go)，用合成观测值替代宿主机探测|
|`provision`、`destroy`|部分|[创建与移除](../workspace/manager.go)，系统级清理和失败恢复待做|
|`orcalink`、`filelink`|部分|[跨区配属](../workspace/routes.go)与独立文件授权，真实身份交接待核对|
|`setport`、`portgroup`|部分|[端口分配](../workspace/manager.go)，整组迁移和失败恢复待做|
|`compute`|部分|[站点配置](../workspace/station_settings.go)和[选择](../workspace/stations.go)，注册、续期及真实运行状态待测|
|`computeproto`|部分|[站点请求与取回](../cmd/station/zones_station.go)，用进程内连接联调|
|`osinfo`|部分|[版本与架构准入](../workspace/preflight.go)，未做实机探测|
|`resize`|部分|[资源调整](../workspace/resize.go)与启动容量复核，真实单元文件和重载待做|
|`hostpkgs`、`commpkgs`|部分|[主机依赖与通信区清单](PACKAGES.md)检查安装状态、缓存和补齐顺序。未联网或实际安装。|
|`agents`、`setup`|待做|软件安装、状态探测与修复尚未接入。|
|`inventory`|部分|[资源清单](INVENTORY.md)解析合成快照、统计容量及预览可用编号和端口，未采集真实主机。|
|`hostclean`、`hostproxy`、`residue`|待做|宿主代管服务、残留识别和清理计划未接入。|
|`compat`、`egress`、`dns`、`mihomo`、`openports`|待做|网络配置的兼容性、解析和状态核对|
|`files`、`homefile`、`rdp`、`identity`、`render`|待做|用户目录、远程桌面、身份管理与配置渲染|
|`orcaoffer`、`orcaupdate`、`pairing`|待做|消息服务的身份交接与更新。电脑端配对单独核对|

### 微信通信区

|参考模块|进度|对应实现和缺口|
|---|---|---|
|`commands`、`attach`|已对照|[指令](../wxbridge/route.go)与[附件说明](../wxbridge/files.go)的输入输出|
|`screen_diff`|已对照|[终端文字提取](../orca/screen.go)及[边界测试](../orca/screen_test.go)，输入为文本行|
|`layout`、`bubbles`|部分|[五点布局](../wxbridge/layout.go)和[气泡合并](../wxbridge/bubbles.go)，缺不同客户端主题及真实窗口校准|
|`ocr`|部分|[离线识别](../scripts/recognize.py)已运行原版模型，仅核对合成图|
|`run`、`bridge`|部分|[事件处理](../wxbridge/bridge.go)和名单重载，缺常驻进程与真实客户端状态|
|`gate`、`decide`、`sanitize`、`common`|部分|[路由判断](../wxbridge/route.go)和[文字规整](../wxbridge/text.go)，字符兼容范围有限，保留歧义拒绝|
|`seen`|部分|[历史对齐](../wxbridge/seen.go)，未验证真实滚动、遮挡和长期记录|
|`inbound`、`fileguard`|部分|[附件接收](../wxbridge/files.go)与[文件检查](../wxbridge/outbound_policy.go)，未对接实际客户端目录|
|`dispatch`、`reply`|部分|[队列与回执](../orca/delivery.go)支持重试和确认，未验证实际送达|
|`outbox`、`outfiles`、`redact`|部分|[出站审批](../wxbridge/outbound.go)支持提示、领取和过期，复杂内容及真实回执待核实|
|`backend`、`orca_client`|部分|[后端状态](../orca/backend.go)和[回执解析](../orca/client.go)，未调用外部助手|
|`xfer_client`|部分|[文件通道](../xfer/client.go)与[内存接收端](../xfer/server.go)，未连真实跨区服务|
|`store`|部分|[专用存储](../wxbridge/store.go)与[恢复](../cmd/station/zones_store.go)，未迁移原目录格式|
|`chat`、`ui`、`x11`、`probe`|部分|[会话与画面](CHAT.md)核对窗口候选、未读标记、匿名布局特征及投递前后变化。未操作真实桌面。|
|`diag`、`groupdiag`、`mem`、`notify`|部分|[诊断](DIAGNOSTICS.md)覆盖菜单、窗口分类、群提及、通知统计和内存计算，不接入真实通知总线或系统进程。|
|`filediag`、`filesamples`、`samples`、`yieldlock`|待做|完整样本集、收发文件诊断和进程让出机制待复原。|
