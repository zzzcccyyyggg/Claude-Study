# 工作区命令的参数解析

[解析器](../workspace/cli.go) · [公开测试](../workspace/cli_test.go) · [工作区状态模型](WORKSPACE.md)

`workspace.ParseCommand(argv []string) (workspace.Command, error)` 接收已经分好的参数。第一个元素是子命令，省略程序名称。大小写、参数位置和数目均须匹配。解析器只判断语法并返回字段，不读取标准输入、文件、环境或账户，也不会运行收到的命令。

```go
cmd, err := workspace.ParseCommand([]string{"compute", "status", "ws02"})
// err 为 nil，cmd.Name 为 compute，cmd.Option 为 status，cmd.ID 为 ws02。
```

| 参数数组示例 | 成功时填写的字段 |
|---|---|
| `["host-status"]` | Name |
| `["status", "ws01"]` | Name、ID |
| `["set-port", "ws01", "7768"]` | Name、ID、Port。Port 是整数 |
| `["set-component", "ws02", "wxbridge", "off"]` | Name、ID、Component、Option |
| `["wxbridge-mode", "ws02", "manual"]` | Name、ID、Option |
| `["agent", "ws01", "check", "all"]` | Name、ID、Option、Component |
| `["orcalink", "pair", "ws02"]` | Name、Option、ID |
| `["orca-runtime", "status"]` | Name、Option |

## 约束

- 40 个子命令中，8 个不接参数，21 个只接编号，另外 11 个按各自的格式验证。未使用的字符串为空，未使用的端口为 0。请求正文不在参数数组内。
- 编号固定为 `ws01` 至 `ws08`。端口只接受四位 ASCII 数字，范围为 6768–6775、7768–7775、8768–8775、9768–9775。实际端口组和占用状态由调用方判断。
- `agent` 的版本检查只支持 `check` 和 `all` 组合。其余操作指定单个智能体。`set-component` 的开关为 `on` 或 `off`。`orcalink` 和 `filelink` 只接动作与通讯区编号。目标工作区由已有配属决定。
- 先检查参数个数和固定选项，再核对编号，最后检查端口。错误返回零值 `Command` 和 `*workspace.UsageError`。错误的 `Code` 为 2，`Step` 为“参数校验”，`Message` 取固定文案。调用方可用 `errors.Is(err, workspace.ErrInvalid)` 判断。
- 特殊维护词也按字面参与语法验证。通过校验只表示格式可识别。运行时可用的操作、权限与状态转换须单独判断。

## 复验

在仓库根目录执行 `go test -count=1 ./workspace -run '^TestCLI'`。公开用例覆盖全部 40 个名称，并枚举 10,000 个四位数字串，其中 32 个符合端口语法。

本地独立对照从参考代码中仅提取参数校验函数、静态规则和分派表中的名字。比较了 11,706 个不同的参数数组，含 775 个合法组合、10,931 个拒绝样例。接受时的五项字段和拒绝时的错误码、步骤、固定消息均一致。该结果只覆盖参数解析层。
