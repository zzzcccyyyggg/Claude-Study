# 复原版清晰说明

当前版本是 **v0.1.77-offline**。这份页面是进入仓库后的快速判断页，按“已经能复测、已有协议但需要上下文、尚未实机证明”三类说明现状。细项和验收条件仍以 [TODO.md](../TODO.md) 为准。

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

`status`、`站`、`用`、`jobs`、`run`、`script`、受控 `exec`、`wait`、`cancel`、`sync`、`ls`、`du`、`mv`、`rm`、`put`、`get`、`vm ensure`、`vm stop`、`vm connect`、`vm open`、`vm put/get`、`port`、`toolchain` 和 `tasks`。

这些命令使用当前工作区的 Unix 套接字，先做路径、大小、回执编号和回环地址校验。它们仍需要真实账号、套接字、站端进程和客机环境才能进行实机验收。

### 直接命令和助手授权命令

终端可提交固定任务、受控脚本和无项目检查，前台读取分段输出到终态。`sync` 使用项目清单和工作区套接字完成计划、去重、分块传输和提交。三区助手还会核对联系人、工作区、入件清单、站点选择和权限。

直接 `exec` 允许 `pwd`、`true`、`false`、0 到 30 秒的 `sleep`、受限字面量 `echo`，以及只读取客机设置的 `env` 和 `printenv`。项目文件核验仍需要助手回合的授权。终端禁止通用 Shell、项目参数和自定义环境注入。

### 仍需真实环境的直接入口

- `vm connect` 已接入受控 `pc-agent` 启动和 `stream_connected` 轮询，仍缺真实部署身份、配对令牌、跨机流和撤权回收，连接边界见 [VM 连接审计](VM-CONNECT-AUDIT.md)。
- `workspace-ctl --offline` 输出计划，`--offline-root` 管理显式指定的副本。原版服务运行仍依赖账号、挂载、配额和 systemd。

详见 [PC 命令边界](PC-CLI.md)、[明文输入对照](PC-SOURCE-PARITY.md)和 [S7 待办](../TODO.md#p2-原版差异与兼容性)。

## 本版验证范围

本轮集中核对[群提醒恢复](WECHAT-GROUP-NOTICE.md)、[群提及和送达](WECHAT-GROUP-DELIVERY.md)、[桌面状态](WORKSPACE-DESKTOP-STATUS.md)、[文件服务](WORKSPACE-FILE-SERVICE.md)、[开关机与内存](VM-POWER-OBSERVATIONS.md)、[任务耗时](VM-NATIVE-JOB-MESSAGES.md)和[表格日期统计](TABLE-CALENDAR.md)。下面列出各区的主要证据。

- [工作区副本](ISOLATION-PARITY.md)可独立刷新通信名单，也能调整组件、心跳、资源和站点备注。配置写入冲突会触发回滚验证。
- [微信与助手](WECHAT-PARITY.md)覆盖 124 组明文输入，可恢复已经确认的请求、核查已撤销的收件人，并保留旧快照的回放规则。
- [pc 直接命令](PC-SOURCE-PARITY.md)对照 337 组，其中 4 组为保留的 JSON 扩展。另有 [VM 命令 95 组](PC-VM-FILE.md)。已完成[跨客户端接续](PC-TRANSFER-LAB.md)、[8 GiB 实盘往返](PC-TRANSFER.md)和[项目同步](PC-SYNC.md)测试。
- [五进程单站](PC-AGENT-LAB.md)和[三站常驻](PC-AGENT-KEEP.md)覆盖普通用户、分站锁、独立重连和退出清理。
- [工具文件](VM-TOOL-PROXIES.md)对照原 ELF 与复原程序。另有[工具归档](VM-TOOL-ARCHIVES.md)、[APT](VM-AGENT-APT.md)和[代理请求解析](VM-PROXY-TARGET.md)的本地测试。真实出网授权和撤权仍需实测。

## 已有证据

- `python -I -B -X utf8 scripts/check.py --quick`
- `python -B -X utf8 scripts/three_zones.py --all --json`
- `go test ./...`
- `go vet ./...`
- [逐项复测与预期输出](VALIDATION-0.1.77.md)
- 断网 Linux 独立目录安装、核验、升级回退、权限修复和安全卸载报告

完整报告在仓库外的 `outputs/EnvBuilder-算力站研究/原版复原/验收/` 和 `审计/` 目录。Windows 体验包和源码包位于 `dist/`，Windows 包未签名，只用于离线测试。

## 下一步顺序

1. 先完成 H1，确认干净主机的账号、目录、服务和隔离边界。
2. 并行推进 W1、A1、S1，分别验证真实微信、真实助手和另一台电脑配站。
3. 在前三项稳定后执行 E1，保留脱敏的文件摘要、任务编号、收件人和送达时间。
4. 再处理 S2、S3、S4、S5、S6、S7 和 O1 的长期运行与兼容性项目。
