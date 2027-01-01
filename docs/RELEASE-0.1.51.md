# v0.1.51-offline 版本记录

本版继续整理三区离线复原工程，并补入原版 `pc-agent` 出站链的可复测边界。

## 本版内容

- 新增 `policy` 出站目标解析和保守地址策略
- 新增显式 `pcagent.DialEgress`，使用 5 秒 TCP 拨号超时
- 新增 `pcagent.handleEgress` 的确认、转发和拒绝边界
- 新增双向 `mux.Relay`，支持半关闭、取消和空闲超时
- 新增 `vmagent.ParseProxyTarget` 对原版目标解析调用链的离线适配
- 新增 QEMU 无网客机复测脚本，覆盖非 root、PID 锁、握手、错误路径和取消清理
- 源码打包脚本现在包含 `policy` 和 pc-agent 复测文件

## 验证

- `go test -count=1 ./...`
- `go vet ./...`
- `git diff --check`
- `python -B scripts/pc_agent_qemu_smoke.py --go <留存 Go 路径>`
- `python -B scripts/package_windows.py`

QEMU 复测结果中 `stream_handshake`、`pid_lock`、`wrong_path_rejected`、`cancel_exit`、`non_root_agent` 和 `no_nic` 均为 `true`。

## 归档校验

打包脚本会在 `dist/Claude-Study-source.zip.sha256` 和
`dist/Claude-Study-Windows-x64.zip.sha256` 写入 SHA-256。发布前以这两个 sidecar
文件为准，避免版本记录自身参与归档时形成循环依赖。

## 边界

出站链目前是显式适配，默认离线流程不会自动联网。地址限制是根据二进制字符串和调用图整理出的保守版本，尚未证明与生产 DNS、网关授权和 VM 监听策略逐字节一致。QEMU 复测没有接触真实部署目录、SSH 配对或生产服务。
