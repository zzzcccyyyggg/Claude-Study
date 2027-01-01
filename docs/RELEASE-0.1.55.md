# v0.1.55-offline 版本记录

本版把隔离区原始 `workspace-mgr` 出口组件纳入完整复原工程，并补上可编译的回环 TCP 转发入口。

## 本版内容

- 归档原始部署中的 `workspace-proxy` 和 `workspace-egress` 明文源码，两个文件按字节保留并记录 SHA-256
- 新增 `cmd/workspace-proxy` Go 入口，恢复回环监听限制、固定 IPv4 目标、10 秒连接超时、TCP 保活、Nagle 关闭和双向半关闭
- 新增 Python 离线回归，覆盖原始配置解析、健康状态、公网地址策略和 workspace-proxy 参数边界
- 更新 H3 网络隔离待办，明确真实 systemd、nft、SO_ORIGINAL_DST 和代理账号仍需实机验证

## 验证

- `python -B -m unittest discover -s recovered/workspace-mgr -p 'test_*.py' -v`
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

`workspace-egress` 仍依赖 Linux nft、SO_ORIGINAL_DST、systemd socket 激活和可用的 SOCKS5/HTTP 上游。Go 版 `workspace-proxy` 恢复了原始明文中的固定目标和转发边界，但没有把默认离线体验包改成联网模式。真实主机接线仍属于 H3/S1/S6 验收。
