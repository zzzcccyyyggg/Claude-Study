# VM 连接审计

[返回项目总览](PROJECT-STATUS.md) · [电脑端命令](PC-CLI.md) · [四进程接线复测](FOUR-PROCESS-SMOKE.md) · [待办清单](../TODO.md)

## 结论

当前项目没有独立的 `pc vm connect` 控制帧。虚拟机工作流由 Linux `pc-agent` 常驻进程自动维护。它发现本机工作区的 `gate.sock`，通过 `stream.pc` 建立网关到算力站的复用流，再由 `station` 和 `vm-agent` 转发 VM 文件、端口和桌面控制请求。

`pc vm connect` 现在只作为受控启动器使用。它先检查固定的 gate.sock 路由，再以 `/usr/local/bin/pc-agent --socket <path>` 启动后台代理，使用普通账号、`HOME`、固定 `PATH=/usr/bin:/bin` 和可选的绝对 `XDG_CACHE_HOME`，不继承其他环境或标准输入输出。随后它轮询 `status.stream_connected`，最多等待约 70 秒。Unix 对端凭据、目录权限、PID 锁、配对策略和撤权生命周期仍由 `pc-agent` 的 `stream.pc` 常驻流负责，CLI 不建立第二条直连流。真实配对和跨机链路仍列为待办。

## 现有连接路径

1. `cmd/pc-agent/main_linux.go` 要求普通 Linux 账号运行，拒绝 root。常驻模式使用 `--keep`，按站号为每个网关维护独立 PID 锁和重试循环。
2. `pcagent/keeper.go` 逐站发现 `gate.sock`、`gate-2.sock`、`gate-3.sock`。连接前先获得该站 PID 锁，连接结束释放锁。缺少套接字会结束当前发现周期，暂时拒绝会进入较长退避，普通断线按 10 秒、20 秒、40 秒逐步退避，最长 120 秒。
3. `pcagent/status_linux.go` 只接受 `/run/compute/gate.sock` 或 `/run/workspace-compute/wsNN/gate(-2|-3).sock`。它拒绝路径穿越、符号链接祖先、非套接字、错误目录权限、root 属主、当前账号属主和不属于当前账号的目录组。套接字还必须是单链接、`0660`，并且 UID/GID 与运行目录一致。
4. `GateUID` 返回网关目录的预期对端 UID。拨号后通过 Linux `SO_PEERCRED` 核对实际 Unix 对端 UID。目录和套接字身份检查通过后，仍会拒绝对端进程替换或冒用。
5. `pcagent/stream.go` 发送 `stream.pc`，收到网关确认后进入复用帧循环。空闲模式会在 30 分钟后结束，`--keep` 模式持续保留连接。断线、拒绝和取消都会关闭当前流并清理挂起请求。
6. `cmd/station/native.go` 接收站端连接，维护 VM 状态和能力。`vm-agent` 负责 `vm.files.*`、`exec.*`、项目同步和 `vm.desktop.open`。`vm.desktop.open` 是桌面内回环网址控制请求，不是另一种连接命令。

## 可选的本地部署身份预检

`pc-agent --identity-file /绝对路径/pc-agent.identity.json` 可在拨号前读取一份本地清单。清单只包含版本、精确的 gate 路由、原版 `pairId`、公钥指纹、配对 token 的 SHA-256 摘要和可选过期时间。加载器拒绝符号链接、非普通文件、超长文件、Linux 上非 `0600` 文件、未知或重复 JSON 键、路由不匹配和已过期清单。token 只在调用方内存中用常量时间比较，清单和错误信息都不含明文 token。

这个开关是本地安装边界，默认关闭，不会建立额外网络连接，也不会绕过 Unix socket 的属主、权限、`SO_PEERCRED` 或 `stream.pc` 握手。原版证据显示真正的配对仍依赖一次性 SSH ed25519 key、`authorized_keys` 的 `compute-gate --pair` 强制命令和 root 侧登记单元。当前清单没有实现 SSH 私钥挑战、远端公钥登记、跨机撤权或换机，因此通过预检不代表真实电脑已经配对，也不代表跨机流已建立。Windows 只做文件类型和大小检查，ACL 仍需安装器和实机验收。

## 已恢复的 SSH 配对材料边界

`pcagent.GeneratePairingMaterial`、`PairAuthorizedKeyLine` 和 `StationAuthorizedKeyLine` 只在本地生成或校验配对材料。它们复现了原始部署的关键格式。一次性行使用 `restrict,command="/usr/local/sbin/compute-gate --pair <pairId>",expiry-time="YYYYMMDDHHMMSS"`、`ssh-ed25519` 公钥和 `compute-pair-<pairId>` 注释。登记成功后，长期行使用 `restrict,command="/usr/local/sbin/compute-gate"` 和 `compute-station`、`compute-station-2` 或 `compute-station-3` 注释。`ParseComputeAuthorizedKey`、`ValidatePairAuthorizedKeyLine` 和 `ValidateStationAuthorizedKeyLine` 拒绝命令注入、错误角色、错误槽位、格式异常和过期材料。

## pair 帧的离线边界

`gate.NewPairFrameHandler` 是一个明确的、可注入的 pair 帧处理边界。它对应原始自检里的顺序：算力站先发送 `hello`，网关返回 `role=gate` 的 `hello`，随后接收 `pair` 帧并返回 `reply.fingerprint`。处理器会拒绝错误角色或版本、重复字段、未知字段、重复配对、过期记录、错误公钥和零编号。`gate.MemoryPairStore` 仅用于进程内测试，消费在锁内一次完成；生产调用方可以注入自己的原子登记回调。

这个边界默认不联网，不调用 ssh/sshd，不写系统 `authorized_keys`，也不创建 root 登记单元。它只证明收到的公钥与注入记录的指纹相同并完成一次性消费。原始部署中由 sshd 强制命令、`workspace-compute-register@.path` 和 root 侧文件删除组成的真实登记仍未实现，pair 帧成功不能被当作 SSH 登录或跨机配对成功。

`GeneratePairingMaterial` 产生 OpenSSH `OPENSSH PRIVATE KEY` ed25519 私钥、标准公钥行和 `SHA256:` 指纹。该实现不会写文件、调用 `ssh-keygen`、改动 `authorized_keys` 或启动 sshd。真实流程仍需把 `pair-file` 的私钥只交给目标电脑，由网关提交 `pair` 首帧，root 侧登记单元核对请求、替换长期钥匙并删除一次性记录。仓库中的材料库提供格式和拒绝条件证据，不能替代这条跨机器事务链。

`pcagent.BuildDeploymentIdentity` 和 `BuildPairingBundle` 现在把生成的公钥指纹、一次性 `authorized_keys` 行、精确 `gate.sock` 路由和调用方提供的 token 摘要绑定在一个本地 bundle 中。bundle 只返回内存材料，`MarshalIdentity` 只写摘要和公开元数据，不会把 token 或私钥放进身份清单。它适合接入显式安装事务或测试 fake，仍不写系统文件、不启动 sshd、不执行 SSH，也不证明远端已经拥有该身份。

## `vm connect` 的边界

- 当前协议类型表没有 `vm.connect`。网关的长连接入口是 `stream.pc`，由 `pc-agent` 进程独占首帧和生命周期。
- `cmd/pc` 只启动固定路径的 `pc-agent`，不能代替它持有普通账号、部署目录、PID 锁和 peer UID 校验。非 Linux 环境没有 Unix 部署路径，真实启动会失败。
- 离线单测只注入启动和状态观察函数，不启动真实进程。现有回放没有真实配对令牌、另一台电脑的站端身份或跨机传输端点，不能证明实机连接成功。
- `cmd/station/zones_vm_guest.go` 对 VM 请求已经按权限、VM 状态、能力和回执编号做边界检查。绕过 `pc-agent` 增加直连入口会破坏撤权、断线清理和复用流的所有权。

## Linux 实机复测步骤

以下步骤只适用于一次性测试主机。账号名、站号和二进制路径应以安装器实际生成的值为准。`pc-agent` 必须由工作区普通账号运行。

```sh
# 1. 确认当前账号不是 root，网关目录和套接字来自安装器
id
stat -c '%U %G %a %F' /run/workspace-compute/ws01 /run/workspace-compute/ws01/gate.sock

# 2. 在普通工作区账号下启动常驻连接
/usr/local/bin/pc-agent --keep \
  --socket /run/workspace-compute/ws01/gate.sock

# 3. 另一个终端观察网关状态和流状态
PC_SOCKET=/run/workspace-compute/ws01/gate.sock \
  /usr/local/bin/pc --json status

# 4. 终止 pc-agent 后确认网关清除 stream-connected，重新启动后恢复一次连接
kill -TERM "$(cat ~/.cache/pc/pc-agent.pid)"
```

验收时需要保留套接字属主、属组、模式、进程 UID、PID 文件 inode、状态中的 `stream_connected`、重连时间和撤权后的最终状态。旧 PID 文件、符号链接目录、root 运行、错误属组和错误对端 UID 都应失败。测试结束后确认没有残留 `pc-agent`、网关流和临时 PID 锁。

仓库内的 [`scripts/four_process_smoke.py`](../scripts/four_process_smoke.py) 可在 POSIX 主机验证 `compute-gate`、`station` 和 `vm-agent` 的临时接线。它不会伪造 `/run` 身份，也不会绕过 `pc-agent` 的部署检查。Windows 环境会明确跳过 Unix socketpair 部分。

## 关联待办

- **S1**　另一台电脑安装、首次配对、续期、换机和撤权。
- **S2**　真实 VM 启停、桌面、镜像导入、重置和更新回退。
- **S6**　Linux 主机启动真实 `pc-agent`，核对非 root 身份、PID 锁、重连和退出清理。
- **S7**　补充原版命令边界和实机错误码记录，确认 `vm connect` 的真实入口是否由 `pc-agent` 常驻模式承担。
- **E1/E4**　真实三区端到端交付和 Linux arm64 真机差异。
