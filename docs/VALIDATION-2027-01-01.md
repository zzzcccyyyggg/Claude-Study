# 2027-01-01 验证记录

这份记录保存本轮在当前工作树上的复测结果。它只记录已经实际运行的检查，
不能把合成联调当成真实微信、真实 SSH 或真实主机服务的证明。

## 工作树

- 仓库：`C:\Users\张涔\Desktop\赚钱\Claude-Study`
- 分支：`main`
- 提交：`55c9693`
- 远端 `main` 已核对到同一提交

## 已通过的检查

### Go 单元和集成测试

使用仓库外保存的 Go 1.26.11 工具链执行：

```text
go version go1.26.11 windows/amd64
go test -count=1 ./...
```

全仓库通过。`cmd/station` 运行约 199 秒，其余包均通过，未出现失败、竞态或
未处理的测试进程。

### 三分区离线联调

```text
python -B scripts/three_zones.py --all --json
```

结果：

```text
79 组全部通过
5990 次交互
279 个会话进程
临时目录已清理
```

覆盖微信通信区、隔离区与助手、算力站之间的消息归属、排队、任务、分块传输、
恢复、撤权、重复领取和回执确认。

### 打包产物

使用同一份 Go 1.26.11 工具链重新生成：

```text
dist/Claude-Study-source.zip       1640 files
SHA-256 8832961f0399065fd4644ab190632be38a225b4cc2a0b7bda7d9e0e6398e5c07

dist/Claude-Study-Windows-x64.zip  19 files
SHA-256 97c8b6454836c3afc42294e3fc978d11c96ba5e176d74ded3fe8a68b8a970486
```

## 运行条件和限制

- 本机系统 `PATH` 没有可用的 Go 1.26。复测时显式使用仓库外的 Go 1.26.11
  工具链，源码本身没有依赖该绝对路径。
- 对已提供的远端 SSH 地址进行只读连接检查时，TCP 连接可以建立，但服务端在
  SSH banner/key-exchange 之前主动关闭连接。没有完成认证，也没有对远端写入或
  修改任何内容。
- `vm-agent` 的 `StartProxy`/`proxyListener` 仍只保留 IDA 证据、目标解析和注入式
  relay。真实 `session.Open` 授权来源、普通 HTTP 改写、CONNECT 半关闭顺序、并发
  slot 和撤权时序仍缺少可复核证据，因此没有接入默认 live listener。

## 结论

当前仓库可作为离线复原版继续开发和复测。要提升为实机联调版，仍需按
[`TODO.md`](../TODO.md) 在专用 Linux 主机、真实微信、外部助手和另一台电脑上
完成 H1、W1、A1、S1、E1 的实测闭环。
