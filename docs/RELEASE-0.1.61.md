# v0.1.61-offline 版本记录

本版把近期反汇审计和 `compute-gate-live` 的边界加固整理进可复测版本。

## 新增内容

- `compute-gate-live` 在比较 `SSH_USER_AUTH` 前验证合法的 OpenSSH Ed25519 公钥 blob，并拒绝畸形 token。
- `compute-gate-live` 对 `station.status` 回执拒绝负容量、已用容量超过上限、未知 tier 和重复 tier，保留上一份有效状态。
- `vm-agent` 代理审计记录原版 `127.0.0.1:3128` 监听、10 秒请求头超时、30 秒空闲超时、32 KiB 请求头上限、约 600 秒优雅停止上下文，以及 CONNECT 和出网失败回执。

## 验证结果

- `python -B scripts/three_zones.py --all`：79/79 组通过，5,990 次交互，279 个会话进程，临时目录清理成功。
- `go test -count=1 ./...`：全仓库通过。
- `go test -count=1 ./cmd/compute-gate-live ./gate ./pcagent`：通过。

## 边界

版本仍是离线复原版。真实微信、外部助手、SSH/root 配对、systemd、宿主网络、真实 VM 镜像和跨机长连接仍需一次性测试环境验收，详见 [`TODO.md`](../TODO.md)。
