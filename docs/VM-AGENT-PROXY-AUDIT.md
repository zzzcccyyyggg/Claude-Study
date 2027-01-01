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
- `proxyTarget` 对 `CONNECT` 请求和 HTTP URL 请求分别取出目标。HTTP 分支要求无用户信息、无查询、无片段，并对方括号 IPv6 主机做单独处理。

同一段 `StartProxy` 还初始化了 HTTP server 的几个固定字段。IDA 反汇编能直接读出 `ReadHeaderTimeout=10s`、`IdleTimeout=30s` 和 `MaxHeaderBytes=32768`。关闭路径使用约 600 秒的优雅停止上下文。`proxyClient.Read` 和 `Write` 只有在底层返回正字节数时更新时间戳，`Close` 先关闭底层连接，再调用一次性槽位释放回调。

`proxyListener.Accept` 的函数体还显示了槽通道的实际边界。每次底层 TCP 接受成功后先从
`slots` 通道消费一个令牌，通道已关闭时关闭刚接受的连接并继续等待。成功接入后构造
`proxyClient`，并在 idle 配置为正数时启动过期回收。槽位令牌在 `proxyClient.Close` 关闭
底层连接后由一次性回调归还。样本没有直接给出槽通道容量，也没有证明撤权时由哪一层
关闭通道或取消活动连接。

`proxyRequest` 和 `tunnel` 的错误回执也能从样本中直接读出。未取得出网授权时返回 `503` 和“虚拟机尚未取得出网授权”，站端连接不可用时返回 `502` 和“隔离区出网连接不可用”，授权结束时返回 `503` 和“出网授权已结束”。隧道不可用时使用 `502` 和“隧道不可用”，目标 HTTP 服务未完成请求时使用 `502` 和“目标 HTTP 服务未完成请求”。CONNECT 建立成功时写入 `HTTP/1.1 200 Connection Established\r\n\r\n`。

这次按 ELF 程序段重新映射文件偏移后，`proxyTarget` 的分支条件也可以直接核对。CONNECT 分支按请求方法的长度和字节比较 `CONNECT`，然后从请求主机字段取目标。普通请求分支要求 URL 方案为 `http`，URL 必须有主机名，同时拒绝用户信息、查询串和片段。缺少主机名时使用字符串“需要含主机名的 HTTP 地址”。这只说明请求目标的形状检查，不说明目标是否通过站端授权。

同一 ELF 的只读字符串池中出现了 `https_proxy=http://127.0.0.1:3128`。它和工具安装、代理配置字符串位于同一字符串区，能证明原版组件知道这个 guest 代理地址，不能单独证明启动时一定写入环境变量，也不能推出 `HTTP_PROXY`、`ALL_PROXY` 或撤权行为。因此仓库仍保持环境变量默认关闭，只有调用方显式接入时才可以使用代理地址。

同一份样本还保留了工具配置函数和文件布局证据。函数名包括
`configureToolProxies`、`configureToolFiles`、`updateToolFile`、`mavenProxyXML`、
`mergeGradle`、`scanMaven` 和 `mergeMaven`，源文件名为
`mavenproxy_linux.go` 与 `gradleproxy_linux.go`。只读字符串池可以直接读到以下内容：

- `systemProp.http.proxyHost=127.0.0.1`、`systemProp.http.proxyPort=3128`、
  `systemProp.https.proxyHost=127.0.0.1`、`systemProp.https.proxyPort=3128`；
- `systemProp.http.nonProxyHosts=localhost|127.*|[::1]`；
- `-Dhttp.proxyHost=127.0.0.1 ... -Djava.net.useSystemProxies=false`；
- `Acquire::http::Proxy`、`Acquire::https::Proxy` 以及禁止不安全仓库的 APT 选项；
- Maven 的 `<settings>`、`proxy`、`active`、`protocol`、`host`、`port` 和
  `nonProxyHosts` 元素。

反汇编还确认 `configureToolFiles` 先打开工具链用户目录，再用两个相对目录项调用
`updateToolFile`。实际布局是 `.m2/settings.xml` 和 `.gradle/gradle.properties`。
仓库的 `ToolProxyFiles.HomeFileSet` 按这个布局返回两项，写入仍要求调用方显式提供
私有 guest root。仓库新增 `vmagent.BuildToolProxyFiles`，按这些静态证据生成环境、APT、Gradle、
Maven 和 Java 参数内容，并新增 `WriteToolProxyFiles` 作为显式 guest-root 写入边界。
`MergeGradleProxyProperties` 复原了 `gradleKey`/`mergeGradle` 的关键行为，会识别
Java properties 的分隔符、反斜杠转义和续行，只替换代理键并保留其他配置。
`MavenProxyXML` 和 `MergeMavenProxySettings` 也已加入，使用 XML token 扫描定位
`settings`、`proxies` 和 `proxy`，按原调用顺序生成 `wscompute-http` 与
`wscompute-https` 两个代理条目，替换已存在的同 ID 条目或在缺失时插入，保留其他
Maven 设置和原始字节布局。二进制中的 `wscompute-` 前缀、`http`/`https` 协议参数和
ID 拼接已经确认。环境和 APT 文件的绝对落点仍由周围的 guest setup 选择。写入使用根目录约束、
临时文件、同步和同目录 rename。`GuestSession.setup` 不会自动调用它，因此默认复现仍
不会修改环境或产生网络连接。

`Agent.environ` 还会在 live guest 的 exec 环境中固定注入 `HTTP_PROXY`、`http_proxy`、
`HTTPS_PROXY`、`https_proxy`、`NO_PROXY`、`no_proxy` 和完整的 `JAVA_TOOL_OPTIONS`。
这些值现在由 `vmagent.BuildRecoveredEnvironment` 显式构造。它还恢复了 `Agent.environ`
对 `/opt/tools/*/bin` 的排序 glob 和三个固定系统目录的 PATH 追加，调用方可以提供
guest 级的 home、path、locale 和时区。`ToolProxyFiles.EnvironmentWithAPTConfig` 允许 guest setup
把动态生成的 `APT_CONFIG` 绝对路径加入同一份环境，不猜测原版临时目录名称。默认离线
worker 不调用这些适配器，因此不会因复原代码而向本机进程或网络注入代理。

这组证据可以确认原版 guest 代理的入口是客机内的 `127.0.0.1:3128`。它没有证明任意目标都可访问，也没有证明该监听器应在公开复原入口中默认启动。目标授权、失败码、撤权和活动连接关闭顺序仍需单独证据。

## 当前仓库的边界

- `vmagent` 默认不启动 live proxy、TCP listener 或 `net.Dial` 转发。新增的
  `StartProxyHTTP` 只是显式调用方接入的 HTTP Server 生命周期适配器，固定
  `127.0.0.1:3128`、10 秒请求头超时、30 秒空闲超时、32 KiB 请求头上限和约
  600 秒优雅停止上限。它要求调用方提供 handler，不提供授权、目标解析、拨号或
  撤权逻辑，因此默认 guest session 仍不设置主机代理。
- `vmagent.BuildOfflineEnvironment` 只恢复固定 `HOME`、`LANG`、`GOMAXPROCS`、`PATH` 与已校验请求变量的合并。需要 live guest 语义时由显式的 `BuildRecoveredEnvironment` 提供固定代理和 shell 环境。默认入口仍拒绝 `HTTP_PROXY`、`HTTPS_PROXY`、`NO_PROXY`、`ALL_PROXY` 及小写变体。
- `vmagent` 的类型元数据仍保留 `proxyCtx`、`proxyOff`、`proxyClient`、`proxyListener` 等布局证据，但这些类型不是可运行的授权或转发实现。
- `proxyListener.Accept` 已按上述证据实现为注入式 TCP 包装器，并覆盖令牌消费、关闭槽拒收、
  idle 回收和关闭后的令牌归还。它不创建默认 listener，也不知道原版槽容量或撤权来源。
- 在没有目标策略、端口范围和撤权回执的证据前，不应把任意 `host:port` 解析器接到 `mux.Session.Open`。否则会把离线复原误变成未审计的内网代理。`StartProxyHTTP` 只恢复 listener 生命周期，不改变这条边界。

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
调用方实现并注入等价 handler。未获得这些记录前，不新增默认 proxy 环境变量，也不
把该适配器接入 guest 启动流程。

## 后续实机验收条件

专用 guest 上需要记录以下结果，再考虑接入 live 适配器。

1. 允许的目标地址和端口是否来自站端策略、区域设置或一次性请求。
2. `proxyRequest` 在目标解析失败、连接超时、站端拒绝和 guest 取消时的固定错误码。
3. `streamTCP` 的确认帧、半关闭、读写超时和最大并发流数。
4. `StartProxy` 的监听地址、启动失败回滚和 `proxyOff` 取消是否立即关闭活动连接。
5. 断开、撤权、空闲回收后，旧 guest 流是否无法再次创建或复用。
6. 普通 HTTP 请求的请求头、请求体和响应改写边界，以及 CONNECT hijack 后两端半关闭和错误返回的先后顺序。
7. `proxyListener` 的 slots 并发限制由哪一层提供，撤权时是否先释放槽位、关闭 listener，还是先取消 mux stream。

这些条件完成前，仓库只保留本页审计和离线执行环境，不创建网络连接。
