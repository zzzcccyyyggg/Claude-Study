# 2027-01-01 验证记录

这份记录保存本轮在当前工作树上的复测结果。它只记录已经实际运行的检查，
不能把合成联调当成真实微信、真实 SSH 或真实主机服务的证明。

## 工作树

- 仓库：`C:\Users\张涔\Desktop\赚钱\Claude-Study`
- 分支：`main`
- 功能代码基线：`0520d70`
- 本记录随功能代码提交后的说明提交同步更新

## 已通过的检查

### Go 单元和集成测试

使用仓库外保存的 Go 1.26.11 工具链执行：

```text
go version go1.26.11 windows/amd64
go test -count=1 ./...
```

全仓库通过。`cmd/station` 运行约 155 秒，其余包均通过，未出现失败或未处理的
测试进程。Windows 环境没有可用 C 编译器，`go test -race` 未能启动，因此本记录
不把竞态检查写成已通过。

其中 `vmagent` 的 `StartProxyHTTP` 测试覆盖默认 `127.0.0.1:3128` 配置、
loopback 地址拒绝、注入 handler、请求响应、取消关闭和幂等关闭，
`ParseHTTPProxyTarget` 覆盖 CONNECT、HTTP 默认端口、显式端口和 IPv6 方括号。
这些适配器不提供出网授权或目标拨号。

```text
python -I -B -X utf8 scripts/check.py --quick
```

快速检查也通过，包含 `gofmt`、13 个 Orca 脚本测试、全仓库测试和
`go vet ./... ./scripts/testdata/orca`。

额外运行 `python -B scripts/panel_examples.py`，结果为 47/47 个面板示例通过，
方法、状态码和完成步骤数均符合预期。该样例包含工作区端口、RDP、noVNC、客户端
类型和服务器地址的脱敏预览入口。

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

这次复测包含 `StartProxyHTTP` 新增后的完整三区链路。
```

覆盖微信通信区、隔离区与助手、算力站之间的消息归属、排队、任务、分块传输、
恢复、撤权、重复领取和回执确认。

### 打包产物

使用同一份 Go 1.26.11 工具链重新生成了 1,649 文件的源码包和 19 文件的
Windows x64 体验包。归档旁边的 `.sha256` sidecar 是每次生成后对应的权威摘要，
避免把归档自身的摘要写回归档造成自引用。以工作树当前内容重新运行
`python -B scripts/package_windows.py` 即可得到新的摘要。

本轮静态复核还确认原 `configureToolFiles` 的两个用户目录相对路径是
`.m2/settings.xml` 与 `.gradle/gradle.properties`。仓库的
`vmagent.ToolProxyFiles.HomeFileSet` 已覆盖这两个路径。环境文件和 APT 配置的
绝对落点仍由原始 guest setup 选择，复原代码不会在默认启动中写入它们。Maven
配置按二进制证据生成 `wscompute-http` 与 `wscompute-https` 两个代理条目。
`vmagent.BuildRecoveredEnvironment` 还恢复了 live guest 的固定用户、shell、终端、
时区、HTTP/HTTPS 代理、`NO_PROXY`、`LANGUAGE` 回退、`JAVA_TOOL_OPTIONS`，以及
`/opt/tools/*/bin` 排序后追加系统目录的 `PATH` 生成规则。
`ToolProxyFiles.EnvironmentWithAPTConfig` 接受 guest setup 提供的动态 APT 配置路径。
这些都是显式适配器，默认离线 worker 仍使用不注入代理的 `BuildOfflineEnvironment`。

归档的具体摘要不写回源码包，避免形成自引用。以工作树当前内容运行打包脚本后，
直接以 `dist/*.sha256` sidecar 为准。

### pc-agent QEMU 现场边界

```text
python -B scripts/pc_agent_qemu_smoke.py --go <Go-1.26.11>/go.exe
```

在留存的无网客机中通过：`stream_handshake`、`pid_lock`、`wrong_path_rejected`、
`cancel_exit`、`non_root_agent` 和 `no_nic` 均为 `true`，guest UID 为 1000，
QEMU 退出码为 0。该检查仍是留存客机现场，不等于真实部署目录或跨机 SSH 验收。

### 原始部署对照

```text
python -B scripts/verify_original_deployment.py --syntax \
  --compare-root <原版复原>/原始部署
```

结果为 `checked=129`、`files=129`、`mismatches=[]`，其中 84 个 Python 文件通过
语法检查。这个结果证明仓库保留的明文部署树与对照根一致，不证明远端服务仍在线。

## 运行条件和限制

- 本机系统 `PATH` 没有可用的 Go 1.26。复测时显式使用仓库外的 Go 1.26.11
  工具链，源码本身没有依赖该绝对路径。
- 对已提供的远端 SSH 地址进行只读连接检查时，TCP 连接可以建立，但服务端在
  SSH banner/key-exchange 之前主动关闭连接。没有完成认证，也没有对远端写入或
  修改任何内容。
- `vm-agent` 的 `StartProxyHTTP` 已恢复显式 loopback listener 生命周期，但真实
  `session.Open` 授权来源、普通 HTTP 改写、CONNECT 半关闭顺序、并发 slot 和撤权
  时序仍缺少可复核证据，因此没有接入默认 live listener 或 proxy 环境变量。

## 结论

当前仓库可作为离线复原版继续开发和复测。要提升为实机联调版，仍需按
[`TODO.md`](../TODO.md) 在专用 Linux 主机、真实微信、外部助手和另一台电脑上
完成 H1、W1、A1、S1、E1 的实测闭环。
