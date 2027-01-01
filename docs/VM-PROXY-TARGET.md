# VM 代理的 HTTP 目标与共享出站检查

[请求解析](../vmagent/proxy_http_target.go) · [共享策略](../policy/egress.go) · [请求测试](../vmagent/proxy_http_target_test.go) · [策略测试](../policy/egress_test.go)

普通 HTTP 请求用 `URL.Host` 生成目标。路径和查询串留在请求中，目标只含主机和端口。大写 `CONNECT` 直接读取请求行的 `RequestURI`，必须带端口。两条路径都调用共享策略。成功仅表示通过目标检查，站端授权、监听和转发仍由上层独立控制。

## 请求字段的证据

留存样本 `vm-agent-installed.elf` 的 SHA-256 为 `187ec6eb33b6f85371c5b75d4effefee4e0ea1a1beda59c2091c8b84f25485f0`。下表使用该 Linux amd64 样本的虚拟地址。构建信息为 Go 1.26.11，字段位置来自 ELF 内的 Go 类型表。核对只读取了本地文件，未运行样本。

| 类型表地址 | 结构 | 本次核对的字段偏移 |
| --- | --- | --- |
| `0x843c00` | `http.Request` | `Method +0x00`、`URL +0x10`、`Host +0x80`、`RequestURI +0xc0` |
| `0x8360c0` | `url.URL` | `Scheme +0x00`、`Opaque +0x10`、`User +0x20`、`Host +0x28`、`Path +0x38`、`Fragment +0x48`、`RawQuery +0x58` |

Go 字符串长度位于该字段起点后 8 字节。普通分支检查 `+0x50`，对应 `Fragment` 的长度。`RawQuery` 的长度位于 `+0x60`，这条检查路径没有读取它。这个区别纠正了先前对查询串的判断。

| 指令位置 | 观察结果 |
| --- | --- |
| `0x71c412–0x71c446` | 比较 7 个字节的 `CONNECT`，命中后取请求的 `+0xc0/+0xc8`。不从 `Host` 补全，也不添加默认端口 |
| `0x71c44b–0x71c480` | 普通请求要求 `Scheme == "http"`、`Host` 非空、`User == nil`、`Opaque` 和 `Fragment` 为空 |
| `0x71c4b4–0x71c526` | 主机不含冒号或首尾为一对方括号时，普通请求追加 `:80`。接下来还要校验完整的主机与端口 |
| `0x71c52b–0x71c54f` | 两个分支都拼接 `egress:`，调用 `policy.ParseEgressTarget` |
| `0x71c5ce–0x71c5d6`、`0x71c7a8–0x71c800` | 调用方先检查错误。用 `errors.Is` 匹配拒绝错误时返回 HTTP 403，其余目标解析错误返回 400 |

复原接口 `ParseHTTPProxyTarget` 保留空请求和空 URL 检查。即使样本在策略失败时仍可能同时返回字符串和错误，复原接口遇到任何错误都返回空目标。`connect` 只标识方法。该函数不改写请求，也不生成 HTTP 响应。

## 共享策略的证据

| 指令或数据位置 | 观察结果 |
| --- | --- |
| `0x6e3080–0x6e32ba` | 前缀后的内容最长 260 字节。`net.SplitHostPort` 拆分后，按 `net.JoinHostPort` 的格式重组必须逐字节一致。端口转成整数再转回十进制时也必须一致，范围为 1 到 65535 |
| `0x6e3340–0x6e3620` | 优先识别 IP 字面量。域名去掉一个可选末尾点后最长 253 字节，至少有两个标签。每个标签长 1 到 63 字节，只能含 ASCII 字母、数字和非首尾的连字符 |
| `0x6e3620–0x6e3727` | 转小写后检查末标签，拒绝全十进制数字、`0x` 和带该前缀的全十六进制数字 |
| `0x6e2fc0`、`0x8845e0`、`0x8780a8` | 初始化表含 28 个域名后缀。逐项核对了字符串、顺序及对应的 28 个值，所有值均为 1 |
| `0x6e373e–0x6e37e8` | 先检查独立的 `-aiplatform.googleapis.com` 后缀，再按完整域名和逐级父域名查表。命中即拒绝 |
| `0x6e2960–0x6e2e80`、`0x6e38e0–0x6e3aa0` | 拒绝无效地址和带区域标识的地址。IPv4 映射地址按 IPv4 处理。要求全局单播、非私有，IPv6 须位于 `2000::/3` 内。随后逐项检查 15 个拒绝前缀 |

代码还保留了已有的回环、链路本地、未指定和组播地址检查，以及 `127.0.0.0/8`、`169.254.0.0/16`、`224.0.0.0/4` 三个显式拒绝前缀。域名和 IP 的拒绝可统一用 `errors.Is(err, policy.ErrBlockedEgress)` 判断，也可分别检查 `ErrBlockedEgressName` 和 `ErrBlockedEgressIP`。格式错误与策略拒绝分开处理。

## 离线验证

在仓库根目录运行下列定向测试。HTTP 请求由内存中的请求行或结构体构造。PC 端测试注入模拟解析器和拨号函数，网关测试只解析合成授权记录。未查询 DNS、监听端口、连接外部服务或转发请求。

```powershell
$env:GOPROXY = 'off'
$env:GOTOOLCHAIN = 'local'
go test -count=3 -shuffle=on -run '^Test(ParseHTTPProxyTarget|ProxyTarget|ParseEgressTarget|CheckIP|CheckName|DialEgressWith|AuthenticateComputeKey|AuthField)' ./policy ./vmagent ./pcagent ./gate
go vet ./policy ./vmagent ./pcagent ./gate
```

Windows 和一次性 Linux amd64 客机各通过 18 个顶层用例的三轮测试。Linux 客机使用 `-nic none`，仅有 `lo` 接口，以 UID 1000 运行四个复原包的测试程序。客机中 `policy`、`vmagent`、`pcagent`、`gate` 分别通过 18、12、15、9 次，未跳过用例，客机与 QEMU 均以 0 退出。两个平台的四包 `go vet` 均通过。
