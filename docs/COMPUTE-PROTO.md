# 隔离区与算力网关的本地消息帧

原部署的 `workspace_ctl/compute.py` 查询站点状态时，向 `computeproto.request` 传入 `{"t":"status","id":1}` 和 3 秒超时。该模块处理隔离区与网关之间的一次本地请求。公开实现对应 [proto](../proto/proto.go) 和[底层分帧](../internal/frame/frame.go)。状态正文的筛选和合并另见[运行状态](TELEMETRY.md)。

## 本地复测

在仓库根目录执行下面两条命令。输入、回执和传输错误全部由内存生成。

```sh
go test -count=1 -run '^TestFrameReference' ./proto
go test -count=1 -run '^TestTelemetry' ./workspace
```

[六项专项测试](../proto/frame_reference_test.go)覆盖 UTF-8 字节、增量读取、信封字段、长度边界、一次性请求和原始 JSON 正文。也可在 Go 中把一帧拆开读取。

```go
m, err := proto.NewMsg("status", 1, nil)
if err != nil {
    return err
}
var wire bytes.Buffer
if err := proto.WriteMsg(&wire, m); err != nil {
    return err
}
_, used, err := proto.DecodeOne(wire.Bytes()[:8]) // used == 0，err == nil
if err != nil || used != 0 {
    return fmt.Errorf("partial frame consumed %d bytes: %v", used, err)
}
got, used, err := proto.DecodeOne(wire.Bytes())
if err != nil {
    return err
}
fmt.Println(got.T, got.ID, used) // status 1 25
```

## 帧和读取约定

- 首部为四字节大端无符号长度，只计随后 JSON 的 UTF-8 字节数。上例正文 21 字节，首部为 `00 00 00 15`。零长度和超过 1 MiB 的长度在收齐首部时立即拒绝。
- `NewMsg` 和 `WriteMsg` 输出紧凑 JSON。中文、`<>&`、U+2028 和 U+2029 按 UTF-8 计入帧长，字符串里的反斜线转义仍保持原义。恰好 1 MiB 可写，再多一个字节时整帧不写入。
- `DecodeOne` 对半个首部和未收齐的正文返回零消耗、空错误。完整帧只消耗一条消息，调用方可以把剩余字节交给下一次读取。成功后可复用原缓冲区。
- `ReadMsg` 从流中读足一帧，允许逐字节到达。未收到任何首部字节时返回 `io.EOF`，截断则返回 `io.ErrUnexpectedEOF`。原客户端将两者归入连接已关闭。
- 顶层必须是对象，`t` 必须是非空字符串。字段区分大小写，重复的同名字段取最后一个。`T` 不能代替 `t`。纯空格类型在帧层有效，具体命令是否可用仍由调用方决定。
- `Request` 接管传入的单次 `io.ReadWriteCloser`，写一帧、读第一帧并关闭，写入或读取失败也会关闭。它不验证回执编号或业务类型。调用方应使用独占流，长连接和多路请求继续由[会话实现](../proto/connection.go)处理。

## 握手边界

`Handshake` 使用 `t=hello`、编号为零的首帧交换 `Hello`。发送前和收到对端后都检查同一组边界。`role` 必须非空，`min` 从 1 开始，且 `max` 不得小于 `min`。不满足条件的本地值不会写入连接，对端值会以协议错误结束握手。通过检查后才计算版本交集和能力交集，角色相同或版本没有交集仍会拒绝。

## 原函数对照范围

离线验收从留存源码提取五个函数，给 `socket` 注入内存替身。发送按完整字节对照，读取按解码后的消息、消耗字节数和错误类别对照。下表只统计双方能直接表示的 298 项，全部一致。

| 原函数 | 公开入口 | 项数 | 核对内容 |
| --- | --- | ---: | --- |
| `encode` | `NewMsg`、`WriteMsg` | 27 | 状态帧、中文和控制字符、嵌套正文、最大编号、超长拒绝 |
| `decode_one` | `DecodeOne` | 125 | 各字节截断、拼帧、无效长度、非法 UTF-8 和 JSON、字段大小写 |
| `_read_exact`、`read_msg` | `ReadMsg` | 134 | 分片、断流、错误帧和紧邻的下一帧 |
| `request` | `Request` | 12 | 成功、只取首帧、其他编号、写读故障、异常关闭 |

另外 19 项单列验证了[消息结构](../proto/types_gen.go)与 Python 字典的区别。10 项涉及超范围或非整数编号，Go 仅接收 `uint64` 范围内的整数。8 项涉及显式零值、`null` 和额外字段，投影到 Go 消息后未知字段丢弃，零和 `null` 编号归入未指定。另 1 项验证写出时省略零编号。原始字典字段顺序、任意浮点数格式和非标准 JSON 值不在逐字节一致的承诺内。

上述内存测试只验证帧规则。测试替身记录原函数设置的默认 5 秒或指定 3 秒等待时间。Go 调用方负责准备流及截止时间。

## 原隔离区查询复原网关

[独立进程实验](PC-TRANSFER-LAB.md#三次独立启动)在无网卡的 Linux 客机里使用真实的 Unix 域套接字。复测入口在仓库的 [pc_transfer_qemu_smoke.py](../scripts/pc_transfer_qemu_smoke.py)。

1. 核对两份服务器明文的 SHA-256。用 Python 语法树定位 [`compute.py` 的 `_query_gate`、`_gate_body`](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/compute.py#L968) 和 [`computeproto.py` 的分帧、读取与请求](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/computeproto.py#L14)，只把所需定义的原字节送入客机。
2. 在客机中把 `ws01` 的一号站映射到当轮的临时套接字，用本地文件检查代替原来的主机文件接口。连接、超时、编码、发送和读回应答由归档函数处理。网关、站端和 VM 代理均为复原的 Go 程序。
3. 三轮启动前和退出后，路径不存在，六次查询均得到 `None`。在线时七次检查与 Go 的 `pc --json status` 使用同一个套接字。对照在线标志、站端版本、虚拟机状态、有效能力、负载、排队数、上限和已用空间。动态延迟值不要求相等。

实验中隔离区读到的用量依次为 2、2、3、1、1、2、0 MiB。报告的 `reopened.workspace_mb`、`reopened.used_mb` 和 `reopened.absent` 分别记录两种入口及路径缺失的次数。`workspace_sources` 保留两份原文件摘要。实验没有执行真实账户查询、配对或网络连接，也不验证三秒超时的实际耗时。
