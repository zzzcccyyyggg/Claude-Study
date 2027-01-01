# Claude-Study · 三区离线复原版

**v0.1.61-offline**　[状态快照](docs/STATUS-SNAPSHOT.md) · [清晰版说明](docs/RECONSTRUCTION-STATUS.md) · [2027-01-01 验证记录](docs/VALIDATION-2027-01-01.md) · [v0.1.61 版本记录](docs/RELEASE-0.1.61.md) · [项目总览](docs/PROJECT-STATUS.md) · [待办清单](TODO.md) · [功能现状](docs/STATUS.md) · [隔离区 workspace-mgr 复原](docs/WORKSPACE-MGR-RECOVERY.md) · [原始部署明文归档](docs/ORIGINAL-DEPLOYMENT-ARCHIVE.md) · [原始二进制清单](docs/ORIGINAL-BINARY-MANIFEST.md) · [电脑端控制 CLI](docs/COMPUTE-STATION-CLI.md) · [微信桥 CLI](docs/WXBRIDGE-CLI.md) · [操作指南](docs/SCENARIOS.md) · [验收步骤](docs/VALIDATION.md)

这套程序把微信通信区、隔离区和算力站放在一起运行。可以从一条模拟私聊开始，让指定工作区把附件交给一台电脑打包，再以原联系人的身份领取 ZIP。文件会实际读写、打包和校验。微信收发与助手答复使用测试输入。

**当前适合本机演示和离线对照。** 真实微信、外部助手、跨机登记和整机安装还不能连续交付。完整范围和证据见[项目总览](docs/PROJECT-STATUS.md)，下一步先做 [P0 实机联调](TODO.md#p0-实机联调)。

## 这版的结论

当前仓库已经形成一套可复测的三区离线复原版。微信通信区、隔离区与助手队列、算力站协议和文件传输可以用合成输入连续跑通，源码、Windows 体验包、Linux 主机目录安装演练和验收脚本都在仓库中。主机命令有显式目标根计划和可注入回滚执行器，VM 有固定 `virsh` 生命周期适配器，工具链有私有根、`tar.gz`/`zip`/`tar.xz` 安全解包和原子替换边界，微信桌面有可注入的 X11 鼠标、键盘和剪贴板命令适配层，`pc-agent` 还有本地部署身份及 SSH 配对材料预检。 固定任务的大文件读取会在每个 64 KiB 边界检查取消，避免取消后继续扫描整份输入。站端还提供固定无网络 QEMU 命令构造器和带超时的已准备客机运行入口，仍不负责生成镜像或接入真实 VM 管理。 电脑端控制面已加入 `compute-station.exe`，可离线维护暂停、停止和 MCP 工具授权状态。

这仍然不是可以直接交付给真实用户的安装包。真实微信桌面、外部助手、跨机配对、系统账号与服务、真实内置虚拟机、外部工具链和 Windows 安装生命周期都列在 [TODO.md](TODO.md) 中，未用离线回放代替实机证据。`pc script`、`compute-station pair --dry-run` 和 `InspectAgentTree` 都是离线接线，分别不开放通用 Shell、不发起 SSH、也不执行安装或命令。完整原始 Windows 端另有显式的 [`compute-station-live`](docs/COMPUTE-STATION-LIVE.md) 端口，默认不会被体验包启动。

## 打开本机面板

- **已有 Windows x64 体验包**　解压后双击 `demo.cmd`。想下次继续，改用 `resume.cmd`。记录以明文保存在 `%LOCALAPPDATA%\Claude-Study-Session`，请使用测试数据。
- **从源码启动**　在仓库根目录用 Go 1.26 或更高版本运行下面的命令。

```sh
go run ./cmd/station -offline-panel demo
```

打开终端显示的本机地址，选择「自检」，再试「打包示例文件」。下载 ZIP 检查内容，点击「模拟确认」，核实原会话已收到回执。按 Ctrl+C 结束临时面板。[保留会话、空白建区和五点校准](docs/SCENARIOS.md#打开本机面板)

## 三个区域如何协作

```mermaid
flowchart LR
    W["微信通信区"] -->|核对联系人、合并附件| I["隔离区与助手队列"]
    I -->|选站、提交任务| S["算力站"]
    S -->|返回文件与任务状态| I
    I -->|原会话领取和确认| W
```

| 区域 | 当前可以验证 | 代码和对照 |
| --- | --- | --- |
| 微信通信区 | 合成消息和截图、私聊与群聊、名单、去重、附件和投递重试 | [wxbridge](wxbridge/) · [接收与投递](docs/WXBRIDGE.md) |
| 隔离区 | 分区配属、资源分配、会话排队、重启恢复、文件权限 | [workspace](workspace/) · [orca](orca/) · [文件传输](xfer/) · [Linux 客机安装](docs/HOST-INSTALL.md) |
| 算力站 | 本机配对与选站、固定任务、分块续传、回执与撤权。Linux 用户端还提供 [`pc`](docs/PC-CLI.md) 命令，并校验工具链终态回执的任务编号 | [compute-gate](cmd/compute-gate/) · [pc-agent](cmd/pc-agent/) · [station](cmd/station/) · [vm-agent](cmd/vm-agent/) |

[完整调用关系](docs/SCENARIOS.md#三个区域如何协作) · [站端四个程序](docs/ARCHITECTURE.md) · [跟踪一条消息](docs/ZONES.md) · [项目总览](docs/PROJECT-STATUS.md)

## 运行联调

在 Windows x64 或 Linux amd64 上准备 Go 1.26+ 和 Python 3.10+，在仓库根目录按需选择。Go 依赖已随源码提供。

| 目的 | 命令 | 预期结果 |
| --- | --- | --- |
| 验证基础流程 | `python scripts/three_zones.py` | 9 组，799 次交互，47 个会话 |
| 跑完整的离线联调 | `python scripts/three_zones.py --all` | 79 组，5,990 次交互，279 个外层会话 |
| 单独检查隔离区安装清单 | `python scripts/host_install.py` | 4 次预览，2 个工作区、2 个通信区、10 个身份 |
| 检查源码和跨平台构建 | `python scripts/check.py` | 单元测试、静态检查、Windows x64 与 Linux amd64 / arm64 构建 |
| 检查算力站跨进程接线 | `python scripts/four_process_smoke.py` | POSIX 上临时启动 `compute-gate`、`station`、`vm-agent` 并核对状态与查单。Windows 会明确跳过 |

[79 组场景与单项命令](docs/SCENARIOS.md#运行联调) · [完整复测说明](docs/VALIDATION.md) · [客机文件系统核验](docs/HOST-INSTALL.md)

## 如何看待覆盖范围

[隔离区与通信区](docs/ZONE-COVERAGE.md#按原模块盘点)共 82 个模块，34 个已对照主要离线规则，48 个部分覆盖。[算力站](docs/COVERAGE.md)另列 20 个一级命令、34 项固定任务、18 条设置路径。部分只验证了参数、状态或模拟回执，不能由此计算整套产品的完成率。

本版新增独立 Linux 目录的安装与核验，能检查账号文件、属主、共享权限和内容漂移。Windows 支持预览。安装演练单独计数。升级、卸载、真实桌面和跨机运行的验收条件见 [TODO](TODO.md)。

### 打包到另一台 Windows 电脑

运行 `python scripts/package_windows.py`，在 `dist/` 取得源码包、Windows x64 体验包和两份 SHA-256 校验文件。体验包只需解压，无需安装 Go 或 Python。程序未签名，仅供本机离线测试。[各个启动脚本的用途](docs/SCENARIOS.md#打包到另一台-windows-电脑)

本仓库在 `main` 维护独立重写的代码与合成样例。原始部署、反汇编文件、原版安装包、模型、聊天记录和凭据保留在仓库外。
