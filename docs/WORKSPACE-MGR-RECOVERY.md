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

## 证据

- 原始文件路径为 `原版复原/原始部署/usr/local/lib/workspace-mgr/workspace-proxy` 和 `workspace-egress`
- 两个归档文件按字节复制，便于后续和部署快照做 SHA-256 比对
- `recovered/workspace-mgr/test_recovered_components.py` 验证明文模块的关键输入拒绝和健康边界
