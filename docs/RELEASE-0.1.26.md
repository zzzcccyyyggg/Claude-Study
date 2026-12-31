# v0.1.26-offline 版本记录

[返回首页](../README.md) · [状态快照](STATUS-SNAPSHOT.md) · [项目总览](PROJECT-STATUS.md) · [待办清单](../TODO.md) · [验证方法](VALIDATION.md)

本版把前一版的长篇说明整理成状态快照，并继续补上三个明确的离线接线边界。它仍然是离线复原版，不代表真实微信、真实助手、真实 SSH 或真实 VM 已经交付。

## 本版纳入

- `gate.PairFrameHandler` 按原始自检顺序处理 `hello → pair → reply`，验证 station 角色、版本、严格 JSON、公钥类型、指纹、过期、错误 key 和一次性消费。消费动作只能由调用方注入，内存 store 仅用于测试，不写 `authorized_keys`、不启动 sshd、不联网。
- `workspace-ctl --apply-target ROOT -- CMD` 和 `--target-root ROOT --apply CMD` 提供显式 Linux 主机 runner 入口。`LinuxStepRunner` 只执行固定绝对 argv 的只读检查，账号、systemd、挂载、配额和网络步骤固定返回不支持。默认 `--offline`、`--plan` 和 `--observe` 行为保持无副作用。
- `station.Power` 增加可选 `VMLifecycle` 接线。只有调用方显式设置目标虚拟机和生命周期实现时，`EnsureContext`、`StopContext`、`ManualContext`、`SyncVMContext` 才会调用已有的固定 `virsh` runner。默认面板和离线回放不接触 hypervisor。
- 新增 [`docs/STATUS-SNAPSHOT.md`](STATUS-SNAPSHOT.md) 和 TODO 顶部未完成总表，把“可离线复测”“已有显式接线”“仍需实机证明”分开。

## 验收

| 检查 | 结果 |
| --- | --- |
| `go test -count=1 ./gate ./station ./internal/hostinstall ./cmd/workspace-ctl` | 通过 |
| `python -I -B -X utf8 scripts/check.py --quick` | 当前提交通过，包含 Go 单测和 `go vet` |
| `python -B -X utf8 scripts/three_zones.py --all --json` | 当前提交通过，79 组、5,990 次交互、279 个会话 |
| 断网 Linux 独立目录验收 | 已有私有安装、权限、升级回退和卸载报告 |
| POSIX 四进程接线 | Windows 按设计跳过 Unix socket 实跑 |

## 仍不能宣称完成

本版没有把主机 runner 当成真实安装，没有把配对帧 handler 当成真实 SSH，也没有把 `VMLifecycle` 当成真实 VM 生命周期。真实账号、systemd、网络、微信、外部助手、跨机配对、VM 镜像、桌面、工具链、8 GiB 往返、日志告警和长期运行仍按 [`TODO.md`](../TODO.md) 的 H/W/A/S/E/O 项验收。
