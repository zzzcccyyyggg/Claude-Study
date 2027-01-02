# 项目总览与当前状态

[返回首页](../README.md) · [清晰版说明](RECONSTRUCTION-STATUS.md) · [功能现状](STATUS.md) · [待办清单](../TODO.md) · [验收方法](VALIDATION.md)

当前版本是 **v0.1.77-offline**。服务器明文由[独立归档](ORIGINAL-DEPLOYMENT-ARCHIVE.md)保留。算力站有开源文件对照、移植和按二进制行为复原的部分。三者的证据和限制见[版本记录](RELEASE-0.1.77.md)。

```text
微信通信区  ⇄  隔离区与助手队列  ⇄  算力站
```

这里的“可用”指本机或断网测试环境中的可复测实现。真实微信、真实外部助手、跨机器配对和整机服务生命周期仍需要专用测试环境验证。

## 先看这张版本边界表

| 结论 | 当前状态 |
| --- | --- |
| 可以复测的内容 | 本地三区任务流、回执、文件和项目传输、临时主机目录、离线管理副本、微信与助手源码对照、单站及三站常驻、VM 工具配置和 Windows 体验包 |
| 已接入直接 CLI | `pc run`、受控 `pc exec`、`pc wait`、`pc cancel` 只接受固定任务、固定本地检查和任务编号。`pc sync` 只读取本地项目目录并通过当前工作区套接字提交清单和文件。助手入口会继续叠加联系人、工作区、入件清单和站点授权 |
| 在助手上下文中追加的核对 | 带项目文件的 `pc exec` 需要本轮来源和站点授权。`pc script` 可从终端提交固定任务，助手入口还会核对联系人和入件 |
| 仍需上下文 | `pc vm connect` 的[真实跨机配对](VM-CONNECT-AUDIT.md)，以及真实系统账号、挂载、配额和服务安装。`workspace-ctl --offline` 只输出计划，`--offline-root` 操作[指定的隔离区副本](ISOLATION-PARITY.md) |
| 交付前必须实机证明 | 真实微信收发、真实外部助手、另一台电脑配对、真实 VM 桌面和 8 GiB 跨机往返。Unix 外部助手整组取消、桌面 OS 锁、Orca `/停` 和 `workspace-ctl --offline` 只证明了离线边界，仍不等于真实服务接入。完整清单见 [TODO.md](../TODO.md) |

## 一句话结论

三区的离线主流程已经整理成可运行、可测试、可打包的源码版本。现在缺的是实机依赖和系统级生命周期，不能把合成消息、回放助手或独立目录演练当成真实上线证明。所有未完成事项都集中在 [TODO.md](../TODO.md)，按主机、微信、助手、算力站和跨区验收分组。

## 组件地图

| 区域 | 主要组件 | 当前状态 | 入口 |
| --- | --- | --- | --- |
| 微信通信区 | `wxbridge`、消息路由、附件保护、桌面回放 | 离线合成消息、截图和存档已覆盖 | [WXBRIDGE](WXBRIDGE.md) |
| 隔离区 | `workspace`、`orca`、`gate`、文件传输、权限与恢复 | 分区、配属、排队、迁移、端口撤销回滚和结果领取已覆盖 | [三区说明](ZONES.md) |
| 算力站 | `compute-gate`、显式 `compute-gate-live`、`pc-agent`、`station`、`vm-agent` | 协议边界、配对、任务、分块传输和固定任务已覆盖。POSIX 接线脚本可复测临时三进程协议链路，`pc-agent` 连接前会核对套接字类型、0660 模式、单链接和目录属主，并可选校验本地部署身份清单的精确路由、pairId、指纹、摘要和过期时间。`pcagent` 还可以离线生成和校验一次性/长期 `authorized_keys` 材料，但不执行 SSH。VM 工具链 runner 只在显式注入的 guest root 中工作，下载校验后将 `tar.gz`、`zip` 或 `tar.xz` 安全解包到 staging 再原子替换。`station.VirshVMRunner` 只接已安装 guest 的固定 `virsh` 生命周期命令，`QEMUCommand.Run` 只运行调用方已准备好的 Station Lab guest，`BuildStationLabBundle` 只在内存中构造受限 initramfs 叠加，不创建真实镜像或桌面。视频信息后备接受带音频轨的 MP4/MOV/WebM/MKV，在仅有表格工具的配置中也可用，审计操作字段有白名单脱敏并带连接内单调序列。桌面租约可由真实平台适配器接入 OS 锁，X11 命令边界已独立成可注入适配器，真实微信退出回调和窗口控制仍待实机。`station.status` 回执边界、旧看守回调保护、卸载隔离目录续删和 `pc-agent` 流取消保护已有离线测试 | [站端架构](ARCHITECTURE.md) · [接线复测](FOUR-PROCESS-SMOKE.md) |
| 主机安装 | `internal/hostinstall`、`scripts/host_install.py` | 断网 Linux 独立目录安装、核验、升级回退、权限修复和安全卸载已覆盖。真实账号、挂载、配额和 systemd 仍按运行时审计待验收。卸载取消时会保留隔离目录，便于复核和重试，`ResumeRemove` 会在再次核验后继续删除 | [主机安装](HOST-INSTALL.md) · [运行时审计](HOST-LIFECYCLE-AUDIT.md) |
| Linux 用户端 | `cmd/pc` | 状态、选站、作业、固定任务生命周期、无项目受控 `exec`、项目同步、`ls/du/mv/rm` 文件夹管理、[多文件、递归和续传](PC-TRANSFER.md)、VM `open`、流连接与单文件 `put/get`、端口、工具链、任务清单和 VM 电源入口已覆盖。固定任务客户端会再次校验编号、类型和终态。项目 `exec`、`script` 保留助手授权入口，跨机断点续传、配对和客机环境仍待验收 | [PC CLI](PC-CLI.md) |
| Windows 体验包 | `cmd/station`、`cmd/compute-station` 与启动脚本 | 可离线解压运行的演示包，包含控制面 CLI，未签名 | [运行场景](SCENARIOS.md) · [电脑端控制 CLI](COMPUTE-STATION-CLI.md) |

## 已经能复现的主流程

1. 输入一条合成私聊或群聊消息。
2. 按联系人、群成员和附件规则归属到通信区。
3. 将请求排入指定工作区和助手会话。
4. 选择算力站，提交固定任务或文件打包任务。
5. 通过网关、站端和客机文件流完成校验、分块传输和结果生成。
6. 从原会话领取成果并记录确认、重试和去重状态。
7. 重启联调进程后恢复已保存的队列、文件和回执。

## 当前证据

| 项目 | 结果 |
| --- | --- |
| 完整离线联调 | 105 组、8,333 次交互、516 个外层会话通过 |
| 本轮新增 | [群提醒恢复](WECHAT-GROUP-NOTICE.md)、[群提及和送达](WECHAT-GROUP-DELIVERY.md)、[桌面状态](WORKSPACE-DESKTOP-STATUS.md)、[文件服务](WORKSPACE-FILE-SERVICE.md)、[开关机与内存](VM-POWER-OBSERVATIONS.md)、[任务耗时](VM-NATIVE-JOB-MESSAGES.md)和[表格日期统计](TABLE-CALENDAR.md) |
| 主机目录安装验收 | 断网 Linux 客机通过安装、核验、权限探测和安全卸载 |
| 源码与构建 | Go 单测、静态检查、Windows x64、Linux amd64 和 arm64 构建已通过 |
| 发布包 | `dist/Claude-Study-source.zip` 与 `dist/Claude-Study-Windows-x64.zip` 已生成 |
| 私有复验资料 | 见 `outputs/EnvBuilder-算力站研究/原版复原/验收/` 和 `审计/`，不纳入公开仓库 |
| 算力站常驻与重连 | [单站五进程](PC-AGENT-LAB.md)、[三站独立重连](PC-AGENT-KEEP.md)均在断网 Linux 客机验证 |
| 明文和程序对照 | [微信及助手](WECHAT-PARITY.md)、[pc 命令](PC-SOURCE-PARITY.md)、[Windows 控制面](COMPUTE-STATION-CLI.md)和 [VM 工具文件](VM-TOOL-PROXIES.md) |

## 明确的边界

- 测试中的微信事件、助手答复和桌面截图是合成输入，不能证明真实微信已经收发成功。
- 主机安装目前操作独立目录，不创建真实系统账号、systemd 服务、挂载或生产网络规则。权限修复只处理已核验且内容未变的目录。
- `pc toolchain` 默认使用回执模式。显式注入执行器后，已用合成文件核对[归档安装和替换](VM-TOOL-ARCHIVES.md)、[移除事务](VM-ARCHIVE-REMOVE.md)及 [APT 流程](VM-AGENT-APT.md)。真实软件仓库和系统包变更未验收。
- [工具链与续读](PC-TOOLCHAIN.md)独立核对 243 组客户端输入，覆盖按站记录进度、短输出、轮换、取消和重连。隔离区可[读取已保存的工作区状态](WORKSPACE-RECORD-STATUS.md)，通信区可[归档确定未送达的普通答复](ASSISTANT-REVIEW.md#待发正文连续失败)。
- `视频信息` 已有受限 MP4/MOV/WebM/MKV 后备探测，其他视频编码、转码和抽帧任务仍依赖固定工具。后备会跳过没有显示尺寸的音频或其他非视频轨，只要求首个有效视频轨的时长、尺寸和编码。主机只读扫描回执只保留目标根内的相对路径，原始命令输出不会进入报告。
- `音频切分` 的无工具 WAV 后备接受经典或 `WAVE_FORMAT_EXTENSIBLE` PCM 子格式，限制为 8–192 kHz、16 位、单声道或双声道，并按整数毫秒保留源采样率。其他音频编码仍依赖外部工具。
- 协议握手现在拒绝空角色、非法版本范围和异常对端帧。该保护已由单测覆盖，不能替代真实跨机链路验收。
- `scripts/four_process_smoke.py` 在 Windows 会跳过 POSIX 入口。Linux 客机另有 `pc_agent_qemu_smoke.py` 和 `pc_keep_qemu_smoke.py`。两个脚本直接运行独立进程，未接入 systemd、SSH 或真实电脑。
- Windows 包没有签名。Linux arm64 当前是交叉构建，尚未在 arm64 真机运行。
- 已用合成的 [8 GiB 文件](PC-TRANSFER.md)验证本机实盘往返、进程退出和整文件校验。跨机往返及断电恢复仍需验证。
- VM 适配器和桌面状态已经有协议与离线回放，尚未证明真实内置虚拟机镜像可以启动、更新和回滚。
- 网关审计事件只保留已知操作名，未知值统一记为 `unknown`。真实日志汇聚和告警仍需在 O1 中验收。
- 网关普通请求和文件传输事件统一经过[审计边界清洗](OBSERVABILITY-AUDIT.md)。这只证明离线事件脱敏，真实日志汇聚和告警仍需在 O1 中验收。微信看守的旧代际事件不会覆盖当前状态，站端状态回执也不会用异常活动任务替换上一份有效状态。

## 判断是否达到可交付

以 [TODO.md](../TODO.md) 的 P0 项为准。只有 H1、W1、A1、S1 和 E1 在专用测试环境全部通过，才可把当前版本从“离线复原版”提升为“实机联调版”。
