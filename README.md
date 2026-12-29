# Claude-Study · 隔离区、微信通信区与算力站

从一条带附件的微信消息开始，跟踪它如何进入指定工作区，交给选定的电脑处理，再把结果交还给原会话。这个仓库集中维护三个区域的 Go 实现、接口、合成测试和验证记录。

**[运行完整示例](#运行完整示例) · [逐步看消息和回执](docs/ZONES.md) · [分区覆盖](docs/ZONE-COVERAGE.md) · [站端功能表](docs/COVERAGE.md) · [验证记录](docs/VALIDATION.md)**

本项目依据留存部署、公开参考实现和二进制行为独立重写。当前可在本机运行三部分的离线组合。微信收发使用合成事件，隔离区用内存状态和临时目录模拟，助手决策由测试输入给出。算力站会实际处理测试文件。真实账号、宿主机隔离、线上模型会话、跨机配对和生产安装仍有缺口。

## 运行完整示例

准备 Go 1.26+ 和 Python 3.10+，确认两者都在 PATH 中。默认示例只用标准库。Linux 可将 `python` 换成 `python3`。

```sh
git clone https://github.com/zzzcccyyyggg/Claude-Study.git
cd Claude-Study
python scripts/zones.py
```

示例将两个附件和一条说明合并，切到第二台算力站打包，校验断开与恢复后的行为。ZIP 先显示领取提示。群聊无法领取，原私聊发出 `/取 文件名` 后可以取回文件。脚本核对压缩包中每个文件的字节，再单独确认群聊回复。退出时清理临时目录。

## 三个区域如何协作

```mermaid
flowchart LR
    M["私聊 / 群聊事件"] --> W["微信通信区 · wxbridge"]
    W -->|核对联系人与工作区| R["工作区管理 · workspace"]
    R --> Q["隔离区 · Orca 会话队列"]
    Q --> D{"工作区决定"}
    D -->|文字回复| B["发件箱与回执"]
    D -->|固定任务| G["站点选择 · compute-gate"]
    G <--> S["电脑端 · station"]
    S --> T["临时文件与固定任务"]
    S -.独立的 VM 通道.-> V["vm-agent"]
    T --> B
    B -->|原会话与文件领取| W
```

| 读代码的顺序 | 能看到的行为 | 入口 |
| --- | --- | --- |
| 1. 管理两个分区 | 工作区分配、通信区绑定、联系人、配对、站点与撤权 | [工作区](docs/WORKSPACE.md) · [管理操作](docs/CONTROL.md) |
| 2. 接收微信事件 | 辨别方向、群内提及、附件合并、识别结果复核、去重 | [微信通信](docs/WXBRIDGE.md) |
| 3. 在隔离区处理 | 私聊与群聊使用不同会话，排队、重试、中断和恢复后确认 | [Orca](docs/ORCA.md) · [联调入口](cmd/station/zones.go) |
| 4. 选择电脑并执行 | 策略判断、上传、排队、等待和下载结果 | [站端接入](cmd/station/zones_station.go) · [四个程序](docs/ARCHITECTURE.md) |
| 5. 交付结果 | 文件稳定检查、外发规则、按会话领取和回执 | [领取](cmd/station/zones_files.go) · [检查](wxbridge/outbound.go) |

三部分联调使用进程内管道连接网关和站端。独立的跨进程测试覆盖 [compute-gate](cmd/compute-gate/main.go)、[pc-agent](cmd/pc-agent/main_linux.go)、[station](cmd/station/main.go) 和 [vm-agent](cmd/vm-agent/main.go)。两种测试的入口和范围见[验证记录](docs/VALIDATION.md)。

## 常用命令

| 目的 | 仓库根目录下的命令 |
| --- | --- |
| 完整的离线消息与文件往返 | `python scripts/zones.py` |
| 手工逐行输入 JSON 事件 | `go run ./cmd/station -offline-zones` |
| 单测电脑端的文件传输与打包 | `python scripts/demo.py` |
| 站端设置请求回放 | `go run ./cmd/station -offline-ui` |
| 测试、格式与静态检查 | `python scripts/check.py --quick` |
| 额外构建 Windows x64 与 Linux 两种架构 | `python scripts/check.py` |
| 在 `dist/` 下生成可重复打包的源码 ZIP 与 SHA-256 | `python scripts/package_source.py` |

## 如何理解验证结果

- 目前对照的 20 个 `pc` 一级命令、34 项固定任务均已在本机原版客户端验收中至少成功一次。18 条电脑端设置路径在离线回放中均收到过成功响应。详细条件见[逐项对照](docs/COVERAGE.md)。
- 这些数字只统计对应样本和接口。原版管理面板、运行服务与真实客户端的覆盖范围单列在[分区覆盖表](docs/ZONE-COVERAGE.md)。源码级等价和整套生产部署尚未验证。
- 本仓库以 `main` 为维护分支。新增逻辑请附带可重复执行的合成测试。原始部署、反汇编文件、安装包、工具和模型、聊天数据与凭据保留在仓库之外。
