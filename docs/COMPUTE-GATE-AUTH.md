# compute-gate SSH 认证解析

原始 `compute-gate` 在 forced command 进入后读取 `SSH_USER_AUTH`，再把其中的
Ed25519 公钥与 root 管理的 `authorized_keys` 注释匹配。当前 `gate` 包提供
`AuthenticateComputeKey` 纯函数来复原这段判定。

它只接受 `publickey ssh-ed25519 <key>` 认证记录，并核对以下授权注释。

- `compute-station`、`compute-station-2` 和 `compute-station-3` 进入 station 模式
- `compute-station:pine` 和 `compute-station:cedar` 进入带节点名的 station 模式
- `compute-pair-<16 位小写十六进制>` 进入一次性 pair 模式

认证文本含有多个不同公钥、Ed25519 公钥格式不正确、匹配行注释未知或没有匹配行时都会拒绝。带引号的 `authorized_keys` options 会按原网关的字段规则解析，命令选项本身不会被执行或解释。

这个 API 只处理调用方已经读取的文本，不读取 SSH 文件、不识别当前系统用户、不打开套接字，也不会授予会话。真实 live 网关接线仍需要在专用主机上把 SSH forced-command 环境、Unix 账号和站端会话接起来。

## 复测

```sh
go test -count=1 ./gate
```
