# 四进程离线接线复测

[返回架构说明](ARCHITECTURE.md) · [验证记录](VALIDATION.md) · [待办](../TODO.md)

`scripts/four_process_smoke.py` 验证算力站侧的跨进程接线。请在 Linux 下运行，默认构建包含 Linux 专用的 `pc-agent`。使用临时目录和匿名文件描述符。Windows 下脚本会报告 `skipped=true`，退出码为 0 也不算验收通过。

```sh
python scripts/four_process_smoke.py
```

脚本默认用本地 Go 工具链构建 `compute-gate`、`station`、`vm-agent`、`pc-agent` 和 `pc`。也可以把已经构建好的路径传入，避免再次编译。`pc-agent` 只用于临时路径拒绝探测，不连接真实部署。

```sh
bin=$(mktemp -d) || exit 1
go build -o "$bin/" ./cmd/compute-gate ./cmd/station ./cmd/vm-agent ./cmd/pc ./cmd/pc-agent &&
python scripts/four_process_smoke.py \
  --compute-gate "$bin/compute-gate" \
  --station "$bin/station" \
  --vm-agent "$bin/vm-agent" \
  --pc "$bin/pc" \
  --pc-agent "$bin/pc-agent"
```

请从仓库根目录执行。预编译示例的五份程序保存在新建的 `$bin` 中，便于重复运行。仓库根目录的 `station/` 是 Go 源码目录。

## 启动顺序和接线

1. `vm-agent` 从 Unix socketpair 的继承描述符收到 `-local-fd`。
2. `station -offline-stdio` 的两个 `-guest-handles` 是匿名管道，一条进、一条出。脚本中的 relay 只负责把它们接到 VM socketpair，不解释消息。
3. `station` 的标准输入和输出接到第二个 Unix socketpair，`compute-gate -local-fd` 使用另一端。
4. 网关创建临时 `gate.sock`。如果提供 `cmd/pc`，脚本先把它作为第四个子进程运行 `pc --json status`，再用与 `pc` 相同的四字节大端长度前缀 JSON 帧发送 `status` 和 `jobs`，核对在线状态、站点状态和回执编号，然后按逆序关闭三个服务进程。未提供 `pc` 时使用进程内协议客户端完成同一请求。

输出是 JSON，包含 `station_connected`、`vm_connected`、`status`、`jobs_reply`、`pc_agent_guard` 和 `cleanup`。`cleanup` 会记录所有子进程退出码、临时 gate 套接字是否已删除以及 relay 线程是否停止。默认构建的 `pc-agent` 会用临时 socket 和临时 PID 文件做一次负向身份探测，确认它拒绝临时部署路径并且不留下非普通 PID 文件。所有工作目录在退出时删除。

## pc-agent 的边界

Linux `pc-agent` 会拒绝 root，并且只接受安装器创建的 `/run/compute/gate.sock` 或 `/run/workspace-compute/wsNN/gate.sock`。临时目录无法满足这个目录属主和对端 UID 策略，因此默认复测使用一个短小的协议客户端覆盖同一网关请求。脚本会在结果中明确写出这一点，不会通过环境变量或新参数绕过安全检查。

脚本不会修改 `/run` 或创建系统账号。真实 `pc-agent` 的身份、属组和 PID 锁仍由 [S1 实机联调](../TODO.md#p0-实机联调)验证。

Windows 没有这条 Unix socketpair 接线，使用既有的 `scripts/three_zones.py` 进行便携回放。
