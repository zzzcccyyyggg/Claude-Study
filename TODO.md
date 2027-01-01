# 待办清单

[首页](README.md) · [状态快照](docs/STATUS-SNAPSHOT.md) · [清晰版说明](docs/RECONSTRUCTION-STATUS.md) · [项目总览](docs/PROJECT-STATUS.md) · [当前能做什么](docs/STATUS.md) · [分区逐项证据](docs/ZONE-COVERAGE.md#按原模块盘点) · [站端逐项证据](docs/COVERAGE.md)

当前基线为 **v0.1.61-offline**。本版已能用合成消息跑通三区，能在断网 Linux 客机生成、核验、升级、回退并安全卸载独立文件系统目录，也加入了 Linux `pc` 文件夹管理、8 GiB 上限内 `put/get` 文件传输、固定任务生命周期、项目同步、受控无项目 `exec`、虚拟机电源入口、无 MediaInfo 的 MP4/MOV/WebM/MKV 视频信息探测、较完整的 WAV 音频切分后备、协议握手边界校验、`pc-agent` 路径安全检查、运行时生命周期审计、微信桌面边界审计、可注入 X11 窗口、剪贴板、鼠标和键盘命令适配、审计操作白名单脱敏、`pc-agent` 套接字身份守卫、可选的本地部署身份清单预检、固定任务回执边界校验、站端状态回执边界校验、微信看守代际与事件编号校验，以及卸载取消时保留隔离目录、隔离目录复核续删、`pc-agent` 复用流取消保护、Unix 外部助手进程组取消、微信桌面进程租约边界、真实平台可调用的 OS 单实例锁、受控 Orca `/停` 中断、受控 `pc vm connect` 启动器、显式 `workspace-ctl --plan-target` 与 `--target-root --plan` 计划入口、显式根目录的 `workspace-ctl --observe` 只读主机摘要、主机执行器固定步骤和逆序回滚、Linux 固定主机只读清单检查、固定 `virsh` VM 生命周期边界、故障 VM 停止轮询快速失败、固定只读扫描结果的相对路径回执、连接内审计序列、pc 全局 JSON 与一次性站点选择组合、受控 exec 保留字面 --json 参数、带 guest 生命周期取消、调用方取消和固定取消回执的工具链安装、异步 VM 停止等待和 90 秒背景停止上限、带上下文的区域变更与 guest 控制、host-clean 只读扫描、配对记录原子消费、父目录符号链接拒绝、`BuildPairingBundle` 本地身份绑定、VM 空闲关机上下文和主机观察文件竞态保护，以及 guest-root 工具链安装的清单校验、`tar.gz`/`zip`/`tar.xz` 安全解包、staging 原子替换和失败回滚。视频后备会跳过没有显示尺寸的音频轨，只要求有效视频轨。项目 `exec` 仍保留在助手授权入口，直接 `pc script` 已恢复受控脚本批次。`pc` 工具链输出读取有界为 32 MiB。固定任务的表格、图片、脚本、视频和离线查询输入读取现在在每个 64 KiB 边界检查取消，QEMU 命令构造器、`QEMUCommand.Run` 和 `BuildStationLabBundle` 固定了无网络客机参数、受限 initramfs 叠加、超时和回执校验，但仍没有创建真实镜像或接入真实 VM 管理。Windows 体验包还包含离线 `compute-station.exe` 控制面。`pc vm connect` 只启动固定 `pc-agent`，不建立第二条直连流，身份清单和 SSH 配对材料库也不实现真实 SSH 配对、跨机流或撤权。所有 `workspace-ctl` 计划和观察入口都不执行 root、systemd、账号、网络或挂载操作。公开代码、运行方式和已知边界集中在[项目总览](docs/PROJECT-STATUS.md)。

下面的清单只记录尚未完成或尚未实机证明的事项。离线单测、合成联调和断网客机验收已经通过的内容不再重复列为待办。实机检查只用专用测试账号、测试数据和可重置设备。

## 本轮整理后的未完成总表

下表是进入详细条目前的快速索引。`离线接线` 表示源码已有可注入边界和拒绝测试，仍然没有连接真实系统。只有 `实机缺口` 项能在专用测试环境完成后，才可以把对应事项勾选。

| 编号 | 事项 | 当前状态 | 还缺的证据 |
| --- | --- | --- | --- |
| H1/H2/H3/H4 | 主机安装、维护、网络和文件权限 | 离线计划、目录安装、fake 回滚以及原始 `workspace-proxy`/`workspace-egress` 明文复原已覆盖 | 真实账号、挂载、配额、systemd、网络和文件服务 |
| W1/W2/W3 | 微信登录、桌面看守、收发和附件回执 | 合成事件、状态机、X11 参数边界和租约已覆盖 | 真实客户端、窗口识别、送达回执和长时间运行 |
| A1 | 外部助手 | 本地受控 CLI、取消和队列边界已覆盖 | 真实助手会话、工具执行、重连和并发 |
| S1/S6/S7 | 电脑安装、SSH 配对、算力站现场和命令入口 | 协议、身份预检、配对材料和显式接线已覆盖 | 真实 SSH、root 登记、非 root 常驻、撤权和跨机流 |
| S2/S4/S5 | VM、工具链和固定任务 | 协议回执、固定 `virsh`/工具链边界和离线任务已覆盖 | 真实镜像、桌面、下载、任务依赖和失败回退 |
| S3/E1/E2/E3/E4 | 跨区交付、续传、兼容性和平台 | 合成三区及边界拒绝已覆盖 | 真实 8 GiB 往返、断电恢复、arm64 真机和 Windows 安装生命周期 |
| O1 | 运行观测与安全运营 | 审计字段脱敏和基础失败边界已覆盖 | 日志汇聚、告警、轮换、备份恢复和长期指标 |
| M1 | 原版管理面板 HTTP 入口 | 参数解析、命令计划、合成面板和 5 类只读预览入口已覆盖 | 仍未接入真实管理 HTTP 监听器、隧道转发、真实服务器地址或安装脚本下载，见[管理面板 API 审计](docs/ORIGINAL-MANAGEMENT-API-AUDIT.md) |

详细验收条件仍按下面的 P0、P1、P2 顺序维护。发现新的缺口时，先归入这张表，再补到对应编号，避免未完成事项散落在各文档中。

## 代理生命周期补充

`vmagent.StartProxyHTTP` 已恢复固定 loopback listener、HTTP 超时、请求头上限和
优雅停止生命周期。它要求调用方显式提供 handler，未接入真实授权、撤权或默认
guest 流程。IDA 还确认原版目标解析区分 CONNECT 与普通 `http` URL，普通 URL
拒绝用户信息、查询串和片段。`ProxyStream` 与 `proxyClient` 仍保持注入式边界，
`ParseHTTPProxyTarget` 已把这段无副作用的目标规范化复原为可测试函数，目标授权、
CONNECT 劫持和撤权关闭顺序继续留在实机缺口中。`proxyListener.Accept` 也已恢复
槽令牌消费、连接包装、idle 回收和关闭后归还，槽容量及撤权取消来源仍需实机记录。

## 已完成的离线基线

- [x] 三区合成联调，包含消息归属、工作区排队、助手回执、算力站任务、文件取回、确认、重试和恢复。
- [x] `compute-gate`、`pc-agent`、`station`、`vm-agent` 的控制协议、权限边界、分块传输和固定任务离线实现。
- [x] Linux 独立目录的安装、账号文件规划、属主与 ACL 核验、漂移拒绝和安全卸载。
- [x] Linux `pc` 的状态、选站、作业、端口、工具链请求、固定任务清单和分段回执校验，工具链终态还会核对任务编号。
- [x] Linux `pc` 的虚拟机 `ensure`、`stop`、`open`、`put/get` 控制入口，支持文本和 JSON 回执及单文件路径校验。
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

## 当前未完成事项按区域汇总

这张表用于快速判断“还差什么”。详细验收条件仍以 P0、P1、P2 小节为准，表中的编号可以直接跳转。

| 区域 | 已经整理好的部分 | 尚未完成的部分 |
| --- | --- | --- |
| 微信通信区 | 合成私聊、群聊、附件归属、分段、重试、领取和回放 | 真实微信登录与窗口识别、实际收发和送达回执、桌面长时间运行、异常切换后的人工接管，见 W1、W2、W3 |
| 隔离区与助手 | 工作区、权限、队列、迁移、文件历史、断网目录安装、升级回退和安全卸载 | 真实系统账号、挂载、配额、systemd、网络隔离、真实外部助手和主机级删除，见 H1、H2、H3、H4、A1 |
| 算力站 | `compute-gate`、`station`、`vm-agent`、`pc-agent` 协议、配对状态、固定任务、分块传输和临时接线脚本 | 真实电脑安装、跨机配对、`pc-agent` 部署身份、真实 VM 启停与桌面、工具链安装、Windows 生命周期，以及原版命令的直接入口边界，见 S1、S2、S4、S5、S6、S7、E4 |
| 跨区交付 | 合成环境里的选站、打包、传输、回执、恢复和去重 | 真实微信、真实助手、另一台电脑和真实 8 GiB 文件共同参与的一次端到端验收，见 E1、S3、E2 |
| 运营与安全 | 输入校验、权限边界、审计残留、失败回滚和脱敏测试 | 日志与告警、密钥轮换、备份恢复、升级窗口和长期运行指标，见 O1 |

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
- [ ] **W2　桌面长时间运行**　在不同缩放、字体和主题下验证[气泡识别](docs/BUBBLES.md)、滚动、通知、前后台切换、人工接管与进程锁。离线 `Watch` 已拒绝旧代际回调，`DesktopLease` 已覆盖 owner、PID、启动代际和旧退出通知，`AcquireDesktopProcessLock` 已覆盖 Unix/Windows 的 OS 句柄锁，`DesktopSupervisor` 已把三者组合为可调用的适配器边界，非空事件编号已拒绝控制字符、非法 UTF-8 和敏感标签。仍需在真实桌面验证锁句柄与 watcher 的接线、退出通知、崩溃恢复和长时间运行，重启后旧消息不再提交，漏识别或重名时允许人工复核。`Cycle`、`Watch` 和人工模式只有离线状态机证据，实机缺口见[微信通信区审计](docs/WECHAT-BOUNDARY-AUDIT.md)。
- [ ] **W3　附件与待发回执**　核对[收发保护](docs/FILEGUARD.md)、不完整下载、重名、复杂文档及压缩包的内容检查范围。覆盖分段回复、桌面发送失败和送达未知，恢复后不会向错误会话发送或重复发送。离线已覆盖保护、`pending`、`unsure`、一次性领取和未知状态保留，真实下载、客户端回执和复杂文档仍缺，详见[微信通信区审计](docs/WECHAT-BOUNDARY-AUDIT.md)。
- [ ] **S2　内置虚拟机与桌面**　将[设置页的 18 条路径](docs/COVERAGE.md#18-条设置页路径)逐一标记为实测、回放或缺失。`station.VirshVMRunner` 现在提供显式注入的 Linux `virsh` 状态、启动、关机、强制停止和可取消轮询边界，`station.BuildQEMUCommand` 还把一次性无网络 QEMU 客机的固件、kernel、initramfs、串口回执和资源参数固定化，`WaitStopped` 遇到 paused/crashed guest 会立即失败，`station.Power` 提供可选 `SetVMLifecycle`、`EnsureContext`、`StopContext`、`ExpireIdleContext`、`SetRegionContext`、`ManualContext` 和 `SyncVMContext` 接线，`VMUI.HandleContext` 会把桌面开关机和连接变更的停机操作传给该接线，只接受固定虚拟机名称和参数，不会由默认面板调用。仍需实测镜像导入、校验、开关机、调内存、查看桌面、忙碌取消、重置和更新失败回退，详见[VM 生命周期接线](docs/VM-LIFECYCLE-RUNNER.md)。
- [ ] **S3　大文件与跨会话续传**　执行一次实际 8 GiB 文件往返，分别在上传、计算、取件和确认时中断进程或断电。恢复[分块记录](docs/STATION-CHUNKS.md)后校验字节和摘要，确认不会重复计算或交付。
- [ ] **S6　算力站现场接线**　[`scripts/pc_agent_qemu_smoke.py`](scripts/pc_agent_qemu_smoke.py) 已在留存 QEMU 无网客机中通过非 root、PID 锁、握手、错误路径和取消清理复测，见 [`docs/PC-AGENT-LAB.md`](docs/PC-AGENT-LAB.md)。[`scripts/four_process_smoke.py`](scripts/four_process_smoke.py) 已整理出 `compute-gate`、`station` 和 `vm-agent` 的临时 POSIX 接线，当前 Windows 环境只会跳过。当前脚本对 `pc-agent` 只做临时路径拒绝探测，还没有在真实部署目录、非 root UID 和身份清单下完成跨包 `stream.pc` 长连接实跑。当前离线代码已核对套接字类型、0660 模式、单链接、目录同属主属组和 `station.status` 回执边界。`gate.PairFrameHandler` 可在注入回调后核对 hello/pair/reply、指纹和一次性消费，`BuildPairingBundle` 可生成待安装的内存事务，`pc-agent --identity-file` 现在可选地核对本地清单的精确 gate 路由、pairId、公钥指纹、token 摘要和过期时间，`pcagent` 配对材料库还会校验一次性/长期 `authorized_keys` 行的命令、槽位、指纹和过期时间，默认不联网且不绕过 Unix socket。它们只是本地预检和格式边界，不能代替原版 SSH 一次性 key、root 登记单元或跨机撤权。仍需在一次性 Linux 主机实跑，并用真实安装目录启动 `pc-agent`，核对非 root 约束、PID 锁、重连、进程退出清理、跨包长连接和实际配对材料。原版出站链已补入独立的 `policy` 解析、5 秒 TCP 拨号、双向 `mux.Relay` 和 10 分钟空闲边界，但仍未接入默认离线流程，也未完成真实网关授权、DNS 策略、VM 端口监听和撤权实机验证。IDA 复核已确认原版 guest 代理监听 `127.0.0.1:3128`，但仍未确认目标授权、错误码、撤权时序和活动连接关闭策略。`vmagent.ProxyStream` 已提供显式注入拨号器的单流适配器并覆盖策略拒绝、拨号失败、确认和双向 relay，但仍未接入原版 `StartProxy`/`proxyListener` 生命周期。 `vmagent.proxyClient` 已补齐注入套接字的活动时间、幂等关闭、槽位释放和显式 idle 回收测试，但没有接入真实 listener。
- [ ] **E2　旧档与升级恢复**　用[普通目录和含历史备份](docs/HOST-FILES.md)分别检查停机积压、已发一部分、未取件和结果未知。验证旧档可读、混档被拒、回退保留原内容。当前送达不确定时先保留含历史备份。
- [ ] **O1　运行观测与安全运营**　补齐真实运行所需的日志汇聚、健康检查、告警、密钥轮换、备份恢复、升级窗口和长期运行指标。当前已有[审计边界说明](docs/OBSERVABILITY-AUDIT.md)，普通请求和文件传输事件统一经过固定值脱敏，并由网关分配连接内单调事件序列，单测证明路径和密钥不会进入 JSON 事件，但真实日志汇聚、告警、轮换、恢复和持续指标仍未验收。

## P2 原版差异与兼容性

- [ ] **S4　命令和工具链**　Linux 用户端 [`pc`](docs/PC-CLI.md) 已补上 `status`、站点选择、作业、固定任务 `run/wait/cancel`、受控无项目 `exec`、项目同步、文件夹管理、`put/get` 文件传输、虚拟机 `open`、单文件 `put/get`、端口、工具链、固定任务清单和虚拟机电源入口，并有协议单测。共享目录与项目传输已覆盖 8 GiB 上限内的小文件内联和大文件 `xfer.pc` 分块传输，项目同步还覆盖 2 GiB 单文件上限、私有目录过滤、冲突备份和提交回执，直接 `pc` 输出读取已按 256 KiB 分块并将有界窗口从 10 MiB 修正为 32 MiB，`--json` 可与一次性站点选择组合，受控 `pc exec -- 命令参数` 中的字面 `--json` 会保留，仍需在真实客机核对断点续传、磁盘故障、VM 运行状态、桌面连接和长时间运行边界。按 [20 个一级命令](docs/COVERAGE.md#20-个一级命令)逐项补充实测边界，项目 `exec` 仍只在助手回合按文件来源、联系人和站点授权执行固定校验操作，直接 `pc script` 只提交受控脚本任务并核对回执。`vmagent` 默认保持离线回执模式，新增了显式注入的 `ToolchainRunner` 和 Linux 固定 argv 安装器，下载会核对嵌入清单 SHA-256，归档先解包到 staging 再原子替换旧安装，只接受固定根目录下的普通文件，apt 不经过 shell，runner 还要求绝对且非世界可写的私有 guest root；工具链安装现在沿 guest 生命周期传递取消上下文，关闭或取消不会继续持有 guest 锁或写入新的成功回执，runner 返回取消错误时也统一为固定取消回执；`tar.gz`、`zip` 和 `tar.xz` 均有路径、类型和展开大小防护，`tar.xz` 使用固定 `/usr/bin/xz -dc -- <archive>` 流式解压。当前入口未默认启用安装器，真实客机下载、长时间运行和桌面接线仍待验证。对每项记录支持范围、拒绝条件和退出码。
- [ ] **S4-proxy　工具链代理文件**　已从原 `vm-agent` 字符串和函数名恢复 guest 内 `127.0.0.1:3128` 的环境、APT、Gradle、Maven 和 Java 配置生成器，写入边界使用显式 `os.Root` 和原子替换，Gradle 代理键合并已保留非代理属性和 Java properties 续行，Maven 已按 XML 结构替换或插入 `wscompute-http` 与 `wscompute-https` 两个代理条目。IDA 已确认 `configureToolFiles` 使用 `.m2/settings.xml` 与 `.gradle/gradle.properties`，`ToolProxyFiles.HomeFileSet` 已覆盖这两个相对路径，`BuildRecoveredEnvironment` 已恢复 `Agent.environ` 的固定 live 变量、`LANGUAGE` 回退，以及 `/opt/tools/*/bin` 排序后追加 `/usr/local/bin:/usr/bin:/bin` 的 PATH 规则，`EnvironmentWithAPTConfig` 接受 guest setup 提供的动态绝对配置路径，默认仍不调用。仍需在专用 guest 记录原版临时目录的生成规则、原版已有内容的精确合并顺序，以及撤权后配置是否删除或只停用。详见[VM 代理审计](docs/VM-AGENT-PROXY-AUDIT.md)。
- [ ] **S5　固定任务结果**　按 [34 项任务](docs/COVERAGE.md#34-项固定任务)记录外部依赖与支持格式。`视频信息` 已在无 `MediaInfo.exe` 时补上受限 MP4/MOV/WebM/MKV 元数据探测，能处理含音频或其他非视频轨的正常文件，在仅有表格工具的配置中也保留该只读后备，`音频切分` 的 WAV 后备已扩展到经典或 `WAVE_FORMAT_EXTENSIBLE` PCM、8–192 kHz、16 位、单声道或双声道并保留源采样率，其他视频编码、转码、文档、媒体、OCR、语音识别与图片放大仍需扩大对照样本，列出准确差异和可接受误差。
- [ ] **S7　原版命令边界与主机控制入口**　补齐 [原版 `pc` 入口表](docs/PC-CLI.md#与原版-pc-的入口边界) 的直接调用审计。`run`、受控无项目 `exec`、`wait`、`cancel`、`sync` 和 `vm connect` 已形成直接 CLI。`vm connect` 只接受安装命名空间内的 gate.sock，以固定 `/usr/local/bin/pc-agent --socket <path>`、净化环境和普通账号启动后台代理，并轮询 `status.stream_connected`，离线单测覆盖启动参数、状态条件、锁占用退出码和 70 秒超时。`pc-agent --identity-file` 只做可选的本地清单预检，不是 SSH 配对、远端身份挑战或跨机撤权。`gate.PairFrameHandler`、`BuildPairingBundle` 与 `pcagent` 的配对材料生成、`authorized_keys` 校验只证明帧格式、命令白名单、指纹、一次性消费、路由绑定和过期边界。主机侧 `Executor` 只允许固定步骤经过显式 `StepRunner`，默认不执行，fake runner 的回滚测试不等于真实 host runner。客户端会拒绝空编号、控制字符、未知状态、任务类型不一致和 VM 范围编号，但仍需在真实客机核对任务编号、终态、退出码、项目授权、断线恢复和大文件续传。项目 `exec` 仍保留助手授权入口，`script` 已有直接 CLI，但仍只允许受控任务协议。真实 `pc-agent` 部署身份、配对令牌、跨机流和撤权回收仍待实机。`pc-agent` 取消会关闭握手或活动流，离线单测已覆盖。受控 `pc exec` 会保留 `--` 后的字面参数。`workspace-ctl --offline` 已提供仅解析的计划回执，`workspace-ctl --observe` 已能对显式根目录做只读摘要，真实入口仍依赖 root、系统账号、挂载、配额和 systemd。实机完成后要补上命令帮助、错误码、授权失败、断线恢复和升级兼容记录。
- [ ] **E3　兼容性差异**　复核[协议帧的 19 项类型边界](docs/COMPUTE-PROTO.md)和[配属巡检的 18 项额外拒绝](docs/PAIRING-LOOP.md)。每项保留复现输入及处理理由，避免为追求一致率移除保护。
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
