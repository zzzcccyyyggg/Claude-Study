# v0.1.54-offline 版本记录

本版继续整理三区离线复原工程，补齐 `vm-agent` 出站客户端包装器的显式 socket 接口。

## 本版内容

- `vmagent.proxyClient` 显式实现 `CloseWrite`、地址读取和读写 deadline 转发
- nil 客户端与 nil socket 返回固定错误，不产生网络副作用
- 增加半关闭、地址、deadline 和 nil 依赖测试
- 保持 `StartProxy`/`proxyListener` 未接入默认流程，真实监听仍列在 S6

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
