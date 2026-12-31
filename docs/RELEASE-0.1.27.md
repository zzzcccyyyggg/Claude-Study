# v0.1.27-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版把算力站配对和虚拟机控制的离线接线整理成一条可复测路径，并把仍需真实环境证明的内容继续保留在 TODO。它仍是离线复原版，不代表真实 SSH、主机登记、微信、助手或虚拟机已经交付。

## 本版纳入

- `compute-gate --pair PAIR_ID --pair-record RECORD.json` 现在按原始 `hello → pair → reply` 顺序处理配对帧。配对记录使用同目录原子改名和消费标记，成功后删除一次性记录，失败时恢复记录，进程异常留下的消费标记会阻止第二个进程复用凭据。
- 配对记录解析拒绝未知字段、重复字段、尾随数据、错误的公钥和不匹配的 pair ID。处理器会串行化一次性消费，避免注入的持久化实现收到并发重复请求。
- `pcagent.BuildPairingBundle` 将 OpenSSH ed25519 材料、一次性 `authorized_keys` 行、精确的 `gate.sock` 路由、公钥指纹和 token 摘要绑定成内存事务。它不写系统文件，不执行 SSH，也不启动 sshd。
- `station.VMUI.HandleContext`、连接设置和维护重置入口会把取消上下文传递给显式设置的 `VMLifecycle`。默认控制器仍保持无副作用的离线行为。
- TODO 顶部增加三区状态总表，明确区分离线能力、已有显式接线和仍需实机证据的事项。

## 已验证

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./cmd/compute-gate ./gate ./pcagent ./station` | 通过局部单测，包含配对文件消费、重复键和并发消费测试 |
| `python -I -B -X utf8 scripts/check.py --quick` | 通过，包含 13 项 Orca 测试、全量 Go 单测和 `go vet` |
| `python -B -X utf8 scripts/three_zones.py --all --json` | 通过，79 组、5,990 次交互、279 个会话 |
| `python scripts/package_windows.py` | 通过，源码包 SHA-256 为 `e52e4e36b8f78e5449890009a0b3f324989e0eb0959988bb43f10a6b3236ed73`，Windows x64 包 SHA-256 为 `9fafb4cb078df988705e5155712239b539916de8db890549a91e8283903cc96d` |
| `python scripts/four_process_smoke.py` | Windows 按设计跳过 POSIX Unix socket 实跑 |

## 仍不能宣称完成

配对帧处理器和文件消费事务仍是离线适配器，不能代替真实 SSH 强制命令、root 登记单元、长期 `authorized_keys`、跨机撤权或非 root 常驻服务。`VMLifecycle` 仍需要真实镜像、hypervisor、桌面连接和失败回退证据。真实微信、外部助手、主机账号与服务、工具链、跨机 8 GiB 传输、日志告警和长期运行继续按 [`TODO.md`](../TODO.md) 的 H/W/A/S/E/O 项验收。
