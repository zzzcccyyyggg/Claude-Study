# v0.1.50-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版把留存部署中的完整 Linux `compute-gate` Go 源码接入为独立 live 端口。它补上了 SSH 公钥授权、一次性配对登记、站端状态、策略档位、Unix 套接字、RPC 转发、心跳和传输统计，默认离线入口与 Windows 体验包保持不变。

## 本版纳入

- 新增 `cmd/compute-gate-live`，端口保留原始站端网关的认证、pair、station、status、rpc、queue、ping 和 transfer 逻辑。
- live 网关只在显式构建或运行时读取 `SSH_USER_AUTH`、`/etc/workspace-compute/keys`、`/run/workspace-compute` 和 `policy.json`，会执行真实 Unix 账号、文件权限与套接字操作。
- 默认 `cmd/compute-gate` 仍是离线 fixture/replay 入口，Windows 体验包仍只提供离线控制面。
- 新增 `docs/COMPUTE-GATE-LIVE.md`，记录原始源码哈希、端口内容、运行条件和 live 边界。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./cmd/compute-gate-live ./cmd/compute-gate ./gate ./internal/recoveredstation/...` | 通过 |
| `go vet ./...` | 通过 |
| Windows amd64 `go test -c ./cmd/compute-gate-live` | 通过 |
| `python -B scripts/package_windows.py` | 通过，源码包包含 live 端口 |
| `git diff --check` | 通过，仅有 CRLF 转换提示 |

源码包 SHA-256 为 `90b493d54be0ef0f8680381c424cf873a39fd3205d1d50647e036f4e929420f6`。Windows x64 体验包 SHA-256 为 `8de1f5b4c0173209dddd2c179329177c2ed3b5f138c77d1b1a62060b7c096a91`。

## 仍不能宣称完成

live 网关尚未连接生产服务器或用户提供的远端主机。之前的 SSH 连接在 banner 阶段被远端关闭，未读取或修改远端内容。真实主机账号、配对登记服务、非 root 常驻、跨机流、代理出口、微信、外部助手、VM 桌面、HTTP 隧道入口、跨机大文件恢复、arm64 和 Windows 安装生命周期仍需要专用测试环境验收。
