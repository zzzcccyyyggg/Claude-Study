# 工作区命令的参数解析

[解析器](../workspace/cli.go) · [公开测试](../workspace/cli_test.go) · [管理操作](CONTROL.md) · [工作区状态模型](WORKSPACE.md)

`workspace.ParseCommand(argv []string) (workspace.Command, error)` 接收已经分好的参数。第一个元素是子命令，省略程序名称。大小写、参数位置和数目均须匹配。解析器只判断语法并返回字段，不读取标准输入、文件、环境或账户，也不会运行收到的命令。

```go
cmd, err := workspace.ParseCommand([]string{"compute", "status", "ws02"})
// err 为 nil，cmd.Name 为 compute，cmd.Option 为 status，cmd.ID 为 ws02。
```

| 参数数组示例 | 成功时填写的字段 |
|---|---|
| `["host-status"]` | Name |
| `["fw-compat"]` | Name |
| `["status", "ws01"]` | Name、ID |
| `["set-port", "ws01", "7768"]` | Name、ID、Port。Port 是整数 |
| `["set-component", "ws02", "wxbridge", "off"]` | Name、ID、Component、Option |
| `["wxbridge-mode", "ws02", "manual"]` | Name、ID、Option |
| `["agent", "ws01", "check", "all"]` | Name、ID、Option、Component |
| `["orcalink", "pair", "ws02"]` | Name、Option、ID |
| `["orca-runtime", "status"]` | Name、Option |
| `["mihomo", "list"]` | Name、Option |

## 约束

- 40 个子命令中，8 个不接参数，21 个只接编号，另外 11 个按各自的格式验证。未使用的字符串为空，未使用的端口为 0。请求正文不在参数数组内。
- 编号固定为 `ws01` 至 `ws08`。端口只接受四位 ASCII 数字，范围为 6768–6775、7768–7775、8768–8775、9768–9775。实际端口组和占用状态由调用方判断。
- `agent` 的版本检查只支持 `check` 和 `all` 组合。其余操作指定单个智能体。`set-component` 的开关为 `on` 或 `off`。`orcalink` 和 `filelink` 只接动作与通讯区编号。目标工作区由已有配属决定。
- 先检查参数个数和固定选项，再核对编号，最后检查端口。错误返回零值 `Command` 和 `*workspace.UsageError`。错误的 `Code` 为 2，`Step` 为“参数校验”，`Message` 取固定文案。调用方可用 `errors.Is(err, workspace.ErrInvalid)` 判断。
- 特殊维护词也按字面参与语法验证。通过校验只表示格式可识别。运行时可用的操作、权限与状态转换须单独判断。

## 独立 `workspace-ctl` 离线计划入口

仓库现在提供 `cmd/workspace-ctl` 作为独立的离线计划入口。它要求显式传入 `--offline`，只调用 `workspace.ParseCommand`，输出一行 JSON 计划，不读取主机状态、不读标准输入、不调用 systemd，也不产生文件、网络、账号或挂载变化。

```powershell
go run ./cmd/workspace-ctl --offline compute status ws02
```

成功回执会标记 `mode: "offline-plan"`、`execution: "not-executed"`、`hostEffects: "none"`、`requiresRoot: true` 和 `requiresHostState: true`。这表示原版操作需要特权主机环境，当前入口只完成参数解析和边界说明。省略 `--offline` 会返回固定的入口边界错误。

这个入口不能代替原始部署中的 root、systemd、网络命名空间、账号和挂载操作。真实主机控制仍按 [`TODO.md` 的 S7](../TODO.md#s7-原版命令边界与主机控制入口) 进行实机验收。

## 显式目标根的固定执行计划

`workspace-ctl --plan-target ABSOLUTE_ROOT [--] COMMAND ...` 会把同一套工作区命令映射成主机生命周期步骤。也可写成 `workspace-ctl --target-root ABSOLUTE_ROOT --plan COMMAND ...`。它只生成 JSON 计划，不要求目标目录已经存在，不创建目录，也不调用 root、systemd、账号、网络或挂载操作。`--` 可用于清楚分隔计划选项与工作区子命令。

```powershell
go run ./cmd/workspace-ctl --plan-target C:\\lab\\host-root -- set-port ws02 7768
```

成功回执会标记 `mode: "offline-target-plan"`、`execution: "not-executed"`、`hostEffects: "none"`，并在 `plan.steps` 中列出固定步骤。目标根必须是明确的绝对路径，路径规范和工作区命令仍按同一解析器校验。这个入口只为后续真实平台 runner 提供可审计计划，不能当作安装或服务已完成。

## 显式根目录的只读观察

`workspace-ctl --observe ABSOLUTE_ROOT` 只读取调用方指定的根目录，并将可见的 `/etc`、`/proc`、`/run` 和固定软件路径整理成 `HostStatusReport`。它不会默认读取当前电脑的 `/`，不会跟随根目录下的 symlink，不会执行命令，不会调用 systemd，也不会修改账号、网络、挂载或文件。缺失文件会作为未通过的观察项返回，不能把观察结果当成服务已启动或权限已配置。

```powershell
go run ./cmd/workspace-ctl --observe C:\\lab\\host-root
```

该入口适合对断网导出的主机根目录做只读检查，也可在专用 Linux 测试机上显式指定 `/`。路径和文件内容不回写 JSON，主机状态文件、服务管理和运行时账号仍需按 [`TODO.md` 的 H1、H2、H3、H4](../TODO.md#p0-实机联调) 进行实机验收。

## 从解析到离线处理

站端的 [`admin` 分派器](../cmd/station/zones_admin.go)为 **40/40 个命令名**提供了本地处理。命令名只计一次，包含多个动作的命令也只计一项。运行 `go run ./cmd/station -offline-zones` 后，可逐行输入以下合成请求。

```jsonl
{"op":"admin","admin":{"argv":["fw-compat"]}}
{"op":"admin","admin":{"argv":["mihomo","list"]}}
{"op":"admin","admin":{"argv":["rdp-password","ws01"],"payload":{"observed":"available"}}}
```

三个回执分别展示[兼容性统计](HOSTCHECKS.md)、[来源目录](CATALOG.md)和桌面就绪标记。`rdp-password` 只预览状态，不读取或返回口令。参数校验通过后，仍会检查正文、配属和工作区状态。

[面板](PANEL.md)按请求方法和路径组合计数，**47/47 项**各有一个本地示例。一个请求可以对应多步管理操作。预览只验证所列字段与分支，不证明真实主机、权限检查或后台服务行为等价。

## 复验

在仓库根目录执行 `go test -count=1 ./workspace -run '^TestCLI'`。[执行回归](../cmd/station/zones_command_coverage_test.go)可用 `go test -count=1 ./cmd/station -run TestZonesCommandCoverage -v` 单独运行，依次通过 40 个主命令的成功样例。参数解析的公开用例覆盖全部 40 个名称，并枚举 10,000 个四位数字串，其中 32 个符合端口语法。

本地独立对照从参考代码中仅提取参数校验函数、静态规则和分派表中的名字。比较了 11,706 个不同的参数数组，含 775 个合法组合、10,931 个拒绝样例。接受时的五项字段和拒绝时的错误码、步骤、固定消息均一致。该结果只覆盖参数解析层。
