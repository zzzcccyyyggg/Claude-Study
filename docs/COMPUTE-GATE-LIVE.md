# `compute-gate-live` 站端网关端口

`cmd/compute-gate-live` 是根据留存的完整 Go 源码端口的 Linux 站端网关。它和默认 `cmd/compute-gate` 离线回放入口分开，只有显式构建或运行该命令才会读取 SSH 认证环境、工作区密钥目录、策略文件和 Unix 套接字。

## 已端口的行为

- 读取当前 `ws01c` 至 `ws08c` 账号，并从 `SSH_USER_AUTH` 和 root 管理的 `authorized_keys` 中匹配 Ed25519 公钥。
- 识别 `compute-station`、`compute-station:pine`、`compute-station:cedar` 和一次性 `compute-pair-*` 注释。
- 在一次性配对模式中创建 `pair-request.json`，使用抽样 nonce 等待 root 登记服务写入 `pair-result.json`，成功后回传长期公钥指纹。
- 在站点模式中建立 `gate.sock` 或命名节点套接字，设置工作区组和 `0660` 权限，拒绝占用或已有活动连接的路径。
- 读取 `policy.json`，只允许服务器、工作区和站端同时启用的 `task`、`script`、`native` 档位。
- 处理 `status` 和 `rpc` 请求，向站端转发任务，限制并发队列为 64，单次转发超时为 120 秒。
- 发送 15 秒心跳，在命名节点 55 秒没有回应时关闭会话，并记录文件传输的种类、字节数和耗时。

## 明确的运行边界

该命令会执行真实的 Unix 文件、账号、权限和套接字操作，也会把 RPC 转发给站端。它不属于默认 Windows 体验包，也没有在生产服务器或用户提供的远端主机上运行。运行前必须准备对应的 `wsNNc` 账号、`/etc/workspace-compute/keys`、`/run/workspace-compute`、策略文件和站端 SSH forced-command 环境。

它保留原始端口中的 `compute-pair-*` 注释宽度规则。独立 `gate.AuthenticateComputeKey` 纯函数则采用配对 ID 的 16 位小写十六进制校验，供离线认证预检使用。两者的差异已保留在测试和文档中，不能把离线预检当成 live 网关的权限授予。

## 证据

| 材料 | SHA-256 |
| --- | --- |
| 原始 `netns-egress-infra/compute-station/cmd/compute-gate/main.go` | `4292fd93bb3eaef80efb5050be911488c6418fb0f59fed2ae96deb2ce6413216` |
| 本端口 `cmd/compute-gate-live/main.go` | `e7d8694bc7e5c80fc2c46a6b6d33d0ea5c81b6d5d23a4a770e30032e78bec9d2` |

移植版另外增加 Ed25519 公钥格式、站端额度和权限档位校验。两份源码并非逐字节相同。以上哈希均从对应文件重算。

## 复测

```sh
go test -count=1 ./cmd/compute-gate-live
go vet ./cmd/compute-gate-live
```
