# `pc-agent` 出站流和复用转发

本页记录从 `pc-agent.elf` 恢复出的出站边界。它和默认离线运行路径分开，当前不会由 `pcagent.Run` 自动开启联网。

## 已恢复的调用链

```text
stream target "egress:<host>:<port>"
  -> policy.ParseEgressTarget
  -> policy.CheckName / policy.CheckIP
  -> pcagent.DialEgress
  -> mux.Stream.Confirm
  -> mux.Relay(context, stream, net.Conn, 10m)
```

二进制中的 `DialEgress` 使用 5 秒 TCP 拨号超时。名称解析后逐个检查地址，私有、环回、链路本地、文档、基准测试、共享地址和保留地址会被拒绝。`mux.Relay` 保留双向半关闭、上下文取消和空闲超时边界，读活动由 `activityReader` 更新。

## 离线边界

- `pcagent.Run` 和现有 `serveWorkspace` 仍只使用离线帧处理器。
- `handleEgress` 是显式 live 适配器，目前没有接入默认 CLI 或生产套接字。
- `vmagent.ProxyStream` 已还原单个已接收出站流的策略校验、拨号、确认和双向转发顺序。它只接受注入的 `ProxyDialer`。`vmagent.StartProxyHTTP` 已恢复显式 loopback listener 的 HTTP 生命周期，但仍不提供 handler、授权或默认客机流程。
- `vmagent.proxyClient` 已还原注入套接字的读写活动时间、幂等关闭、槽位释放和按显式 idle 时长回收。它没有监听器、地址策略或拨号副作用。
- 真实网关授权、VM 端口监听、目标范围和撤权仍需在隔离测试主机上验证。
- `pcagent/egress_test.go` 通过注入解析器和拨号器复测混合 DNS、全拒绝地址、字面地址、取消和拨号错误，不访问外网。
- `vmagent/proxy_stream_test.go` 通过内存连接复测双向传输、策略拒绝、拨号拒绝和依赖缺失，不访问外网。
- `vmagent/proxy_client_test.go` 通过内存连接复测读写 touch、一次性 release 和 idle 回收，不访问外网。

## 证据

- `notes/pc-agent.json` 记录了 `handleEgress`、`DialEgress`、`workspacePorts.forward` 和 `mux.Relay` 的调用关系。
- `电脑端/index.json` 记录了 `wscompute/policy/egress.go`、`wscompute/pcagent/egress.go` 和 `wscompute/mux/relay.go` 的原始文件与行号。
- `samples/pc-agent.elf` 中 `ParseEgressTarget` 明确检查 `egress:` 前缀，`DialEgress` 构造 5 秒 `net.Dialer`，`handleEgress` 传入 10 分钟 relay 超时。

这里的 IP 拒绝集合采用可复测的保守实现。原始二进制没有提供完整的配置文件或 DNS 策略，因此没有把它宣称为生产网络策略的逐字重建。
