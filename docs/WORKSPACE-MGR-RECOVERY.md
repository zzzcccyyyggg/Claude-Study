# 隔离区 workspace-mgr 复原

原始部署目录中保留了两个明文组件。它们现在归档在 [`recovered/workspace-mgr`](../recovered/workspace-mgr) 中，便于和 Go 复原工程逐项对照。

## `workspace-proxy`

`workspace-proxy.original.py` 只接受 `127.0.0.1` 或 `127.0.0.2` 监听地址，并把一个本机回环端口转到固定 IPv4 目标。连接目标使用 10 秒超时，建立后清除读超时，启用 TCP_NODELAY、TCP_QUICKACK 和 TCP keepalive，并用两个方向的线程转发数据。输入参数、回环监听范围和半关闭逻辑已经由 `cmd/workspace-proxy` 以 Go 版本复原，测试覆盖参数拒绝和双向回环传输。

## `workspace-egress`

`workspace-egress.original.py` 是隔离区的出口转发器，原始明文包含以下边界。

- SOCKS5 和 HTTP CONNECT 上游握手，含可选账号口令
- 只接受公网 IPv4 原目标，拒绝回环、私网、链路本地、组播和上游代理自身地址
- TCP 透明转发、UDP DNS 转发和 systemd socket 激活
- DNS TCP/53 与 DoH 两种路径、TTL 缓存和有界连接池
- 上游健康探测、失败熔断、恢复试探和 `sd_notify` 状态
- SIGUSR1 立即探测，SIGUSR2 清空线路相关缓存并重新探测

该脚本保留原始 Linux 依赖，仍需要 nft、套接字激活和专用上游代理才能在实机运行。仓库里的 Python 回归测试只导入模块并验证配置、健康状态和公网地址边界，不访问外网。真实 systemd、nft、SO_ORIGINAL_DST 和代理账号仍列在 H3 验收项中。

## 其他明文辅助组件

- `ws-home-owner.original.py` 以 `openat`、`O_NOFOLLOW` 和 inode 复核把 root 或文件通道用户写入的家目录对象交还给工作区用户。它依赖 Linux `pwd`、目录文件描述符和 root 权限，Windows 回归会跳过 POSIX 专属测试。
- `ws-novnc-web.original.py` 在 websockify 的静态 HTTP 响应中追加 `Cache-Control: no-cache`，不改变 WebSocket 转发。
- `xfer-server.original.py` 是 `authorized_keys` 强制命令的受限文件通道，只接受固定的 `ls`、`put`、`get`、`sweep` 词表，并拒绝路径、符号链接和覆盖写入。
- `xrdp-front.original.py` 只接受 `10.200.0.2` 到 `10.200.7.2` 的工作区地址和受限 credential 路径，启动 `workspace-proxy` 后再交给 xrdp。

## 原始部署源码树

服务器快照中还保留了一整套明文目录，已按原相对路径归档到 [`recovered/original-deployment/`](../recovered/original-deployment/)。本次包含 `/usr/local/bin/pc`、`/usr/local/sbin/workspace-ctl`、`workspace_ctl`、`wxbridge`、`setup`、`orca`、`comm`、`novnc` 和 `templates`，共 129 个文件，涵盖 Python 模块、systemd 单元、网络配置、启动脚本和 `workspace-compute-selftest`。逐文件 SHA-256 见 [`ORIGINAL-DEPLOYMENT-ARCHIVE.md`](ORIGINAL-DEPLOYMENT-ARCHIVE.md)。

这部分是原始逻辑的证据归档，与仓库现有的 Go/Python 独立重写分开保存。`pc-agent` 仍是 ELF 二进制，没有把反汇结果冒充成源码。

## 证据

- 原始文件路径为 `原版复原/原始部署/usr/local/lib/workspace-mgr/workspace-proxy` 和 `workspace-egress`
- 两个归档文件按字节复制，便于后续和部署快照做 SHA-256 比对
- `recovered/workspace-mgr/test_recovered_components.py` 验证明文模块的关键输入拒绝和健康边界
