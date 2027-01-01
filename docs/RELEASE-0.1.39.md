# v0.1.39-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续保持离线复原定位，补上了 `compute-gate` 与 `pc-agent` 之间的跨包 Unix socket 集成证据。真实微信、外部助手、SSH、root、systemd、虚拟机镜像和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- 新增 `pcagent.RunWithDial`，复用正常 `pc-agent` 流生命周期，允许集成适配器显式提供本地传输函数。默认命令仍使用 `Run`，继续执行部署路径、套接字权限和 Unix 对端凭据检查。
- 新增 `pcagent/stream_gate_integration_test.go`，在临时 Unix socket 上同时运行 `gate.Replay.ServeLocal` 和 `stream.pc` 客户端，验证握手、`StreamConnected` 状态、取消传播和网关套接字清理。
- 更新 TODO、项目状态和清晰版说明，明确区分跨包离线集成证据与真实部署身份、SSH 配对、`SO_PEERCRED` 和跨机长连接验收。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./pcagent ./gate` | 通过，包含临时 Unix socket 跨包集成测试 |
| `git diff --check` | 通过 |
| v0.1.38 全量离线基线 | 已在上一版本记录中通过，本版未改变三区业务协议和主机安装逻辑 |

## 仍不能宣称完成

本版没有把注入式集成测试当成真实部署。真实日志汇聚和告警、微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、真实 SSH 配对和撤权、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。`compute-station` 的 `pair` 和 `run` 仍是拒绝边界。
