# v0.1.52-offline 版本记录

本版继续整理三区离线复原工程，并把原版 `vm-agent` 单流出站代理的顺序边界补成可注入、可复测的适配器。

## 本版内容

- `pcagent.DialEgress` 增加可注入 DNS 解析和 TCP 拨号边界，覆盖混合 DNS、全拒绝地址、字面地址、取消和拨号错误
- 新增 `vmagent.ProxyStream`，还原目标校验、拨号、确认、拒绝和双向 `mux.Relay` 顺序
- 通过内存连接复测 vm-agent 双向转发、策略拒绝、拨号拒绝和依赖缺失
- 更新算力站现场接线文档和 TODO，明确 `StartProxy`/`proxyListener` 仍未接入真实监听器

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
