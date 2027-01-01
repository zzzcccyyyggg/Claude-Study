# v0.1.48-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续依据留存部署源码和 IDA 复核材料补齐没有接线的本地逻辑。新增 `compute-gate` 的 SSH 公钥认证判定，以及 `vm-agent` 离线任务的固定执行环境合并。两项改动都只处理调用方已提供的文本或请求，不读取 SSH、不联网、不把代理地址注入默认进程。

## 本版纳入

- 新增 `gate.AuthenticateComputeKey`，复原 `SSH_USER_AUTH` 中 Ed25519 公钥与 root 管理 `authorized_keys` 的匹配，支持 `compute-station`、`compute-station:pine/cedar`、`compute-station-2/3` 和一次性 `compute-pair-<16 位小写十六进制>` 注释，并拒绝多公钥、坏 key、未知注释和错误 pair ID。
- 新增 `vmagent.BuildOfflineEnvironment`，为离线 worker 固定 `HOME`、`LANG`、`GOMAXPROCS` 和系统 `PATH`，再合并经过 `vmproto.ExecStart.Validate` 的请求变量。代理变量、`JAVA_TOOL_OPTIONS`、重复变量和非法变量继续拒绝，环境结果按变量名排序。
- `LocalJobs.execStart` 现在在启动离线 worker 前使用该环境构造器，失败时不启动子进程并丢弃该任务的历史占位。
- 原始 guest 的 `StartProxy`、`proxyRequest` 和 `streamTCP` 仍只记录为 live 缺口。默认入口不创建代理、不发起网络请求。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./gate ./vmagent ./cmd/vm-agent ./vmproto` | 通过 |
| `go vet ./...` | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 上一版通过，本轮增量包测试通过 |
| `git diff --check` | 通过 |

## 仍不能宣称完成

本版把 SSH forced-command 的公钥判定和离线 worker 环境边界补到了可测试源码，但它们仍不会授予真实 SSH 会话，也不会启动真实代理或跨机流。live 端口和真实主机安装仍未运行，服务器 SSH banner 先前直接关闭，未读取或修改远端内容。真实微信、外部助手、主机账号/挂载/配额/systemd、VM 镜像与桌面、HTTP 隧道入口、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。

`dist/Claude-Study-source.zip` SHA-256: `b0060e7bc1a54b67f9a404aa0fdb0e68353d86e64d5c777f18cbc11495fcad9e`。`dist/Claude-Study-Windows-x64.zip` SHA-256: `cbd3393a05a43f4ffa2e93ad630861bf47abc73f6970703af820fa4738fcc205`。
