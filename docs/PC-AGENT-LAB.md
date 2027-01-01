# 在无网 Linux 客机中复测 pc-agent 和 compute-gate

[返回验证记录](VALIDATION.md) · [四进程接线](FOUR-PROCESS-SMOKE.md) · [VM 连接审计](VM-CONNECT-AUDIT.md)

[复测脚本](../scripts/pc_agent_qemu_smoke.py) 离线编译仓库中的五个 Linux amd64 程序，用留存的 kernel 和基础 initramfs 构造一次性客机。整个测试只使用 Unix 套接字和匿名管道。QEMU 启用 TCG、`-nodefaults`、`-display none`、`-monitor none` 和 `-nic none`，不挂载宿主目录或磁盘。客机检查 `/sys/class/net` 中只有 `lo`。测试结束后宿主临时目录会被删除，基础镜像保持原样。

## 运行

在仓库根目录执行以下命令。Go 需要支持仓库 `go.mod` 声明的版本，构建使用本地工具链并关闭模块下载。

```powershell
python -I -B -X utf8 scripts/pc_agent_qemu_smoke.py
```

可通过 `--go` 指定 Go 可执行文件，通过 `--runtime` 或 `REPRO_QEMU` 指定包含 `qemu-system-x86_64.exe`、`kernel`、`base.cpio.gz` 及配套固件的保留目录。脚本也会查找仓库旁的研究目录。未显式指定且找不到运行时时输出 `skipped: true`，这种结果不计为通过。

## 客机内的验证顺序

本地留存的 IDA 导出中，`pcagent.connect`（`0x551260`）先检查对端，再发送编号为 1 的 `stream.pc`。`pcagent.run`（`0x551a40`）在连接成功后把重试间隔重置为 1 秒，失败后逐次加倍，最长 30 秒。因此本轮特意让网关离线超过 1 秒。完整退避序列另见 [Go 虚拟时钟测试](../pcagent/lifecycle_test.go)。

1. 用 UID 1000 在临时目录运行 [four_process_smoke.py](../scripts/four_process_smoke.py)。`vm-agent` 与 `station` 通过匿名管道、Unix socketpair 和 mux 交互，`station` 再通过另一对本地描述符连接 `compute-gate`。`pc --json status` 和独立协议客户端分别读取状态。只有 `vm-agent` 的测试数据带有 `smoke-vm-only` 这条记录，`jobs` 必须原样返回它。使用这个已监听的临时套接字启动 `pc-agent` 应返回 1。
2. 客机内的监督进程创建 `/run/compute`，设置为 UID 1001、GID 1000、0750。重建的 `compute-gate -replay` 以 UID/GID 1001 和附加组 1000 创建 `gate.sock`。测试核对套接字类型、单链接、0660 权限、属主属组和 `SO_PEERCRED` 返回的进程号与 UID/GID。通过 `/proc` 核对网关和代理的身份及有效能力。
3. `pc-agent` 使用 UID/GID 1000、私有 PID 文件和 0600 的合成 `--identity-file`。root 启动和清单槽位不符应在加锁前返回 2。合法代理使用默认的 Linux 路径和对端检查。第二个实例争用同一 PID 锁应返回 4。
4. 通过 `pc --json status` 观察连接状态。两轮都通过 `pc --json exec -- printenv HOME USER TZ LANG LANGUAGE HTTP_PROXY` 核对客机变量和独立任务编号，并检查回放家目录内两份[工具配置](VM-TOOL-PROXIES.md)的内容、属主和 0600 权限。首次握手后，用 `pc --json jobs` 核对 VM 专有记录，用 `pc --json port open 18080` 触发 mux 登记。保留这项登记，关闭网关的标准输入，等三个服务全部退出。套接字至少消失 1.25 秒，期间同一代理仍持有原 PID 锁。
5. 在同一路径重启三个服务。代理应自行重连，两个网关各自的审计文件都应只有一条 `stream.pc` 请求，编号 1，回执为 `reply`。再次查单并验证旧端口登记已消失，再次登记并关闭同一端口。向代理发送 SIGTERM 后，`pc` 应看到流断开，代理退出码为 0，PID 文件可以重新加锁。PID 文件允许保留，锁随进程退出释放。

两轮启动后还会执行 [`pc --json toolchain list`](PC-TOOLCHAIN.md)，从实际客机进程核对十条版本信息。每轮只提交一次查询。脚本随后为这个已结束的任务写入原版格式的私有进度文件，分别从第 31 字节和第 304 字节读取。前者读取剩余九行，后者恰好到达文件末尾。Go 客户端和从归档中提取的 `native_wait` 在同一个临时客机读同一条任务，逐字节比较标准输出、退出信息和缓存清理结果。每一对读取都使用相同的起始偏移。原版片段不含主动选站、下载或安装入口。

## 判读结果

| JSON 字段 | 通过条件 |
| --- | --- |
| `skipped`、`guest_exit`、`qemu_exit` | 分别为 `false`、0、0 |
| `uid`、`gate_uid`、`gate_peer_verified` | 1000、1001、`true` |
| `stream_request_ids` | 两次均为 1 |
| `environment_forwarded` 与 `tool_files_configured` | 两次客机区域查询和各自配置文件核验通过 |
| `toolchain_list`、`toolchain_audit` | 两次查询各自使用新编号，审计顺序都是 `status 1 → toolchain 2 → exec.read 3` |
| `toolchain_resume`、`original_wait_equal` | 重启前后各两个偏移，原版读取函数和复原客户端各执行四次。每次审计只有一条编号 1 的 `exec.read` |
| `stream_connected` | `[false,true,true,false]`，依次为启动前、首次连通、重连后、代理退出后。网关停机时没有状态应答 |
| `port_states` | `[[],[18080],[],[18080],[]]` |
| `jobs_forwarded` | 两轮由 `pc` 查到相同的 VM 专有记录 |
| `temporary` 和两次 `shutdowns` | 每轮服务退出码为 `[0,0,0]`，网关自行删除套接字，所有 relay 线程停止 |

脚本还会报告构建产物和临时 initramfs 的 SHA-256。检查项失败、客机退出标记缺失或重复、QEMU 超时均会使脚本失败。

这项复测覆盖同一客机中的重建程序、合成部署清单和离线回放协议。端口操作只交换 mux 控制帧，不建立 TCP 监听，环境查询和清单任务均在内存客机内完成，不下载软件。真实 SSH 配对、root 登记、systemd、跨机传输与撤权、桌面接线仍需单独实测。

## 中文端口命令

无流时请求 `pc port 18081` 应提示单独运行连接命令，并且不能产生 PID 文件。网关重连后依次运行 `pc port`、`pc port 18081`、`pc port --列出`、`pc port 18081 --关` 和 `pc port --列出`，最后用英文 JSON 接口复查。两轮网关的端口审计记录数分别为 2 和 9。每次登记、关闭和查询都先核对状态，端口请求的编号均为 2。测试只核对文字和离线 mux 的登记状态，不访问文案里的地址。显式提供的 `--runtime` 不可用时，脚本以状态 2 结束。[多站连接规则](PC-ROUTING.md)
