# 工作区准备与智能体维护

所有操作都在 `workspace.Manager` 的内存里完成。只接收合成状态，不访问机器上的账号、网络、包管理器、服务或安装文件。

## 从分配到准备

```go
m := workspace.New()
w, err := m.Allocate(workspace.CreateRequest{})
if err != nil { panic(err) }
if err = m.Provision(w.ID); err != nil { panic(err) }

setup, err := m.Setup(w.ID, workspace.SetupInput{ExitCode: 103})
if err != nil { panic(err) }
fmt.Println(setup.State, setup.SetupMissing) // stopped [codex claude]

job, err := m.Agent(w.ID, "install", "codex", workspace.SetupInput{
    CheckedAt: 123,
    Latest: map[string]string{"codex": "1.2.3"},
})
if err != nil { panic(err) }
fmt.Println(job.SetupMissing) // [claude]
```

`Create` 合并分配和预配。预配完成后 `setupVersion` 为 0，调用 `Setup` 才会记录环境准备结果。已有管理器的启动规则保持不变。`SetupStatus(id)` 在工作区记录上补充 `setupVersion`、`setupMissing`、`agents`、`agentsBroken` 和 `failedStep`。返回值与内部状态相互独立。

| 操作 | 允许条件 | 成功后 |
| --- | --- | --- |
| `Setup(id, q)` | 已预配，状态为 `stopped` 或 `failed` | 经 `provisioning` 回到 `stopped`，写入版本 1 和缺失项。通讯区可以准备环境，不安装智能体。 |
| `RepairAgents(id, q)` | 已准备的工作区，运行中或已停止 | 只修复 `broken` 项，保留主动卸载的 `absent` 项，按本次退出码替换缺失清单。 |
| `Agent(id, "check", "all", q)` | 同上 | 刷新显式提供的版本观测，保留缺失清单。 |
| `Agent(id, action, name, q)` | 同上，动作限 `install`、`update`、`uninstall` | 只改变指定智能体，成功后将它从缺失清单移除。安装和更新共用目标版本规则。 |

`SetupMissing(code)` 解码一次性任务的退出码。0 代表成功。部分失败为 100 加各项之和，Codex、Claude、Grok 和 Antigravity 分别占 1、2、4 和 16。8 为旧版保留位。单独的 100、含保留位及范围外的值均判为失败。部分失败只适用于整套准备及修复。单个智能体操作要求退出码为 0。

## 合成输入与重试

`SetupInput{}` 表示前置条件正常且任务成功。可选字段用于重现以下情形。

- `osFailed`、`firewallFailed`、`noSetupUnit`、`hostPackages`、`commPackages` 用于前置检查。软件包清单沿用离线包检查规则，省略表示准备就绪。前置失败不改工作区状态。
- `networkFailed`、`isolationFailed`、`egressUnhealthy`、`startFailed`、`resultMissing`、`exitCode` 用于模拟任务执行。整套准备进入 `provisioning` 后失败会记录 `failed` 与失败步骤，保留上一次成功的版本和缺失清单。可重新调用 `Setup`。尚未完成出口设置的记录仍会阻止准备。
- `unitConflict` 模拟智能体服务定义冲突。智能体维护不改变工作区生命周期，只有在工作区已停止时才检查网络与隔离。`SetupError` 带有固定的 `code`、`step`、`message`。
- `npmBusy` 模拟其他安装操作尚未结束。整套准备跳过 npm 项并记录不能用的项。需要 npm 的修复或单项操作返回忙碌。原生 Antigravity 和检查版本不依赖这把锁。
- `checkedAt` 是显式提供的正整数时间戳，`latest` 为合成的版本映射。只有符合格式的版本号才显示。`checkFailed` 会使单独的版本检查失败，安装后的附带检查失败则不撤销已完成的操作。没有实际版本观测时，版本可以为空。

## 重放已有环境

安装时遗漏的项目和后来损坏的项目分别存放。可以通过以下方式构造一个已有环境，未列出的智能体按 `absent` 处理。

```go
err = m.SetAgentSnapshot(w.ID, workspace.AgentSnapshot{
    SetupVersion: 1,
    SetupMissing: []string{"grok"},
    Agents: []workspace.AgentStatus{
        {ID: "codex", State: "broken"},
        {ID: "claude", State: "ok"},
    },
})
if err != nil { panic(err) }
fixed, err := m.RepairAgents(w.ID, workspace.SetupInput{})
if err != nil { panic(err) }
fmt.Println(fixed.Agents[0].State, fixed.Agents[2].State) // ok absent
```

`SetAgentSnapshot` 原子替换一套合成观测，重复、未知或非法项目会使整次替换失败。`Unreadable` 表示无法取得现场清单，状态接口返回空列表。通讯区、环境未准备以及已销毁的记录也不报告智能体。状态跟随本次分配，编号复用不会继承上一套环境。

## 可验证范围

`go test -count=1 ./workspace -run '^TestSetup'` 覆盖准备、重试、通讯区、并发维护、卸载和编号复用。离线对照通过原版控制函数及合成任务回执检查控制分支。文件属主、链接、程序大小和真实安装器的内部行为均不在此层验证范围内，程序是否可用由合成快照给出。
