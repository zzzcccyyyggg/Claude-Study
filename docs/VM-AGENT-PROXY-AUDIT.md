# vm-agent 代理与 TCP 流审计

本页记录 IDA 复核到的代理调用链，说明当前为什么只保留环境边界而没有接入 live 转发。

## 对照证据

| 材料 | SHA-256 |
| --- | --- |
| `samples/vm-agent-linux-amd64.elf` | `0030d25611c6e98ace983f7324b072bd8faa6b7b6e5467ed4907662eb4f64ea4` |
| `notes/vm-agent-linux-amd64.analysis.json` | `cd8116f2f891b71c71708a6334de6a43d0e81022af59a3019c4d512547e3032c` |
| `notes/vm-agent-linux-amd64.reading.json` | `23b851c65841e1234b3d1fed890cd11a3ead1fa4a706ee8a29ac193ac350a75e` |

IDA 的调用图给出以下 live 路径。

```text
main.main
  └─ Agent.StartProxy
Agent.ServeConn
  └─ Agent.serveStream
       └─ Agent.streamTCP
Agent.proxyRequest
  ├─ mux.Session.Open
  ├─ proxyTarget
  └─ tunnel
Agent.streamTCP
  ├─ mux.Relay
  ├─ mux.Stream.Confirm
  └─ mux.Stream.Refuse
```

`notes/vm-agent-linux-amd64.reading.json` 对 `proxyRequest` 的记录是“客机请求侧”，对
`streamTCP` 的记录是“客机侧 TCP 流，可见确认、拒绝与转发”。这些材料能证明存在多路复用流、目标解析和 TCP relay，不能单独证明允许的目标地址、端口清单、连接超时、空闲回收或撤权时序。

## 当前仓库的边界

- `vmagent` 不启动 live proxy、TCP listener 或 `net.Dial` 转发。默认 guest session 也明确不设置主机代理。
- `vmagent.BuildOfflineEnvironment` 只恢复固定 `HOME`、`LANG`、`GOMAXPROCS`、`PATH` 与已校验请求变量的合并。`HTTP_PROXY`、`HTTPS_PROXY`、`NO_PROXY`、`ALL_PROXY` 及小写变体继续拒绝。
- `vmagent` 的类型元数据仍保留 `proxyCtx`、`proxyOff`、`proxyClient`、`proxyListener` 等布局证据，但这些类型不是可运行的授权或转发实现。
- 在没有目标策略、端口范围和撤权回执的证据前，不应把任意 `host:port` 解析器接到 `mux.Session.Open`。否则会把离线复原误变成未审计的内网代理。

## 后续实机验收条件

专用 guest 上需要记录以下结果，再考虑接入 live 适配器。

1. 允许的目标地址和端口是否来自站端策略、区域设置或一次性请求。
2. `proxyRequest` 在目标解析失败、连接超时、站端拒绝和 guest 取消时的固定错误码。
3. `streamTCP` 的确认帧、半关闭、读写超时和最大并发流数。
4. `StartProxy` 的监听地址、启动失败回滚和 `proxyOff` 取消是否立即关闭活动连接。
5. 断开、撤权、空闲回收后，旧 guest 流是否无法再次创建或复用。

这些条件完成前，仓库只保留本页审计和离线执行环境，不创建网络连接。
