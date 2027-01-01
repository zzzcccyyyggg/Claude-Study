# v0.1.44-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版继续保持离线复原定位，补上通信区本地控制入口、算力配对材料构造和 Windows 控制状态的跨平台原子替换。真实微信、外部助手、SSH、root、systemd、虚拟机镜像和跨机运行仍按 TODO 中的实机事项追踪。

## 本版纳入

- 新增 `cmd/wxbridge` 离线 CLI，覆盖 `version`、`status`、`pause`、`watch --once`、`diag`、`calibrate` 和 `worktree`。状态通过受保护的 `wxbridge.Store` 保存，控制关闭文件、暂停语义、一次性看守状态和 `diag.json` 诊断选择均有测试。校准输入必须是受限的普通绝对文件，拒绝符号链接、非规范路径和超过 1 MiB 的内容。
- 新增 `workspace.BuildPairFile` 纯内存 API，按原版格式生成 Ed25519 OpenSSH 私钥、公钥、指纹、一次性 `authorized_keys` 行和 `DeploymentIdentity`。它不写私钥、不修改工作区状态、不消费待配对记录，也不连接 SSH。
- `compute-station` 在 Windows 上使用 `MoveFileExW(REPLACE_EXISTING|WRITE_THROUGH)` 替换已有 `control.json`，连续 `pause`、`resume`、`stop` 写入不会依赖 Unix 的 rename 覆盖语义。
- 既有 `pc` 回复编号校验、`vm-agent` 公共入口 context 归一化和普通请求零编号拒绝继续保留。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./cmd/wxbridge ./wxbridge ./workspace ./pcagent ./cmd/compute-station` | 通过 |
| `go test -count=1 -p 1 ./...` | 通过 |
| `go vet ./...` | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过 |
| Windows amd64 `go test -c ./cmd/compute-station` | 通过 |
| `git diff --check` | 通过 |

## 仍不能宣称完成

本版没有把离线 CLI 或内存配对材料当成真实部署。真实微信登录与窗口识别、外部助手会话、主机账号/挂载/配额/systemd、真实 SSH 主机密钥校验与撤权、VM 镜像与桌面、跨机大文件恢复、arm64 和 Windows 安装生命周期仍未完成实机验收。`compute-station pair/run` 仍拒绝真实 SSH 和常驻 worker，`wxbridge` 也不会启动真实微信或 X11。
