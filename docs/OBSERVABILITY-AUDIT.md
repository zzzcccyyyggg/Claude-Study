# 运行观测与审计边界

这份审计记录当前 O1 已经落地的离线保护和仍需真实环境验证的运营能力。它只描述网关产生的结构化 `Traffic` 事件，不把测试回调当成日志平台或告警系统。

## 已有离线保护

网关的两类事件都经过同一个最后边界

- 普通请求由 `summarize` 只提取请求类型、响应类型、固定操作名、数量、偏移、分块大小和编号。
- 文件传输的连接、分块和提交路径也通过 `emitTraffic`，不会绕过审计清洗。
- 请求和响应类型只接受固定格式。异常值会变成 `unknown`。
- `sync.project`、端口、工具链、文件传输和压缩方式只保留固定操作名。路径、命令参数、凭据和文件内容不会写入 `Traffic`。
- 负数的数量、字节数和偏移会被清零或丢弃，避免异常输入污染统计结果。
- 每个到达审计回调的事件都会由网关分配从 1 开始的单调 `seq`。它与可能重复或为零的请求 `id` 分开，便于离线回放按连接内顺序关联事件。该编号只在一次本地 gate listener 生命周期内有效，进程重启后不会延续，也不替代外部日志的时间戳、持久化和全局排序。

主要代码在 [`gate/control.go`](../gate/control.go) 和 [`gate/transfer.go`](../gate/transfer.go)。回归测试在 [`gate/control_audit_test.go`](../gate/control_audit_test.go) 与 [`gate/control_audit_boundary_test.go`](../gate/control_audit_boundary_test.go)。

复测命令如下

```sh
go test -count=1 ./gate -run 'TestEmitTrafficAssignsMonotonicSequence|TestSanitizeTraffic|TestSummarize'
```

## 仍未完成的 O1 项目

以下内容仍保留在 [`TODO.md`](../TODO.md) 的 O1 中

1. 将结构化事件写入真实日志汇聚端，并设置保留期限和访问权限。
2. 为网关、站端、助手和微信桥接补充健康检查、告警和故障抑制。
3. 验证密钥轮换、吊销、备份和恢复流程。
4. 验证升级窗口、回滚期间的事件连续性和长期运行指标。

因此，当前代码可以证明审计字段不会主动携带路径或密钥，不能证明已经具备生产级观测平台。
