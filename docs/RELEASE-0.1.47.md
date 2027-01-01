# v0.1.47-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续以留存部署源码为主线，补齐真实 Windows 站端配对所需的主机密钥字段，并记录原版管理面板 API 的剩余 HTTP 接线缺口。默认体验包仍保持离线，不连接 SSH、不启动真实 HTTP 管理监听器，也不修改生产主机。

## 本版纳入

- `workspace.BuildPairFile` 和 `compute-station pair --dry-run` 支持可选的 `hostKey` 与 `hostFingerprint`。两者必须同时提供，且必须是规范 Ed25519 SSH 主机公钥及匹配的 `SHA256:` 指纹。
- 主机密钥字段与原始 `workspace_ctl.compute.pair_file`、Windows `compute-station` 的 pinned `known_hosts` 流程对应。仓库只校验调用方提供的材料，不探测或猜测服务器指纹。
- 新增原版管理面板 40 路由的对照审计。桌面 tunnel、RDP tunnel、noVNC tunnel、client-script 和 server-address 五类入口被明确列入 M1，等待真实主机观测后再接入。
- 新增原 Windows live installer 的静态审计，记录管理员、计划任务、ACL、SSH 隧道、占位端点和默认体验包不接入边界。未复制原始可执行脚本。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./pcagent ./workspace ./cmd/compute-station` | 通过 |
| `go vet ./...` | 通过 |
| `python -B scripts/package_windows.py`（包含源码包） | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过，站端测试约 220 秒 |
| `git diff --check` | 通过，仅有 CRLF 转换提示 |

## 仍不能宣称完成

配对材料现在可以携带真实主机的 pinned Ed25519 host key，但默认构造器仍可不提供主机密钥并保持纯离线。live 端口包含真实 SSH 和常驻 worker 代码，本轮没有用它连接服务器、写入私钥或修改生产环境。真实主机配对、撤权、跨机流、原版管理 API 的五类 HTTP 入口、微信登录、外部助手、主机账号/挂载/配额/systemd、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。
`dist/Claude-Study-source.zip` SHA-256: `b35bd5631091faab4fb9fde640e0029010d2edef2f54c9b2f1556e39e8b03b5e`。`dist/Claude-Study-Windows-x64.zip` SHA-256: `ffa1961a17b69fa039e951ed4b50a704826fb1b8a9a559c86244a3efd7832789`。
