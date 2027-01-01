# vm-agent 代理与 TCP 流审计

本页汇总代理调用链、监听器和流生命周期。工具文件的原版对照见[配置复测](VM-TOOL-PROXIES.md)，请求字段和域名、IP 校验见[目标解析](VM-PROXY-TARGET.md)。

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

## 已复核的监听证据

对电脑端样本 `vm-agent-installed.elf`（SHA-256
`187ec6eb33b6f85371c5b75d4effefee4e0ea1a1beda59c2091c8b84f25485f0`）按 `names.json`
中的虚拟地址重新反汇编后，`Agent.StartProxy` 直接构造了 IPv4 loopback 地址和端口字段。

本次复核使用的函数范围是 `StartProxy` `0x71b780/549`、`StartProxy.func1`
`0x71b9c0/302`、`proxyListener.Accept` `0x71bb00/623`、`proxyTarget`
`0x71c400/382`、`proxyRequest` `0x71c580/2374` 和 `tunnel`
`0x71d160/741`，格式为 `PC/size`。

- 地址字段写入 `0x0100007f`，对应 `127.0.0.1`。
- 端口字段写入 `0x0c38`，对应 `3128`。
- 随后调用网络监听路径，并把返回的 TCP listener 交给 `proxyListener`。
- `proxyListener.Accept` 调用底层 listener 的接受方法，成功后构造 `proxyClient`，并把 listener 的并发槽和 idle 配置传入客户端生命周期。
- `proxyTarget` 对 `CONNECT` 请求和 HTTP URL 请求分别取出目标。HTTP 分支允许查询参数，拒绝用户信息、不透明路径和片段。两条路径都经过共享出站策略校验。

同一段 `StartProxy` 还初始化了 HTTP server 的几个固定字段。IDA 反汇编能直接读出 `ReadHeaderTimeout=10s`、`IdleTimeout=30s` 和 `MaxHeaderBytes=32768`。关闭路径使用约 600 秒的优雅停止上下文。`proxyClient.Read` 和 `Write` 只有在底层返回正字节数时更新时间戳，`Close` 先关闭底层连接，再调用一次性槽位释放回调。

`proxyListener.Accept` 的函数体还显示了槽通道的实际边界。每次底层 TCP 接受成功后先从
`slots` 通道消费一个令牌，通道已关闭时关闭刚接受的连接并继续等待。成功接入后构造
`proxyClient`，并在 idle 配置为正数时启动过期回收。槽位令牌在 `proxyClient.Close` 关闭
底层连接后由一次性回调归还。样本没有直接给出槽通道容量，也没有证明撤权时由哪一层
关闭通道或取消活动连接。

`proxyRequest` 和 `tunnel` 的错误回执也能从样本中直接读出。未取得出网授权时返回 `503` 和“虚拟机尚未取得出网授权”，站端连接不可用时返回 `502` 和“隔离区出网连接不可用”，授权结束时返回 `503` 和“出网授权已结束”。隧道不可用时使用 `502` 和“隧道不可用”，目标 HTTP 服务未完成请求时使用 `502` 和“目标 HTTP 服务未完成请求”。CONNECT 建立成功时写入 `HTTP/1.1 200 Connection Established\r\n\r\n`。

## 已复原的请求与配置

对照同一 ELF 的 Go 类型字段后，确认 CONNECT 取得的是 `RequestURI`。普通 HTTP 地址读取的是 `URL.User`、`URL.Opaque` 和 `URL.Fragment`，查询串 `RawQuery` 不参与这三项拒绝检查。前一版将片段长度误判为查询串长度。目标仍须通过格式与出站策略检查，解析成功不等于已取得出网授权。

- [目标解析和共享策略](VM-PROXY-TARGET.md)包含 HTTP、CONNECT、域名、IPv4 与 IPv6 字面量测试。纯函数不做 DNS 解析、不建立连接。
- [工具配置](VM-TOOL-PROXIES.md)在断网客机对照了原版独立命令。复原版 `setup` 只在显式打开的回放家目录合并 Maven 与 Gradle 文件。它不更改宿主代理，也不会自行启动代理服务。
- [执行环境](VM-AGENT-ENVIRONMENT.md)按最近一次有效区域和工具记录生成客机逻辑变量。工作进程与宿主的环境分开。`APT_CONFIG` 属于[单次 APT 事务](VM-AGENT-APT.md)，不会自动加入普通命令的环境。
- `proxyListener.Accept`、`proxyClient` 和 `StartProxyHTTP` 可单独验证令牌、超时、空闲回收、关闭和令牌归还。接受的 mux 流由注入的处理器负责，默认流程没有对外转发。

## 为什么暂不接入显式 HTTP handler

当前证据足以复原监听器的固定地址、HTTP server 超时和错误文案，但还不足以安全实现一个可运行的 `StartProxy` handler。具体缺口如下。

- `proxyRequest` 调用 `mux.Session.Open` 时使用的完整 target、站端授权来源和撤权判断没有从样本中恢复出来。
- 普通 HTTP 请求的请求行、`Host`、代理头、请求体和响应体如何改写没有完整调用参数证据。仅凭 `proxyTarget` 的 URL 检查无法推断转发格式。
- CONNECT hijack 后的半关闭顺序、读写错误处理和活动连接关闭由 `tunnel` 与 server 共同决定，现有函数索引不能证明一个独立 handler 的等价顺序。
- `proxyListener` 的 slot 数量、并发拒绝时机和 `proxyOff` 对活动 stream 的撤销时序仍未确认。将这些字段猜成普通 semaphore 会改变撤权行为。

因此当前仓库保留纯策略解析、已接收 mux stream 的注入式 relay、`proxyClient`
生命周期测试、`ParseHTTPProxyTarget` 纯目标规范化函数和一个默认关闭的
`StartProxyHTTP` listener 生命周期适配器。后续可以
在专用 guest 中先记录一次完整的 `session.Open`、CONNECT、撤权和取消回放，再由
调用方实现并注入等价 handler。默认回放继续把工具配置与实际代理转发分开。

## 后续实机验收条件

专用 guest 上需要记录以下结果，再考虑接入 live 适配器。

1. 允许的目标地址和端口是否来自站端策略、区域设置或一次性请求。
2. `proxyRequest` 在目标解析失败、连接超时、站端拒绝和 guest 取消时的固定错误码。
3. `streamTCP` 的确认帧、半关闭、读写超时和最大并发流数。
4. `StartProxy` 的监听地址、启动失败回滚和 `proxyOff` 取消是否立即关闭活动连接。
5. 断开、撤权、空闲回收后，旧 guest 流是否无法再次创建或复用。
6. 普通 HTTP 请求的请求头、请求体和响应改写边界，以及 CONNECT hijack 后两端半关闭和错误返回的先后顺序。
7. `proxyListener` 的 slots 并发限制由哪一层提供，撤权时是否先释放槽位、关闭 listener，还是先取消 mux stream。

本轮验证没有请求外部网络或接入生产代理。
