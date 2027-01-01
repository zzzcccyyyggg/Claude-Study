# v0.1.49-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版补充 `vm-agent` 代理调用链审计。IDA 证据确认了 `StartProxy`、`proxyRequest`、`proxyTarget`、`tunnel` 和 `streamTCP` 的存在与调用关系，但没有足够的目标策略、端口范围、超时、撤权和空闲回收证据支持安全的 live 转发实现。因此本版只记录边界，不创建网络连接。

## 本版纳入

- 新增 `docs/VM-AGENT-PROXY-AUDIT.md`，记录代理调用链、IDA 材料哈希和当前源码缺口。
- 明确拒绝把任意 `host:port` 转发接入默认离线入口，避免从二进制符号推断出未验证的内网能力。
- v0.1.48 的 `compute-gate` SSH 公钥认证判定和 `vm-agent` 固定离线执行环境继续有效。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./gate ./vmagent ./cmd/vm-agent ./vmproto` | 通过 |
| `go vet ./...` | 通过 |
| `git diff --check` | 通过 |
| v0.1.48 Windows x64/source packages | 已生成，代理审计只新增文档 |

## 仍不能宣称完成

代理 live 转发仍未接入，真实主机配对、跨机流、微信、外部助手、主机服务、VM 桌面、HTTP 隧道入口、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。之前对服务器的 SSH 尝试在 banner 阶段被远端关闭，没有读取或修改远端内容。
