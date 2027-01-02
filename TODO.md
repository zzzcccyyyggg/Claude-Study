# 待办清单

[首页](README.md) · [状态快照](docs/STATUS-SNAPSHOT.md) · [清晰版说明](docs/RECONSTRUCTION-STATUS.md) · [项目总览](docs/PROJECT-STATUS.md) · [当前能做什么](docs/STATUS.md) · [分区逐项证据](docs/ZONE-COVERAGE.md#按原模块盘点) · [站端逐项证据](docs/COVERAGE.md)

当前基线为 **v0.1.80-offline**。本机能从合成消息一路跑到算力站回执，并能在无网 Linux 客机复测多进程、目录权限和工具配置。明文归档、开源移植、二进制行为复原分别记录证据。详见[本轮变化](docs/RELEASE-0.1.80.md)和[复测记录](docs/VALIDATION-0.1.80.md)。

[P0 实机联调](#p0-实机联调) · [P1 故障恢复](#p1-故障恢复与完整运行环境) · [P2 兼容性](#p2-原版差异与兼容性) · [已验收的离线功能](#已完成的离线基线)

## 本轮整理后的未完成总表

下表是进入详细条目前的快速索引。`离线接线` 表示源码已有可注入边界和拒绝测试，仍然没有连接真实系统。只有 `实机缺口` 项能在专用测试环境完成后，才可以把对应事项勾选。

| 编号 | 事项 | 当前状态 | 还缺的证据 |
| --- | --- | --- | --- |
| H1/H2/H3/H4 | 主机安装、维护、网络和文件权限 | 离线计划、目录安装、fake 回滚以及原始 `workspace-proxy`/`workspace-egress` 明文复原已覆盖 | 真实账号、挂载、配额、systemd、网络和文件服务 |
| W1/W2/W3 | 微信登录、桌面看守、收发和附件回执 | 合成事件、模式回执、空名单等待、X11 参数和租约已覆盖 | 真实客户端、窗口识别、送达回执和长时间运行 |
| A1 | 外部助手 | 本地受控 CLI、取消和队列边界已覆盖 | 真实助手会话、工具执行、重连和并发 |
| S1/S6/S7 | 电脑安装、SSH 配对、算力站现场和命令入口 | Linux 非 root 常驻流、身份预检、重连、命令对照已覆盖 | 真实 SSH、系统登记、跨机撤权和 Windows 安装生命周期 |
| S2/S4/S5 | VM、工具链和固定任务 | 协议回执、固定 `virsh`/工具链边界和离线任务已覆盖 | 真实镜像、桌面、下载、任务依赖和失败回退 |
| S3/E1/E2/E3/E4 | 跨区交付、续传、兼容性和平台 | 合成三区、本机 8 GiB 共享目录往返和跨客户端续传已覆盖 | 跨机 8 GiB 往返、断电恢复、arm64 真机和 Windows 安装生命周期 |
| O1 | 运行观测与安全运营 | 审计字段脱敏和基础失败边界已覆盖 | 日志汇聚、告警、轮换、备份恢复和长期指标 |
| M1 | 管理面板与主机状态 | 40 条原版管理路由均有本地示例，详情、名单、档位、任务清单、启动余量、配属和渠道已复测。另有本地群聊自检与原任务恢复 | 仍缺主机实时数据、真实管理服务和五类预览背后的服务验证，见[逐项对照](docs/ORIGINAL-MANAGEMENT-API-AUDIT.md) |

详细验收条件仍按下面的 P0、P1、P2 顺序维护。发现新的缺口时，先归入这张表，再补到对应编号，避免未完成事项散落在各文档中。

## 下一步核验

- [ ] 同步计划和提交应只处理新旧清单涉及的路径，验证客机新建无关产物时的原位保留、目录冲突、并发写入和失败回滚。当前仍会检查完整项目树。
- [ ] 管理同一站点的两个标签页同时编辑时，旧表单保存前要复核站点身份与当前配置。独立电脑端演示的过时工作盘保护不覆盖工作区表单。
- [ ] 普通迁移继续核对群助手等待人工处理提示和网络恢复提示，原授权、群成员或收件人变化时不能转送。普通提醒所需的归属索引缺失或仍依赖 `unsent/` 的记录应保留完整备份。
- [ ] 使用真实分开的客户机、站端和客机验证[同步版本组合](docs/PC-SYNC-COMMIT.md)以及[断电后重开同一站盘](docs/PC-UPLOAD-REUSE.md)的行为。旧客户端需要先更新。

- [ ] 在可重置设备上核验块设备写满、同步或改名失败、真实掉电后的收件去重与待确认答复。已测单文件上限、[进程中止](docs/WECHAT-SESSION-INTERRUPT.md)和[客机内存盘空间耗尽](docs/WECHAT-SESSION-ENOSPC.md)。
- [ ] 取同一测试工作区的[静态文件通道清单](docs/WORKSPACE-FILES-LIST.md)和[服务文件记录](docs/WORKSPACE-FILE-UNIT.md)，与实际安装、开关、权限、连接结果逐项核对。确认配属变化后旧联系人和错误窗口都不能领取。
- [ ] 在专用测试电脑验证任务排队与取消的实时显示。对照直连和经由站端的排队数，确认初始化读数与[预留内存释放](docs/STATION-VM-CAPACITY.md)的时间点。逐类核验原版工具产生的文件和回执，保留超限与失败用例。
- [ ] S1/S2 在测试电脑核对[本机设置界面](docs/STATION-OWNER.md)与真实站点的双向变化。需要原生配对、连接、任务活动与用量、Windows 安装和 Mac 更新服务的实测。现有两个页面只控制各自临时盘。
- [ ] H1 用跨端口组迁移前后的同批副本，核对[配置和清单](docs/WORKSPACE-PORT-GROUP.md)短暂不一致时的状态与恢复顺序。原始主机导入尚未纳入管理配置目录。
- [ ] A1 将[助手回显](docs/WECHAT-ECHO.md)与实际终端折行、控制字符和流式输出逐条核对，覆盖多轮相同文字与不同附件。
- [ ] S5 补[四类表格输入](docs/FIXED-TABLE-RECEIPTS.md)在原始执行环境下的处理中提示、超限和移动后重试。当前入队检查与工作线程复核已分开。
- [ ] S2 对照实际关闭失败、暂停和唤醒后的[内存预留与桌面生效时间](docs/VM-POWER-OBSERVATIONS.md)。区分同一轮运行的重复采样和一次成功重启。
- [ ] S5 将[日期与布尔统计](docs/TABLE-CALENDAR.md)中的分数日舍入、大小写、非标准日期与原工具逐项对照。固定样本已验证整日平均值。
- [ ] H4 对照实际服务和监听端口，核验[文件服务独立启动](docs/WORKSPACE-FILE-SERVICE.md)与微信内部互传各自的可用时机。测试重试和组件切换后在面板及命令行看到的状态。
- [ ] S3 已按[本地管道实际写入量](docs/GATE-UPLOAD-INTERRUPT.md)记录上传。继续对照原网关在短写、通道重置和回执丢失时的读入量与站端落盘量。交付仍需回执和文件校验。
- [ ] S5 用固定样本对照原工具的类型推断、联表、空字符串与长表头导出。内置查询已覆盖[整列文本和数字比较](docs/QUERY-TEXT-EXTREMA.md)，仍缺原机混合类型、日期转换和转义零字符的对照。
- [ ] M1 在带有稳定实例标识的管理环境中验证工作区拆除并复用同一编号的情况。[本地面板](docs/PANEL-TARGET-ALLOCATION.md)已能拒绝两次刷新之间的同号替换。旧客户端只提交编号，仍有误选风险。
- [ ] M1 实机验证[按站编辑](docs/PANEL-STATION-EDIT.md)在多窗口、重连与持续上报时的时序。离线计数仅表示最近一次可用上报，不能排除同一数量下任务发生替换。
- [ ] E2 [逐项发布项目](docs/PC-SYNC-FILES.md)仍需验证进程被终止、系统掉电、跨进程观察到部分结果时的恢复。保留冲突文件，不能自动把它们判为暂存垃圾。
- [ ] W2 在测试账号核对[群中断提示](docs/WECHAT-GROUP-NOTICE.md)和[漏读提及](docs/WECHAT-GROUP-MENTION.md)能否到达。仅凭旧摘要无法知道当时谁在发言，也无法证明当时的名单与导入名单相同。对照两种[发送失败](docs/WECHAT-GROUP-DELIVERY.md)的存档与停发时机。
- [ ] H2 对照同一工作区的[静态智能体清单](docs/WORKSPACE-AGENT-STATUS.md)与实际运行、升级和修复结果。单有命令文件和缓存版本不能证明登录或运行成功。
- [ ] W2 在真实看守进程上测量[名单重载](docs/WECHAT-WATCH-RELOAD.md)与模式并发时的时差、写入中断后的恢复和心跳。离线已覆盖正常 30 秒、空名单 5 秒的比较时点。
- [ ] E2 核验算力站进程退出时尚未领取的后台任务。[原进程仍在](docs/PC-JOB-REGRANT.md)时，重新授权后可以领取。[冷启动无法查单](docs/ASSISTANT-LOST-JOBS.md)时，只提示结果未知。仍需实机判断断开后站端任务是否继续运行。
- [ ] W3 继续核对[首次配属文件通道提示](docs/WECHAT-MISSING-CHANNEL-OLD-READ.md)的旧程序续写兼容性。只读复测表明 v0.1.75 拒绝有该标记的记录，v0.1.76 与 v0.1.79 均可打开。普通导入缺少创建历史，仍不能仅凭开关推断原因。

## 代理生命周期补充

已验证 `StartProxyHTTP` 的本地监听、超时、请求头限制与关闭，`proxyListener` 的槽位归还和空闲回收，以及 `ProxyStream` 的注入式转发。原始 `CONNECT` 从 `RequestURI` 读取目标，普通 HTTP 允许查询串并拒绝用户信息、不透明 URL 和片段。仍需验证真实授权、撤权后活动连接关闭次序、槽位容量及上游取消来源。见[目标解析](docs/VM-PROXY-TARGET.md)和[代理审计](docs/VM-AGENT-PROXY-AUDIT.md)。

## 已完成的离线基线

<details>
<summary>展开已验收的离线功能和证据</summary>

- [x] [面板示例](docs/ORIGINAL-MANAGEMENT-API-AUDIT.md#如何复查)覆盖已保存原版服务的 12 条 GET 和 28 条 POST，7 条扩展示例另计。每个示例独立回放。
- [x] [工作区详情](docs/PANEL-WORKSPACE-DETAIL.md)分开显示保存记录与运行观测，[区域表单](docs/LOCALE.md#在面板里操作)可在创建时选择时区、语言和尺寸。旧响应不能覆盖新记录。
- [x] [微信名单](docs/PANEL-CONTACTS.md)区分多人输入与带标点昵称，切换助手只清空当前行的模型和强度。
- [x] [算力站状态](docs/PANEL-COMPUTE-STATUS.md)分别显示有效档位、一号站观测和运行中任务，空清单与离线清除旧任务。

- [x] [隔离区主机状态](docs/WORKSPACE-HOST-STATUS.md)从副本核对装机配置、分配容量和端口组。未保存的现场值维持未知。
- [x] [第 86 组](docs/PC-JOBS-DETAILS.md#第-86-组查单)在二号站验证自检和异常表格的查单、重开、授权撤销与原私聊答复。
- [x] [第 87 组](docs/WECHAT-ALIGNMENT.md)对照私聊失去对齐时的提示及去重，使用原版函数、合成画面和已保存的旧版记录。
- [x] [第 88 组](docs/WECHAT-CONFIRMATION-CLOCK.md)核对人工确认超时，保留滚动期间的到达时刻，按稳定读屏和该屏前序处理耗时判断是否过期。
- [x] [第 89 组](docs/WECHAT-CONFIRMATION-CLOCK.md)核对群成员消息限流与提醒的两个计时点。
- [x] [第 90 组](docs/WECHAT-CONFIRMATION-CLOCK.md)按处理时刻核对无文字私聊的一分钟提醒间隔，覆盖人工模式。
- [x] [第 91 组](docs/FIXED-ZIP-PARITY.md)在二号站拒绝过长成员，原回合缩短后可打包、重开、领取与解包。另用上版体验包核对升级后的旧成果。
- [x] [第 92 组](docs/WECHAT-UNSENT-NOTICES.md)在第二次明确失败时保留缺件原文。失败提示不再触发另一条提示，原联系人失去授权后也读不到存档。
- [x] [第 93 组](docs/QUERY-CELL-PARITY.md)的两个助手分别取回同一批 JSON 的查询结果。旧版已生成的表格保持原样，新版计数区分空文本和缺失值。
- [x] [第 94 组](docs/WECHAT-MODEL-HINTS.md)可分别确认群答复与主控私聊提示，连续迁移后保留归属。更换主控时撤销旧提示。切换模型后仍能读出上次答复时间。
- [x] 面板用[主机容量](docs/PANEL-HOST-CAPACITY.md)判断能否启动。网关按[普通目录流量](docs/GATE-TRANSFER-ACCOUNTING.md)统计续传速度。
- [x] [第 95 组](docs/FIXED-FILE-MESSAGES.md)从打包、校验到领取和重新解包，核对任务完成说明及摘要不符的私有终端提示。
- [x] [第 96 组](docs/PANEL-COMM-CREATE.md)在仅群、仅私聊、关闭和双开之间迁移。停用渠道保留原名单，群任务只回到发话人所在群。
- [x] [第 97 组](docs/QUERY-TEXT-EXTREMA.md)对照文本与数字两种顺序、关联行和未匹配行。两份 CSV 由原私聊领取，重开后拒绝重复领取。
- [x] [第 98 组](docs/STATION-VM-CAPACITY.md)让二号站的虚拟机和自检共享内存。关机和调整额度可以唤醒原任务，撤权与取消分别确认结果。
- [x] [第 99 组](docs/ASSISTANT-LOST-JOBS.md)重开后仅向原私聊提示一次。相同提示分别确认，升级前后没有重派。原进程尚在时可[恢复权限后领取](docs/PC-JOB-REGRANT.md)。
- [x] [第 100 组](docs/WECHAT-MISSING-CHANNEL.md)只给首次配属、未开通文件的原私聊补一次文字提示。撤权和同号重建后旧回执失效，旧版答复不补发。
- [x] [第 101 组 · 旧群消息处理中断](docs/WECHAT-GROUP-NOTICE.md)　用保存的名单和两个槽号表核实主控。只提醒一次，缺少归属证据时跳过。
- [x] [第 102 组 · 群提及已滚出屏幕](docs/WECHAT-GROUP-MENTION.md)　按七组画面确认是否漏读，保留主控与群归属，连续迁移后拒绝旧回执。
- [x] [第 103 组 · 文件服务单独失败](docs/WORKSPACE-FILE-SERVICE.md)　工作区已启动时独立记录文件服务，带历史恢复后，原私聊仍能领取待发附件。
- [x] [第 104 组 · 群提醒投递失败](docs/WECHAT-GROUP-DELIVERY.md)　两次失败后，中断提示直接结束，漏读提醒只存一次，失败说明不再触发提醒。
- [x] [第 105 组 · 表格统计的日期与布尔列](docs/TABLE-CALENDAR.md)　二号站前台和后台分别统计。不同会话不能代领，混合列保留文本。
- [x] [第 106 组 · 助手回显与回复边界](docs/WECHAT-ECHO.md)　只在识别回显时做字符归一。保留回复原字形，不把上一轮的出件提示发给当前会话。
- [x] [第 107 组 · 四类表格任务的完成提示](docs/FIXED-TABLE-RECEIPTS.md)　分别核对概览、统计、查询和转 Excel。旧任务按原记录领取，原 CSV 和工作簿保持可读。
- [x] [第 108 组 · 私聊附件和磁盘提醒迁移](docs/WECHAT-PRIVATE-NOTICES.md)　已暂停时迁移六种附件异常和低磁盘提醒，核对原收件人、顺序及撤权。
- [x] [第 109 组 · 人工暂停期间的出件扫描](docs/WECHAT-PAUSED-OUTPUTS.md)　已发布附件仍需两次稳定观察。暂停时禁止发送和领取，恢复后按原接收人确认。
- [x] [第 110 组 · 群与私聊恢复提示](docs/WECHAT-RECOVERY-HINTS.md)　重开保留原会话，收件人撤权时拒绝迁移，第二次明确失败只归档一次。
- [x] [已配属电脑设置](docs/PANEL-STATION-EDIT.md)　直接暂停、恢复、暂时离线和请求重连。旧标签页、重复提交和错误站号均有复测。
- [x] [工作区系统信息](docs/WORKSPACE-STATUS-FACTS.md)　合成主机样本按归档字段读取，无样本时兼容旧输出。
- [x] [项目文件](docs/PC-SYNC-OBSERVE.md)　未跟踪产物与备份逐字节核对。[同项目同编号](docs/PC-SYNC-RETRY.md)重复发起不清空进度。
- [x] [清单与单元](docs/WORKSPACE-CORE-UNITS.md)　区分三个核心单元、[桌面未安装和文件缺失](docs/WORKSPACE-DESKTOP-STATUS.md)。[通信包清单](docs/WORKSPACE-COMM-STATUS.md)支持保留原文的部署清单，不下载安装包。
- [x] [名单输入](docs/WORKSPACE-CONTACTS-INPUT.md)　直接命令接受可空的模型和强度，区分私聊和群错误。已验证旧索引拒写和名单字节。
- [x] [项目提交](docs/PC-SYNC-COMMIT.md)　原版两种成功回执、旧版完成标志、未确认事务保留和显式再试。
- [x] [换名复用](docs/PC-UPLOAD-REUSE.md)　保留同一站盘时重启后可核实同一内容并生成另一份独立文件。三区共享站盘仅允许同批次复用。
- [x] [电脑端设置](docs/STATION-OWNER.md)　演示面板及独立入口均可使用。两种平台样例覆盖 18 条原始请求路径。真实浏览器点按、配置草稿、二次确认和旧盘拒绝分别复测。
- [x] [端口组配置](docs/WORKSPACE-PORT-GROUP.md)　副本含有配置时按原文检查。无效值会在写入前报错，无配置保留旧读取方式。
- [x] [桌面与远程桌面设置](docs/WORKSPACE-DESKTOP-STATUS.md)、[名单检查时序](docs/WECHAT-WATCH-RELOAD.md)、[任务退出码与耗时](docs/VM-NATIVE-JOB-MESSAGES.md)和[虚拟机重复采样](docs/VM-POWER-OBSERVATIONS.md)已做离线对照。
- [x] 同号工作区重建后，[面板](docs/PANEL-TARGET-ALLOCATION.md)清除原选择，保留正在填写的内容。[隔离区](docs/WORKSPACE-FILE-UNIT.md)可从副本核实服务文件是否存在。
- [x] [微信看守](docs/WECHAT-WATCH-RELOAD.md)可等待写锁、重载名单并重开原目录。[上传中断](docs/GATE-UPLOAD-INTERRUPT.md)按管道实际接收字节计数，仍单独校验最终回执。
- [x] [群聊自检](docs/PANEL-GROUP-TRIAL.md)按群和发话人核对回执。切站后回原站继续，私聊主控换序或下载清单不可读时保留待领 CSV。
- [x] [安装状态](docs/WORKSPACE-AGENT-STATUS.md)用只读副本核对 76 条智能体记录。[微信看守](docs/WECHAT-WATCH-MODE.md)按新序号切换模式，名单为空时保留请求。
- [x] [切换前查单](docs/STATION-JOB-SNAPSHOT.md)复用 45 秒客户端请求时限。站端从同一次读取生成运行列表和排队数。
- [x] [无署名的旧群标记](docs/WECHAT-GROUP-RESTART.md)经核实后只记录中断。带历史重开不会重派。[五处空间耗尽](docs/WECHAT-SESSION-ENOSPC.md)均检查了失败前后的会话字节。
- [x] [主机空间](docs/PANEL-HOST-STORAGE.md)用合成清单显示根分区、家目录、大目录和未用数据盘。实机磁盘采集与清理仍在 H2、O1。
- [x] [旧目标的静态汇总](docs/WORKSPACE-RETIRED-SUMMARY.md)仅在普通副本有已拆除、保留家目录和双通道关闭证据时，允许列出其余工作区。站端导入仍拒绝失效配属。
- [x] [已发布文件计量](docs/VM-FOLDER-RECOUNT.md)在完整重开后继续核算空间。[三次独立启动](docs/PC-TRANSFER-LAB.md#三次独立启动)对照实际文件、字节统计和站端状态。

- [x] [第 85 组](docs/WORKSPACE-FILES-DELIVERY.md)从带索引的副本选出乙区两行清单，模拟私聊提交并领取 ZIP，验证甲区及错误窗口不能领取。
- [x] [静态文件通道](docs/WORKSPACE-FILES-LIST.md)覆盖空目录、自定义用户、已销毁记录、链接和索引副本。查询不修改目录。
- [x] [命令和成果](docs/PC-TASK-OUTPUT.md)区分目录缺失和暂时离线。校验、ZIP、表格等在前台、后台和延后领取路径核对回执。另测限速后等待、重复进度、旧会话及[直连 VM 排队数](docs/VM-AGENT-QUEUE.md)。
- [x] [通信区进程中止](docs/WECHAT-SESSION-INTERRUPT.md)在收件改名前、确认提交后分别中断并重开，验证重试和重复确认行为。

- [x] [群等待提示](docs/WECHAT-GROUP-WAITING.md#第-84-组群任务)连续迁移两次，提示和最终答复各自归属于原主控及原群。更换主控或撤销成员后不能改投。
- [x] [资源与功能](docs/WORKSPACE-INSTALLED-PROFILE.md)共 23 组配置核对，含 6 组导入、导出与重开。预留端口和零值分别保存，旧版历史沿用旧读取逻辑。
- [x] [共享目录续传](docs/VM-UPLOAD-RESUME.md)校验记录用途、区间与实际暂存长度。同长内容变更在提交时由整文件校验发现。
- [x] [任务上限刷新](docs/WORKSPACE-COMPUTE-LIMITS.md)对照九轮刷新。可[补发模式与备注](docs/WORKSPACE-REPUBLISH.md)。撤权后重新开启不自动恢复权限，未配对副本可在明确关闭且无授权时导入。
- [x] [答复与附件](docs/WECHAT-ANSWER.md)对照 8 组原版输入。第 83 组把二号站的表格经复核后迁移，错聊、撤权及重复确认都不能代替原私聊确认。[归档故障](docs/WECHAT-ARCHIVE-COLLISION.md)另验写入一半失败和重开。
- [x] [长扫描](docs/PC-TRANSFER.md#长传输和下一条请求)覆盖首次检查、上传前摘要和提交前复核。[同步计划](docs/PC-SYNC.md#计划页的省略值与空值)区分省略字段与显式空值，计划出错不上传或提交。
- [x] [设置页的 18 条路径](docs/STATION-UI-PARITY.md)逐一列明原版依据、回放情况及实机缺口。另验证桌面层状态和两次连接之间的模拟确认不能混用。
- [x] [统一复测](docs/OFFLINE-LAB.md)把 13 组无网 Linux 客机实验汇总成 JSON，单列选中项、失败、跳过和同名程序摘要冲突。


- [x] [组件选择与固定任务授权](docs/ISOLATION-PARITY.md#停机组件和固定任务授权)核对停机保存、先授权后配对、清空权限和导出复读。不会启动服务或生成配对。
- [x] [微信存档同名冲突](docs/WECHAT-ARCHIVE-COLLISION.md)把 8 组原版写入异常与站端配对，另测保存失败后的重开和豁免记录。
- [x] [项目同步](docs/PC-SYNC.md#两套客户端交替同步)先核对目标与虚拟机状态，运行两组各六步项目同步。[长传输](docs/PC-TRANSFER.md#长传输和下一条请求)覆盖去重等待、分块校验和确认后下一文件的连接处理。

- [x] [隔离区工作区状态](docs/WORKSPACE-RECORD-STATUS.md)支持按编号查询记录和内存样本。13 次目录查询中包含 2 次拒绝检查，另用断网客机核对目录索引和链接处理。
- [x] [微信发送失败](docs/ASSISTANT-REVIEW.md#待发正文连续失败)对照私聊与群聊，连续两次明确失败只保存当前正文并提示一次。旧版已写成提示的记录保留原类型。
- [x] 网关为虚拟机文件放取和项目计划、提交的[长操作回执](gate/control_deadline_test.go)单独设置写入时限，核对错误、断线和后续状态查询。
- [x] [工具链输出与续读](docs/PC-TOOLCHAIN.md)核对 243 组原版输入，含 9 组中断和 17 组续读。直接固定检查也会核对退出码、取消和超时标记。

- [x] [旧答复复核](docs/ASSISTANT-REVIEW.md)将原版派发器的八对中断记录导入通信区，复核前后会话目录字节一致。三段答复确认后保留待收取请求。
- [x] [算力站状态查询](docs/ISOLATION-PARITY.md)从已保存目录读取登记、有效期和最近传输。六组原版输入和三次目录检查通过。离线状态不推断在线。
- [x] [多站连接和端口登记](docs/PC-ROUTING.md)通过 115 组对照，含两处有记录的报错修正。断网客机另检查[三站重连与端口冲突](docs/PC-AGENT-KEEP.md)。

- [x] [原始部署归档](docs/ORIGINAL-DEPLOYMENT-ARCHIVE.md)按 129 个文件核对，并单独检查 84 份 Python 语法。
- [x] [隔离区副本管理](docs/ISOLATION-PARITY.md)读写指定目录中的清单和组件状态，异常写入可回退。单独刷新通信名单与原函数连续六轮对照。[微信与助手](docs/WECHAT-PARITY.md)完成 124 组明文对照，含旧快照回放、问题回显、已确认请求恢复和收件人撤销。
- [x] [pc 命令](docs/PC-SOURCE-PARITY.md)通过 333 组直接对照及 4 组全局 JSON 扩展检查。另有 [95 组 VM 命令](docs/PC-VM-FILE.md)覆盖文件、关机与桌面回环地址。电脑端[控制面](docs/COMPUTE-STATION-CLI.md)对比两份程序的状态与退出结果。
- [x] [断网五进程联调](docs/PC-AGENT-LAB.md)验证非 root 的实际常驻连接、网关重启后重连、任务与环境转发、端口清空及 PID 锁释放。[三站常驻](docs/PC-AGENT-KEEP.md)补测晚加入和单站独立重连。
- [x] [VM 工具配置](docs/VM-TOOL-PROXIES.md)对照原版和复原程序的文件字节、返回位及重复执行，另有 [APT](docs/VM-AGENT-APT.md)、[归档](docs/VM-TOOL-ARCHIVES.md)和[链接](docs/VM-ARCHIVE-LINKS.md)的合成验证。
- [x] [直接传输](docs/PC-TRANSFER.md)完成 8 GiB 的本机实盘往返和四次进程中断。[原客户端交换续传](docs/PC-TRANSFER-LAB.md)确认同一份下载记录能双向复用。
- [x] [项目同步](docs/PC-SYNC.md)加入文件身份、变更、硬链接集合、清单与块摘要检查。[APT 状态恢复](docs/VM-AGENT-APT.md)在独立目录中处理属主事件、锁和失败重试。
- [x] [发布包核对](scripts/verify_release.py)包含清单、摘要、干净目录重建及 Windows 四个程序的本地调用。

- [x] 三区合成联调，包含消息归属、工作区排队、助手回执、算力站任务、文件取回、确认、重试和恢复。
- [x] `compute-gate`、`pc-agent`、`station`、`vm-agent` 的控制协议、权限边界、分块传输和固定任务离线实现。
- [x] Linux 独立目录的安装、账号文件规划、属主与 ACL 核验、漂移拒绝和安全卸载。
- [x] Linux `pc` 的状态、选站、作业、端口、工具链请求、固定任务清单和分段回执校验，工具链终态还会核对任务编号。
- [x] Linux `pc` 的虚拟机 `ensure`、`stop`、`打开` 与 `放/取` 控制入口。核对回执大小、同名文件、选站和中断取消，保留 `open` 和 `put/get` 别名。
- [x] 无 `MediaInfo.exe` 时的 MP4/MOV/WebM/MKV 视频信息探测，覆盖时长、尺寸和编码，并允许正常音频或其他非视频轨存在。MP4/MOV 走 ISO BMFF 后备，WebM/MKV 走受限 EBML 后备，均限制快照大小并拒绝截断、越界和异常数值。
- [x] Windows x64 体验包、源码包、跨平台构建和私有复验报告。
- [x] 微信桌面边界审计，覆盖离线窗口状态、选聊、人工模式、附件保护、待发与未知送达。
- [x] 网关审计操作白名单，未知操作固定为 `unknown`，避免路径和密钥进入审计 JSON。
- [x] `station.status` 回执边界校验，拒绝负容量、异常工作负载、非法或重复活动任务，并保持上一份有效状态。
- [x] 微信看守的旧代际回调保护和非空事件编号校验，迟到 worker 不得覆盖当前状态。
- [x] 主机卸载的取消与失败保护，删除过程中保留隔离目录，支持复核和重试。
- [x] 源码封包忽略根目录 `go test -c` 产生的 `*.test` 构建产物，避免交叉编译测试文件污染源码包。
- [x] 卸载隔离目录的再次核验与续删，拒绝非法隔离名，并在失败时返回可复核路径。
- [x] `pc vm connect` 的受控 `pc-agent` 启动入口，固定 `/usr/local/bin/pc-agent --socket`、普通账号、净化环境、Linux 独立会话和最多 70 秒的 `stream_connected` 轮询，避免 CLI 绕过部署身份或直接建立第二条流。
- [x] `pc --站 N` 和 `PC_STATION=N pc ...` 的一次性选站，不修改 `pc 用 N` 的持久状态；`pc` 退出码按原版区分成功、用法错误、离线和其他失败。
- [x] 外部助手 CLI 在 Unix 上使用独立进程组，超时或取消时终止整组，避免分页器或语言运行时泄漏；Windows 保留原生取消路径。
- [x] 微信桌面适配器可使用 `DesktopLease` 记录 owner、PID 和启动代际，拒绝第二个活动进程并忽略旧进程迟到的退出通知。另有 `AcquireDesktopProcessLock`，Unix 使用 `flock`，Windows 使用 `LockFileEx`，锁由打开句柄持有并在进程退出后自动释放，路径祖先会拒绝 symlink 和非 sticky 的组或其他用户可写目录。`DesktopSupervisor` 已把 OS 锁、租约和 `Watch` 代际接成一个适配器边界，要求真实启动后显式提交 PID，并拒绝活动 worker 仍在运行时释放锁。该适配器不伪造微信登录或窗口识别。
- [x] 受控 Orca CLI 已补上原版 `/停` 的固定 ESC 中断入口，校验 `send.accepted` 后保留原任务继续等待，不把“接受按键”误报为空闲。
- [x] 独立 `cmd/workspace-ctl --offline` 入口只解析原版管理命令并输出无副作用计划，明确标记 root 和主机状态依赖。
- [x] `cmd/workspace-ctl --observe ABSOLUTE_ROOT` 只读采集显式根目录的主机准备字段，逐级拒绝 symlink，不读取当前电脑默认根目录，不执行命令或服务管理。
- [x] `internal/hostinstall` 提供显式 `TargetRoot` 和 `BuildExecutionPlan` 边界，固定映射主机命令步骤并拒绝隐式当前根目录；`workspace-ctl --plan-target ABSOLUTE_ROOT -- COMMAND ...` 已提供同一计划的 JSON 入口。它只生成计划，真实账号、服务、网络和挂载执行仍未接入。`TargetRoot.Validate` 逐级拒绝符号链接、非目录和路径穿越。`BuildExecutionPlan` 不执行任何主机动作。`scripts/four_process_smoke.py` 已补充子进程退出码、套接字清理和 relay 线程停止的成功条件。
- [x] 主机执行器在调用方取消后使用默认 30 秒上限的独立清理 context 逆序回滚已完成步骤，避免取消留下部分变更。`ExecutorOptions.RollbackTimeout` 可缩短上限，回滚失败会保留原始错误并标记 `rollbackError`。
- [x] 新增 `cmd/compute-station` 的离线控制面入口，复原 `--version`、`pause`、`resume`、`stop`、`mcp-init` 和受限 `mcp-check`。`control.json` 采用原子替换并写固定审计，状态路径拒绝符号链接祖先。`pair`、`run` 明确拒绝真实 SSH 和常驻 worker，真实电脑安装仍属于 S1/S6/S7。
- [x] 一次性配对文件使用同目录 rename/tombstone 事务，成功后删除、拒绝后恢复、崩溃保留 tombstone，并拒绝符号链接祖先。`gate.FilePairConsumer` 只负责持久化消费边界，不执行 SSH 或写入 `authorized_keys`。
- [x] 已准备的 Station Lab QEMU 客机可通过 `QEMUCommand.Run(ctx, timeout)` 有界启动并读取 `reply.bin`，校验 Linux PID 1、结果大小、SHA-256 和 guest 错误。它仍需要调用方准备 kernel、initramfs 与固件。
- [x] `vm-agent` 的离线表格查询输入也使用有界可取消读取，保留 `limit+1` 文件增长检测。
- [x] Windows 体验包同时打包 `station.exe` 与离线 `compute-station.exe`，并在包内说明其控制面边界。
- [x] 直接 `pc script` 已恢复单程序、`--bg`、`--并行` 和 `:::` 批次参数，使用固定任务协议提交并核对回执，输出会脱敏控制字符和双向字符。
- [x] `compute-station pair --dry-run --pair-file` 已能在不写状态、不写私钥和不 SSH 的前提下核验离线配对材料的用户、路由、Ed25519 公钥、指纹、一次性授权行和部署身份。
- [x] `workspace.InspectAgentTree` 已能对显式 synthetic root 做只读智能体现场检查，复原 npm/native 的 ok、broken、absent、版本、最小尺寸、属主回调和升级残留判定。
- [x] 对照并端口化原始 Windows compute-station 到 cmd/compute-station-live，保留真实 pair、run、SSH hello/station.status、spool、锁、沙箱和 MCP 逻辑。它只在显式 live 命令下构建和运行，不接入默认离线包。
- [x] 对照并端口化原始 Linux compute-gate 到 cmd/compute-gate-live，保留 SSH 公钥授权、一次性配对登记、站端状态、策略档位、Unix 套接字、RPC 转发、心跳和传输统计。它只在显式 live 命令下构建和运行，不接入默认离线包。
- [x] `pcagent.RunWithDial` 与跨包集成测试在临时 Unix socket 上联跑 `gate.ServeLocal` 和 `stream.pc`，覆盖握手、连接状态、取消和网关套接字清理。该测试使用显式注入传输，不替代真实部署目录、`SO_PEERCRED`、SSH 配对或跨机验收。
- [x] `pcagent.RunWithDial` 对空 context 做安全归一化，并保留注入 dial 的原始错误，避免集成适配器因 nil parent panic。该保护只覆盖显式注入入口，默认 `Run` 和 `RunPersistent` 仍使用部署身份与 Unix 套接字检查。
- [x] `cmd/pc` 客户端核对每个回复帧的请求编号，错配回执固定拒绝，避免并发或迟到回执串入当前请求。
- [x] 新增离线 cmd/wxbridge 控制面，覆盖 version、status、pause、watch、diag、calibrate 和 worktree，状态使用受保护本地存储，不启动真实微信、X11 或网络。
- [x] 新增 workspace.BuildPairFile 纯内存配对材料构造器，生成 Ed25519 私钥、公钥、指纹、一次性授权行和部署身份摘要，不写文件、不消费状态、不发起 SSH。
- [x] Windows compute-station 控制状态使用 MoveFileExW 原子替换，重复 pause/resume/stop 写入在目标文件已存在时保持可用。
- [x] `vmagent.GuestSession.Handle` 对空 context 做安全归一化，避免公共 guest 请求入口在生命周期检查时 panic。
- [x] `vmagent.LocalJobs.StationRequest`、`FolderService.Handle`、`FileArea.Copy`、`FolderService.CopyStream` 和 `FixedJobs.Handle` 对空 context 做安全归一化，普通文件与任务请求拒绝 ID=0，仅保留内部 `fixture.folder` 分块通道。
- [x] 主机执行器在执行第一步前检查调用方 context。已经取消的 `--apply` 请求不会调用注入 runner，也不会产生主机步骤。该保护仍不等于真实 Linux/root/systemd 执行。

</details>

## 当前未完成事项按区域汇总

按区域查找待办，点击编号可跳至相应优先级的验收条件。

| 区域 | 已经整理好的部分 | 尚未完成的部分 |
| --- | --- | --- |
| 微信通信区 | 合成私聊、群聊、附件归属、分段、重试、领取和回放 | 真实微信登录与窗口识别、实际收发和送达回执、桌面长时间运行、异常切换后的人工接管，见 [W1](#p0-实机联调)、[W2、W3](#p1-故障恢复与完整运行环境) |
| 隔离区与助手 | 工作区、权限、队列、迁移、文件历史、断网目录安装、升级回退和安全卸载 | 真实系统账号、挂载、配额、systemd、网络隔离、真实外部助手和主机级删除，见 [H1、A1](#p0-实机联调)、[H2 至 H4](#p1-故障恢复与完整运行环境)、[M1](#p2-原版差异与兼容性) |
| 算力站 | `compute-gate`、`station`、`vm-agent`、`pc-agent` 协议、配对状态、固定任务、分块传输和临时接线脚本 | 真实电脑安装、跨机配对、`pc-agent` 部署身份、真实 VM 启停与桌面、工具链安装、Windows 生命周期，以及原版命令的直接入口边界，见 [S1](#p0-实机联调)、[S2、S6](#p1-故障恢复与完整运行环境)、[S4、S5、S7、E4](#p2-原版差异与兼容性) |
| 跨区交付 | 合成环境里的选站、打包、传输、回执、恢复和去重 | 真实微信、真实助手、另一台电脑和真实 8 GiB 文件共同参与的一次端到端验收，见 [E1](#p0-实机联调)、[S3、E2](#p1-故障恢复与完整运行环境) |
| 运营与安全 | 输入校验、权限边界、审计残留、失败回滚和脱敏测试 | 日志与告警、密钥轮换、备份恢复、升级窗口和长期运行指标，见 [O1](#p1-故障恢复与完整运行环境) |

下面按交付顺序排列。每项写明需观察的结果。完成后勾选，并补上对应提交、可复测步骤和实际结果。实机检查只用专用测试账号、测试数据和可重置设备。

## 优先级说明

- **P0** 是能否交付整套项目的实机闭环，必须先完成。
- **P1** 是主机维护、网络、权限、桌面、虚拟机和故障恢复，决定能否长期运行。
- **P2** 是原版命令、任务格式和平台差异，决定兼容性和替代程度。
- 清单中的“已覆盖”只表示离线代码或合成回放已有证据。没有专用测试机、真实账号或真实依赖的项目仍保持未勾选。

## P0 实机联调

建议先做 H1，随后并行验证 W1、A1 和 S1。前三个区域都能独立运行后做 E1。

- [ ] **H1　干净主机安装与隔离**　从[独立目录安装](docs/HOST-INSTALL.md)推进到测试机上的账号、挂载、配额和服务。`internal/hostinstall.Executor` 已提供显式 Linux/root/变更开关、固定步骤和逆序回滚的可注入接线，`LinuxStepRunner` 另有固定的包清单、通信清单、防火墙、端口组、文件服务目录、开放端口文件和 DNS 文件存在性检查，fake runner 已覆盖失败回滚，尚未接入真实账号、挂载、配额和服务。创建两对分区，重启后两组均能工作，甲区无法读写乙区。安装中断可回滚，重试不覆盖已有用户和目录。
- [ ] **W1　微信桌面实收实发**　接入[窗口定位和消息识别](docs/WECHAT-LAYOUT.md)，以及已经整理好的[X11 命令适配边界](docs/WECHAT-X11-ADAPTER.md)，用测试账号各完成一次私聊、群内提及和附件收发。`Move`、`Click`、`Key` 和 `MousePosition` 现已具备注入式、参数校验和无 shell 的低层边界，但调用方仍需在实机接上目标窗口归属检查，不能把它们当作自动发消息或送达确认。窗口遮挡、联系人切换、断线重登后不串聊。以接收端实际收到为准，发送结果未知时保留待核记录。当前离线窗口、选聊和未知送达边界见[微信通信区审计](docs/WECHAT-BOUNDARY-AUDIT.md)，不能代替实机收发。
- [ ] **A1　真实助手会话**　把[会话队列](docs/ORCA.md)接到已配置的外部助手。Unix 受控 CLI 的进程组取消、输出边界和原版 `/停` 固定 ESC 中断已有离线测试，用两名联系人并发提交同名文件，检查各自工作目录、会话句柄、工具结果和答复。助手断线后接回原请求，未确认前不重复派单。真实 Orca 服务、持久会话和断线重连仍未验收。
- [ ] **S1　电脑安装与跨机配站**　在另一台测试电脑安装站端，从[登记流程](docs/ASSISTANT-REGISTER.md)完成首次配对、续期、重连和换机。`pcagent` 已能离线生成并校验原版一次性 `compute-gate --pair <pairId>` 和长期 `compute-gate` 的 `authorized_keys` 行及 OpenSSH ed25519 材料，`BuildPairingBundle` 可把公钥指纹、一次性行、gate 路由和 token 摘要绑定成待安装事务，`gate.PairFrameHandler` 还原了 hello/pair/reply 的帧顺序和一次性消费边界，但这还没有执行真实 SSH 登录、root 登记单元或跨机流。网关与 PC 代理能查到正确站号，撤权后旧机不能继续接单，新机完成一次打包。
- [ ] **E1　三区端到端验收**　复用[双区同名附件场景](docs/HOST-TWO-PENDING.md)，改用两条真实测试会话、实际助手和独立电脑。中途重启一侧，各自只领到一次正确 ZIP。核对文件摘要、任务编号、收件人和送达时间，保留脱敏记录。

## P1 故障恢复与完整运行环境

- [ ] **H2　主机维护和删除**　离线目录现支持旧导出核验、新目录原子替换、失败回退、权限修复和按清单卸载。`Executor` 的 fake runner 已覆盖固定步骤失败时的逆序回滚，真实平台仍未接入。删除过程会先把已核验镜像移入隔离目录，取消或删除失败时保留该目录，便于复核和重试。`ResumeRemove` 会再次核验隔离目录后继续删除。仍需在真实主机验证[升级、回退和拆除](docs/PROVISION.md)的依赖缺失、磁盘不足、服务重载失败、端口冲突、旧版迁移和 systemd 生命周期。重试可恢复，卸载只清理本项目创建的资源。
- [ ] **H3　网络与访问隔离**　核验[端口组切换](docs/PORTGROUP.md)、DNS、出口健康、代理配置和桌面访问。原始部署中的 `workspace-proxy`、`workspace-egress`、`ws-home-owner`、`ws-novnc-web`、`xfer-server`、`xrdp-front` 以及 `workspace_ctl`/`wxbridge` 明文树和 `workspace-compute-selftest` 已归档，并通过离线边界测试；Go 版 `cmd/workspace-proxy` 已覆盖回环监听、固定 IPv4 目标、10 秒连接超时、保活和双向半关闭。两区同时运行，切换或故障回退后仍保持既定访问边界，停用后清理旧规则。真实 systemd socket 激活、nft 重定向、SO_ORIGINAL_DST、DNS 上游、代理账号和旧规则清理仍需在一次性 Linux 主机验证。
- [ ] **H4　持续文件权限**　离线安装目录现支持 `-offline-host-repair`，会在文件字节和目录结构未变时恢复属主、模式与 POSIX ACL，拒绝新文件、链接和内容漂移。仍需在一次性测试主机验证[文件服务](docs/FILES.md)的真实只读挂载、授权更新、撤权、重启、移入文件、默认权限为 0600 的新文件、挂载失效和其他用户不可读边界。
- [ ] **W2　桌面长时间运行**　人工滚动后核查[读屏对齐](docs/WECHAT-ALIGNMENT.md)、[确认期限和提醒间隔](docs/WECHAT-CONFIRMATION-CLOCK.md)是否符合实际接收顺序。在不同缩放、字体和主题下验证[气泡识别](docs/BUBBLES.md)、滚动、通知、前后台切换、人工接管与进程锁。离线 `Watch` 已拒绝旧代际回调，`DesktopLease` 已覆盖 owner、PID、启动代际和旧退出通知，`AcquireDesktopProcessLock` 已覆盖 Unix/Windows 的 OS 句柄锁，`DesktopSupervisor` 已把三者组合为可调用的适配器边界，非空事件编号已拒绝控制字符、非法 UTF-8 和敏感标签。仍需在真实桌面验证锁句柄与 watcher 的接线、退出通知、崩溃恢复和长时间运行，重启后旧消息不再提交，漏识别或重名时允许人工复核。`Cycle`、`Watch` 和人工模式只有离线状态机证据，实机缺口见[微信通信区审计](docs/WECHAT-BOUNDARY-AUDIT.md)。
- [ ] **W3　附件与待发回执**　核对[收发保护](docs/FILEGUARD.md)、不完整下载、重名、复杂文档及压缩包的内容检查范围。覆盖分段回复、桌面发送失败和送达未知，恢复后不会向错误会话发送或重复发送。离线已覆盖保护、`pending`、`unsure`、一次性领取和未知状态保留，真实下载、客户端回执和复杂文档仍缺，详见[微信通信区审计](docs/WECHAT-BOUNDARY-AUDIT.md)。
- [ ] **S2　内置虚拟机与桌面**　[设置页的 18 条路径](docs/STATION-UI-PARITY.md)已有独立的[浏览器演示](docs/STATION-OWNER.md)，下一步核对各项是否实际改变虚拟机和磁盘状态。`station.VirshVMRunner` 现在提供显式注入的 Linux `virsh` 状态、启动、关机、强制停止和可取消轮询边界，`station.BuildQEMUCommand` 还把一次性无网络 QEMU 客机的固件、kernel、initramfs、串口回执和资源参数固定化，`WaitStopped` 遇到 paused/crashed guest 会立即失败，`station.Power` 提供可选 `SetVMLifecycle`、`EnsureContext`、`StopContext`、`ExpireIdleContext`、`SetRegionContext`、`ManualContext` 和 `SyncVMContext` 接线，`VMUI.HandleContext` 会把桌面开关机和连接变更的停机操作传给该接线，只接受固定虚拟机名称和参数，不会由默认面板调用。仍需实测镜像导入、校验、开关机、调内存、查看桌面、忙碌取消、重置和更新失败回退，详见[VM 生命周期接线](docs/VM-LIFECYCLE-RUNNER.md)。
- [ ] **S3　大文件与跨会话续传**　[本机 8 GiB 往返](docs/PC-TRANSFER.md)已验证上传、提交回执丢失、下载和最终校验时的进程中断。还需用独立主机验证跨机传输、断电、计算阶段中断、任务去重和交付确认。微信附件有[独立的会话限额](docs/STATION-CHUNKS.md)，整套验收应分开记录大文件与消息回执。
- [ ] **S6　算力站现场接线**　[五进程客机](docs/PC-AGENT-LAB.md)已实际跑过分离 UID、身份清单、`stream.pc`、锁与重连。仍需在独立安装的主机核对 systemd 生命周期、单次 SSH 配对、长期登记、跨机撤权、真实 DNS、出口授权和端口监听。客机用本地 Unix 套接字及合成身份，不能证明真实站点已配对。
- [ ] **E2　旧档与升级恢复**　旧目录缺少请求与答复的关联编号时，写入答复后、移除请求前中断仍可能重复收取。[只读复核](docs/ASSISTANT-REVIEW.md)已能标出八对合成中断记录，不会自动合并。仍需取得独立的收取与投递凭据，验证有凭据时的定向恢复、没有凭据时的人工处理和回退。参见[重启恢复](docs/WECHAT-PARITY.md)。用[普通目录和含历史备份](docs/HOST-FILES.md)分别检查停机积压、已发一部分、未取件和结果未知。验证旧档可读、混档被拒、回退保留原内容。当前送达不确定时先保留含历史备份。
- [ ] **O1　运行观测与安全运营**　补齐真实运行所需的日志汇聚、健康检查、告警、密钥轮换、备份恢复、升级窗口和长期运行指标。当前已有[审计边界说明](docs/OBSERVABILITY-AUDIT.md)，普通请求和文件传输事件统一经过固定值脱敏，并由网关分配连接内单调事件序列，单测证明路径和密钥不会进入 JSON 事件，但真实日志汇聚、告警、轮换、恢复和持续指标仍未验收。

## P2 原版差异与兼容性

- [ ] **M1　管理面板与主机状态**　[40 条管理路由](docs/ORIGINAL-MANAGEMENT-API-AUDIT.md)已作方法和路径核对。继续比对主机空间统计、空项、截断规则、长时间轮询和管理操作失败后的显示。用独立测试主机核验实际管理服务、桌面入口和客户端下载。五项本地预览的回执不能代替真机结果。
- [ ] **S4　命令和工具链**　按[命令清单](docs/COVERAGE.md#20-个一级命令)继续核对真实批量任务依赖、多站并发与项目授权。批量图片和多站选择已做[明文对照](docs/PC-SOURCE-PARITY.md)。`pc exec` 已支持固定的[客机环境查询](docs/VM-AGENT-ENVIRONMENT.md)。默认仍只管理离线记录。[客户端清单](docs/PC-TOOLCHAIN.md)有 13 项，留存的 amd64 客机清单有 10 项。显式安装器已验证归档路径、大小、摘要、压缩格式、替换、取消和 APT 部分失败重试。已用合成原格式记录核对属主事件合并。待核对真实下载、系统钩子、包数据库中断修复、冷启动恢复、[工具移除遗留事务](docs/VM-ARCHIVE-REMOVE.md)的断电自动恢复及共享磁盘故障。见[归档](docs/VM-TOOL-ARCHIVES.md)和 [APT](docs/VM-AGENT-APT.md)。
- [ ] **S4-proxy　工具链代理文件**　[Gradle 与 Maven](docs/VM-TOOL-PROXIES.md)已按独立 helper 和客机初始化路径复测。继续核对授权变化后的文件保留或清理、非样例配置的合并差异、真实 Java 工具及出口代理联用。保留离线客机固定目录和身份校验。
- [ ] **S5　固定任务结果**　按 [34 项任务](docs/COVERAGE.md#34-项固定任务)记录外部依赖与支持格式。`视频信息` 已在无 `MediaInfo.exe` 时补上受限 MP4/MOV/WebM/MKV 元数据探测，能处理含音频或其他非视频轨的正常文件，在仅有表格工具的配置中也保留该只读后备，`音频切分` 的 WAV 后备已扩展到经典或 `WAVE_FORMAT_EXTENSIBLE` PCM、8–192 kHz、16 位、单声道或双声道并保留源采样率，其他视频编码、转码、文档、媒体、OCR、语音识别与图片放大仍需扩大对照样本，列出准确差异和可接受误差。
- [ ] **S7　原版命令边界与主机控制入口**　[`pc port` 和 `pc vm connect`](docs/PC-ROUTING.md) 已对照多站选择、端口归属、部分成功和等待上限。还需核对真实流缺失和端口登记的跨机生命周期、授权撤回后的清理与外部访问效果。离线版先提示单独连接，保留两处站号报错修正。补齐 [原版 `pc` 入口表](docs/PC-CLI.md#与原版-pc-的入口边界) 的直接调用审计。`run`、受控无项目 `exec`、`wait`、`cancel`、`sync` 和 `vm connect` 已形成直接 CLI。`vm connect` 只接受安装命名空间内的 gate.sock，以固定 `/usr/local/bin/pc-agent --socket <path>`、净化环境和普通账号启动后台代理，并轮询 `status.stream_connected`，离线单测覆盖启动参数、状态条件、锁占用退出码和 70 秒超时。`pc-agent --identity-file` 只做可选的本地清单预检，不是 SSH 配对、远端身份挑战或跨机撤权。`gate.PairFrameHandler`、`BuildPairingBundle` 与 `pcagent` 的配对材料生成、`authorized_keys` 校验只证明帧格式、命令白名单、指纹、一次性消费、路由绑定和过期边界。主机侧 `Executor` 只允许固定步骤经过显式 `StepRunner`，默认不执行，fake runner 的回滚测试不等于真实 host runner。客户端会拒绝空编号、控制字符、未知状态、任务类型不一致和 VM 范围编号，但仍需在真实客机核对任务编号、终态、退出码、项目授权、断线恢复和大文件续传。项目 `exec` 仍保留助手授权入口，`script` 已有直接 CLI，但仍只允许受控任务协议。真实 `pc-agent` 部署身份、配对令牌、跨机流和撤权回收仍待实机。`pc-agent` 取消会关闭握手或活动流，离线单测已覆盖。受控 `pc exec` 会保留 `--` 后的字面参数。`workspace-ctl --offline` 已提供仅解析的计划回执，`workspace-ctl --observe` 已能对显式根目录做只读摘要，真实入口仍依赖 root、系统账号、挂载、配额和 systemd。实机完成后要补上命令帮助、错误码、授权失败、断线恢复和升级兼容记录。
- [ ] **E3　兼容性差异**　核对站端目录重开后[用量重算](docs/VM-FOLDER-RECOUNT.md)与持续运行时用量刷新的时机差异。复核[协议帧的 19 项类型边界](docs/COMPUTE-PROTO.md)和[配属巡检的 18 项额外拒绝](docs/PAIRING-LOOP.md)。每项保留复现输入及处理理由，避免为追求一致率移除保护。
- [ ] **E4　平台与分发**　在 Linux arm64 真机跑基础和完整联调，记录与 amd64 的差异。另检验 Windows 干净环境下的安装、升级与卸载，明确区分当前未签名的演示包和可安装版本。

## 48 个部分覆盖模块对应哪项待办

[原模块清单](docs/ZONE-COVERAGE.md#按原模块盘点)中，隔离区 31 个、微信通信区 17 个仍为部分覆盖。下表按主要待办归类，每个模块只列一次。站端和跨区验收单独跟踪，数量不与 48 相加。

| 区域 | 待办 | 参考模块 |
| --- | --- | --- |
| 隔离区 | H1 | `cli`、`errors`、`runner`、`config`、`state`、`lifecycle`、`provision`、`osinfo`、`identity` |
| 隔离区 | H2 | `destroy`、`hostpkgs`、`commpkgs`、`agents`、`setup`、`hostclean`、`residue` |
| 隔离区 | H3 | `setport`、`portgroup`、`hostproxy`、`openports`、`compat`、`dns`、`egress`、`mihomo`、`rdp`、`render` |
| 隔离区 | H4 | `files`、`homefile` |
| 隔离区 | A1 | `orcaoffer`、`orcaupdate` |
| 隔离区 | S1 | `compute` |
| 微信通信区 | W1 | `run`、`bridge`、`chat`、`ui`、`x11`、`probe` |
| 微信通信区 | W2 | `bubbles`、`ocr`、`diag`、`samples`、`yieldlock` |
| 微信通信区 | W3 | `fileguard`、`outfiles`、`filediag`、`filesamples` |
| 微信通信区 | A1 | `backend`、`orca_client` |
