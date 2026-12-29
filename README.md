# Claude-Study · 算力站离线复原

将一次算力任务从工作区提交到电脑端，再把结果带回工作区。仓库收录 `compute-gate`、`pc-agent`、`station` 和 `vm-agent` 四个程序的 Go 实现、协议、测试与离线演示。

**从这里开始**　[运行演示](#运行演示) · [按请求读源码](docs/ARCHITECTURE.md) · [逐项功能对照](docs/COVERAGE.md) · [复测与证据](docs/VALIDATION.md)

代码依据部署样本、公开项目、Windows 站端与内置 VM 的可观察行为重写。适合本机研究、协议联调和回归测试。当前没有接入生产配对、系统服务、任意命令执行或真实跨机转发。

## 运行演示

需要 Go 1.26 或更高版本、Python 3.10 或更高版本。两个工具都应在 PATH 中。Go 模块和脚本只依赖标准库。

```sh
git clone https://github.com/zzzcccyyyggg/Claude-Study.git
cd Claude-Study
python scripts/demo.py
```

Linux 上若 Python 命令名为 `python3`，把下文的 `python` 换成 `python3`。脚本会编译本机站端，通过匿名管道上传 44 字节的中文样本，核对 SHA-256，提交 ZIP 打包任务，下载压缩包并逐字节比对内容。成功后显示 `Demo passed. Temporary files removed.`。全程使用临时目录，无需账号、服务器或模型。

| 目标 | 在仓库根目录执行 |
| --- | --- |
| 只跑 Go 测试 | `go test -count=1 ./...` |
| 格式、测试和静态检查 | `python scripts/check.py --quick` |
| 再检查 Windows x64 和 Linux 两种架构的构建 | `python scripts/check.py` |
| 回放电脑端设置请求 | `go run ./cmd/station -offline-ui` |
| 生成源码 ZIP 和 SHA-256 文件 | `python scripts/package_source.py` |

设置回放启动后，每次输入一行 JSON。下面三行依次查看初始状态、模拟开机和关机。详细步骤见[复测说明](docs/VALIDATION.md)。

```jsonl
{"method":"GET","path":"/api/state"}
{"method":"POST","path":"/api/vm/start","body":{}}
{"method":"POST","path":"/api/vm/stop","body":{}}
```

## 四个程序如何协作

```mermaid
flowchart LR
    C["工作区客户端"] -->|请求| G["compute-gate"]
    A["pc-agent"] <-->|本地流与重连| G
    G <-->|策略、任务、状态| S["station"]
    S --> F["共享目录与固定任务"]
    S <-->|控制流与文件流| V["vm-agent"]
    V --> D["项目目录与任务日志"]
```

| 入口 | 主要职责 | 适合先看的代码 |
| --- | --- | --- |
| [compute-gate](cmd/compute-gate/main.go) | 工作区请求、能力协商、策略和传输 | [策略生效顺序](gate/policy_delivery.go) · [项目同步](gate/sync.go) |
| [pc-agent](cmd/pc-agent/main_linux.go) | Linux 本地会话、进程锁、断线恢复 | [会话维持](pcagent/keeper.go) · [对端校验](pcagent/status_linux.go) |
| [station](cmd/station/main.go) | 任务分派、站点状态、共享目录和虚拟机生命周期 | [路由](cmd/station/native.go) · [文件传输](cmd/station/copies.go) · [设置回放](cmd/station/ui.go) |
| [vm-agent](cmd/vm-agent/main.go) | VM 会话、项目落盘、任务和输出 | [会话](vmagent/guest_session.go) · [文件流](vmagent/guest_file_stream.go) · [项目变更](vmagent/project_changes.go) |

## 复原进度

| 样本范围 | 已核对的行为 | 仍待核对 |
| --- | --- | --- |
| 20 个一级命令 | 每个命令至少一条成功路径 | 各命令的全部参数组合和错误分支 |
| 34 项固定任务 | 31 项在原版客户端验收中至少一次成功，包含可选本地工具 | 图片超分辨率、OCR 和语音转录缺完整模型或引擎验证 |
| 18 条设置页路径 | 13 条有成功回放，含电源、资源、工具和工作盘状态 | 配对、更新检查、更新安装、本地包导入、桌面查看器 |
| VM 文件 | 两端独立目录，跨进程放入与取回、校验、重名、取消、拒绝后恢复 | 真实设备传输层、8 GiB 实物和断电恢复 |

这些数字描述本地留存样本的测试范围。仓库默认演示只需要标准库。需要原版客户端、客机镜像和固定 Windows 工具的测试另列在[验证记录](docs/VALIDATION.md)。协议类型与布局可逐项查验，现场演示或单个用例通过均无法证明原始源码逐行一致。

## 维护约定

以 `main` 为维护分支。新补的行为请带上可独立运行的测试，并在[功能对照](docs/COVERAGE.md)记录成功条件和已知差异。私有部署、录音、身份配置、原版程序、模型和反汇编数据库保留在本地。仓库只收录复原实现、必要的协议与版本元数据、合成测试和说明。
