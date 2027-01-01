# vm-agent 执行环境边界

当前 `vmagent.LocalJobs` 是离线复原入口。它启动固定的 `-offline-worker` 子进程，不继承当前桌面进程的环境，也不启用真实代理、包管理器或网络访问。

## 对照证据

IDA 阅读记录中，原始 `vm-agent-linux-amd64` 的 `Agent.execStart` 调用了 `Agent.environ`，启动路径中还出现了固定的 `PATH`、`HOME`、`LANG` 和 `GOMAXPROCS` 字段。二进制中同时出现了 `HTTP_PROXY=http://127.0.0.1:3128`、`http_proxy`、`no_proxy=localhost,127.0.0.1,::1` 等 guest loopback 代理配置。它们属于原始 live guest 的运行时环境，不能直接写入默认离线进程。

复核材料的 SHA-256 如下。

| 材料 | SHA-256 |
| --- | --- |
| `vm-agent-linux-amd64.elf` | `0030d25611c6e98ace983f7324b072bd8faa6b7b6e5467ed4907662eb4f64ea4` |
| `vm-agent-linux-amd64.reading.json` | `23b851c65841e1234b3d1fed890cd11a3ead1fa4a706ee8a29ac193ac350a75e` |

## 当前接线

`vmagent.BuildOfflineEnvironment` 以固定的 `HOME=/home/dev`、`LANG=C.UTF-8`、`GOMAXPROCS=1` 和系统工具 `PATH` 为基线，再合并经过 `vmproto.ExecStart.Validate` 检查的请求环境。结果按变量名排序，方便回执和测试复核。

根据 `Agent.environ` 的静态调用证据，源码还提供了显式的 `vmagent.BuildRecoveredEnvironment` 适配器。它恢复了 live guest 中确认过的 `USER=dev`、`LOGNAME=dev`、`SHELL=/bin/bash`、`TERM=dumb`、`TZ`、四种 HTTP 代理变量、两种 `NO_PROXY` 变量和完整的 `JAVA_TOOL_OPTIONS`。当 `LANGUAGE` 没有显式提供时，它按 `LC_ALL`、`LC_MESSAGES`、`LANG` 的顺序调用原版语言回退逻辑。原版还会对 `/opt/tools/*/bin` 做 glob 并排序，然后追加 `/usr/local/bin`、`/usr/bin`、`/bin`。`vmagent.RecoveredToolPath` 和 `RecoveredEnvironmentOptions.ToolGlob` 已恢复这一规则，调用方仍可用 `Path` 显式覆盖。这个适配器不继承宿主环境，也不启动进程。默认离线入口仍然使用 `BuildOfflineEnvironment`。

以下变量仍被固定拒绝。

- `HTTP_PROXY`、`HTTPS_PROXY`、`ALL_PROXY` 和小写变体
- `NO_PROXY` 和小写变体
- `JAVA_TOOL_OPTIONS`
- 重复变量名、非法变量名、NUL 字节和超长值

默认入口不会把原始 guest 的 loopback 代理地址注入离线任务。需要复现 live guest 时才调用 `BuildRecoveredEnvironment`，并且仍需在一次性 guest 中由原版 `StartProxy`、`proxyRequest` 和 `streamTCP` 接线完成，再单独验证访问范围、空闲回收和撤销行为。本次改动只恢复执行环境合并边界，没有发起连接。

## 复测

```sh
go test ./vmagent -run 'TestBuildOfflineEnvironment|TestWorkerLifecycle'
```
