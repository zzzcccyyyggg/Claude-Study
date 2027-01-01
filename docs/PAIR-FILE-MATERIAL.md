# 离线 pair-file 材料

`workspace.BuildPairFile` 复原原版 `compute pair-file` 的密钥材料部分。它接收已经签发的 `pairId`、算力站用户名、主机地址和端口、安装命名空间内的 `gate.sock`、调用方持有的 token，以及可选到期时间，返回以下内存对象：

- OpenSSH Ed25519 私钥和公钥
- 公钥指纹
- 一次性 `authorized_keys` 行，命令固定为 `compute-gate --pair <pairId>`
- `host`、`port`、`socket`、`pairId` 和 UTC 到期时间
- 只保存 token 摘要的本地 `DeploymentIdentity`

传入空端口时使用 SSH 默认端口 22。空到期时间使用原版长期哨兵 `9999-12-31T23:59:59Z`，一次性授权行不会附加 `expiry-time`。主机地址拒绝换行、控制字符和不安全字符，端口、用户名、socket、token 由构造器固定校验。

该 API 只在内存中生成材料。它不写私钥、`authorized_keys` 或工作区状态，不消费待配对记录，不启动 SSH，不连接主机。调用方必须把私钥写入受保护的客户安装包，并在成功登记后由真实 root 登记流程消费一次性记录。默认 `cmd/station` 管理回执仍只返回离线 `pairId` 和有效期，不会把私钥放入合成会话日志。

## 复测

```sh
go test -count=1 -run '^TestBuildPairFile' ./workspace
```

