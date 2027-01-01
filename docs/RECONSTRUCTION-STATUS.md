# 复原版清晰说明

当前版本是 **v0.1.61-offline**。这份页面是进入仓库后的快速判断页，按“已经能复测、已有协议但需要上下文、尚未实机证明”三类说明现状。细项和验收条件仍以 [TODO.md](../TODO.md) 为准。

## 项目范围

```text
微信通信区  ⇄  隔离区与助手队列  ⇄  算力站
```

目标是把原项目中三部分的主要交互、权限边界、任务回执、文件流和恢复规则整理成可读源码。当前仓库是独立重写和离线复原版，原始部署明文树已归档，反汇结果、原版安装包、模型、凭据和真实服务仍不在仓库内。

## 当前状态矩阵

| 区域 | 已经可以复测 | 仍需要真实环境 |
| --- | --- | --- |
| 微信通信区 | 合成私聊、群聊、附件归属、分段、重试、领取、确认和回放 | 微信登录、窗口识别、实际收发、送达回执、桌面长时间运行和人工接管 |
| 隔离区与助手 | 工作区、权限、队列、迁移、文件历史、失败回滚、断网目录安装和安全卸载 | 系统账号、挂载、配额、systemd、网络隔离、真实外部助手和主机级删除。卸载取消保留隔离目录、续删前再核验的行为已有离线测试 |
| 算力站 | `compute-gate`、`station`、`pc-agent`、`vm-agent` 的协议、配对状态、固定任务、文件与项目传输、回执和权限拒绝。`pc-agent` 有离线套接字身份守卫，并可选校验本地部署身份清单和 SSH 配对材料，固定任务回执和 `station.status` 回执有客户端边界校验，微信看守会拒绝迟到旧代际回调。MP4/MOV/WebM/MKV 视频信息后备支持含音频轨文件，审计操作字段已固定白名单并带连接内单调序列。`pc vm connect` 已有固定 `pc-agent` 启动和 `stream_connected` 轮询边界，工具链归档支持 `tar.gz`、`zip` 和 `tar.xz` 的安全解包，固定 `virsh` runner 提供已安装 guest 的状态/启停边界，`QEMUCommand.Run` 提供已准备 Station Lab guest 的有界启动和回执核验，`BuildStationLabBundle` 提供受限 initramfs 叠加构造，电脑端控制 CLI 提供离线状态维护 | 另一台电脑安装、真实 SSH 配对、`pc-agent` 远端部署身份、VM 镜像/桌面和完整生命周期、工具链真实下载和跨机长时间运行。身份清单、配对材料库、Unix 外部助手进程组取消、微信桌面 `DesktopLease`、OS 单实例锁和 Orca `/停` 仅是离线适配边界。`pc vm connect` 的真实常驻流、配对和撤权仍待实机。`workspace-ctl --offline` 只输出管理计划，不执行系统动作 |
| 运营交付 | 合成三区联调、断网 Linux 目录验收、Windows x64 体验包、跨平台构建 | 真实微信和助手共同参与的端到端交付、8 GiB 跨机往返、日志告警、密钥轮换、备份恢复和长期运行 |

## `pc` 命令分层

### 可以直接从终端调用

`status`、`站`、`用`、`jobs`、`run`、受控 `exec`、`wait`、`cancel`、`sync`、`ls`、`du`、`mv`、`rm`、`put`、`get`、`vm ensure`、`vm stop`、`vm connect`、`vm open`、`vm put/get`、`port`、`toolchain` 和 `tasks`。

这些命令使用当前工作区的 Unix 套接字，先做路径、大小、回执编号和回环地址校验。它们仍需要真实账号、套接字、站端进程和客机环境才能进行实机验收。

### 直接命令和助手授权命令

`run`、受控 `exec`、`wait`、`cancel` 已接入直接 `pc` CLI。直接 CLI 只接受固定任务或无项目、无环境的本地检查，并使用当前工作区套接字。前台运行会读取分段输出到终态。`sync` 也已接入直接 `pc` CLI，使用本地项目清单和当前工作区套接字完成计划、去重、分块传输和提交。三区助手入口会在此基础上继续核对联系人、工作区、入件清单、站点选择和权限上下文。

直接 `exec` 只允许 `pwd`、`true`、`false`、0 到 30 秒的 `sleep` 和受限字面量 `echo`。项目文件核验和 `script` 仍需要助手回合的文件来源、联系人、工作区和站点授权。通用 Shell、项目参数和环境变量不会从直接 CLI 暴露。

### 仍需真实环境的直接入口

- `vm connect` 已接入受控 `pc-agent` 启动和 `stream_connected` 轮询，仍缺真实部署身份、配对令牌、跨机流和撤权回收，连接边界见 [VM 连接审计](VM-CONNECT-AUDIT.md)。
- `workspace-ctl --offline` 只解析命令并输出不执行的管理计划，方便检查入口边界。原版真实执行仍依赖 root、系统账号、挂载、配额和 systemd，由主机安装与站端管理入口承载。

详见 [`docs/PC-CLI.md`](PC-CLI.md) 的入口边界和 [TODO.md 的 S7](../TODO.md#s7-原版命令边界与主机控制入口)。

## 本版新增的可复测边界

- 接线脚本在 POSIX 环境会把 `compute-gate`、`station` 和 `vm-agent` 的子进程退出码、网关套接字删除和 relay 线程停止作为成功条件，并对 `pc-agent` 做部署路径拒绝探测。另有跨包 Go 集成测试在临时 Unix socket 上联跑 `gate.ServeLocal` 和 `stream.pc`，覆盖连接状态和取消清理。Windows 环境明确跳过脚本的 Unix socket 实跑。真实部署目录中的 `pc-agent` 身份、`SO_PEERCRED`、SSH 配对和跨机长连接仍属于 S6 实机验收。
- `internal/hostinstall` 现在提供显式绝对 `TargetRoot` 和 `BuildExecutionPlan`，`workspace-ctl` 暴露 `--plan-target` 与 `--target-root --plan`。计划会固定映射主机命令步骤，逐级拒绝符号链接与非法路径，执行器在首个步骤前检查取消，避免已取消请求调用 runner，但不会执行 root、systemd、账号、网络或挂载操作。
- `wxbridge` 增加可注入的 X11 命令适配器，固定 `xdotool`、`xwininfo`、`xclip` 白名单和 argv，并覆盖经过范围校验的鼠标、键盘和剪贴板动作。VM 工具链安装采用显式 guest-root、清单 pin、SHA-256、`tar.gz`/`zip`/`tar.xz` 安全解包和 staging 原子替换。`pc-agent --identity-file` 与 `pcagent` 配对材料库只做本地预检和格式校验，不执行 SSH 配对。`hostinstall.Executor` 和 `station.VirshVMRunner` 也只有显式注入路径才可能接触平台命令。它们都不会自动登录微信、联网安装或启动真实 VM。
- 这些内容已经写入 [TODO.md](../TODO.md) 的已完成离线基线，真实主机执行仍属于 H1/H2/H3/H4/S6。
`vmagent.StartProxyHTTP` 已提供默认关闭的 guest loopback listener 生命周期，固定
`127.0.0.1:3128`、HTTP 超时、请求头上限和优雅停止。它需要调用方注入 handler，
没有把未确认的授权、CONNECT 转发或撤权规则伪装成已完成。

## 已有证据

- `python -I -B -X utf8 scripts/check.py --quick`
- `python -B -X utf8 scripts/three_zones.py --all --json`
- `go test ./...`
- `go vet ./...`
- `python scripts/four_process_smoke.py`
- 断网 Linux 独立目录安装、核验、升级回退、权限修复和安全卸载报告

完整报告在仓库外的 `outputs/EnvBuilder-算力站研究/原版复原/验收/` 和 `审计/` 目录。Windows 体验包和源码包位于 `dist/`，Windows 包未签名，只用于离线测试。

## 下一步顺序

1. 先完成 H1，确认干净主机的账号、目录、服务和隔离边界。
2. 并行推进 W1、A1、S1，分别验证真实微信、真实助手和另一台电脑配站。
3. 在前三项稳定后执行 E1，保留脱敏的文件摘要、任务编号、收件人和送达时间。
4. 再处理 S2、S3、S4、S5、S6、S7 和 O1 的长期运行与兼容性项目。
