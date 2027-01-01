# v0.1.56-offline 版本记录

本版继续贴近隔离区明文 `workspace-proxy` 的 Linux TCP 行为。

## 本版内容

- Go 版转发循环改为 64 KiB 手动读写，保留每次读取前的 Linux `TCP_QUICKACK`
- 增加按平台编译的 quickack 适配，Windows 版本保持空实现
- 保留原始 10 秒连接超时、TCP_NODELAY、keepalive 和双向半关闭

## 验证

- `python -B -m unittest discover -s recovered/workspace-mgr -p 'test_*.py' -v`
- `go test -count=1 ./...`
- `go vet ./...`
- `git diff --check`
- `go test -c ./cmd/workspace-proxy` on Linux and Windows targets
- `python -B scripts/pc_agent_qemu_smoke.py --go <留存 Go 路径>`
- `python -B scripts/package_windows.py`

QEMU 复测结果中 `stream_handshake`、`pid_lock`、`wrong_path_rejected`、`cancel_exit`、`non_root_agent` 和 `no_nic` 均为 `true`。

## 归档校验

打包脚本会在 `dist/Claude-Study-source.zip.sha256` 和
`dist/Claude-Study-Windows-x64.zip.sha256` 写入 SHA-256。发布前以这两个 sidecar
文件为准，避免版本记录自身参与归档时形成循环依赖。

## 边界

`workspace-egress` 仍依赖 Linux nft、SO_ORIGINAL_DST、systemd socket 激活和可用的 SOCKS5/HTTP 上游。Go 版 `workspace-proxy` 恢复了原始明文中的固定目标和转发边界，但没有把默认离线体验包改成联网模式。真实主机接线仍属于 H3/S1/S6 验收。
