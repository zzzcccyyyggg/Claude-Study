# 开放端口的离线管理

[分区联调](ZONES.md) · [请求校验](../workspace/openports_request.go) · [管理器](../workspace/openports.go) · [回归测试](../workspace/openports_test.go)

每个分区可在内存中保存一份端口白名单和别名。状态来自合成数据。即使显示 `listening`，也没有打开本机端口。模型不会扫描、监听、转发或调用系统服务。

## 在同一会话核对

在仓库根目录运行 `go run ./cmd/station -offline-zones`，依次输入下列 JSON 行。默认样本中，工作区是 `ws01`，通讯区是 `ws02`。

```jsonl
{"op":"admin","admin":{"argv":["set-open-ports","ws01"],"payload":{"ports":[8123,18765],"names":{"8123":"示例 API"}}}}
{"op":"admin","admin":{"argv":["open-ports-list"]}}
{"op":"admin","admin":{"argv":["set-open-ports","ws02"],"payload":{"ports":[8123]}}}
{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces/ws01/open-ports","body":{"ports":[]}}}
{"op":"admin","admin":{"argv":["open-ports-list"]}}
```

第一行登记两个端口并给 8123 起名。第二行的 `data.workspaces` 只包含 `ws01`，其中 `port` 是原有工作区入口编号，`openPorts` 才是新增的端口状态数组。第三行收到编号冲突错误，原记录仍有效。第四行通过面板事件清空整组配置，最后一行得到空数组。

## 请求规则

- `ports` 必填，只接受严格递增的整数数组。空数组清空记录。一次设置替换全部端口和别名，省略 `names` 会移除旧别名。请求体上限 1024 字节。
- 每个分区最多 4 个，整台模拟主机最多 16 个。原分区的记录在替换时不重复计数。其他已停止的分区继续占用名额，已拆除的分区释放名额。
- 可用范围为 1024 至 65535。还要排除部署定义的系统保留区间、管理端口和浏览器限制表。固定的保留区间与限制表见[校验函数](../workspace/openports_request.go)。已有记录仍需通过这些检查。只有新增编号核对模拟的占用清单。
- `names` 的键必须是本次端口的十进制写法，不能带前导零。别名长度为 1 至 16 个字符，可用英文字母、数字和常用汉字，内部允许空格、短横线、下划线和点。别名只用于显示。
- 工作区、通讯区都能设置。允许的生命周期状态为 `running`、`stopped`、`failed`。管理事件中，编号不存在返回错误码 7，校验或前置条件不满足返回 3，模拟执行步骤失败返回 6。面板还会提前检查保留范围与重复 JSON 键。

## 状态与回滚

`Manager.SetOpenPortsJSON` 将整份请求校验、冲突核对及提交放在同一把管理器锁内。任何一步失败都会保留原端口、原别名和原状态。替换或清空时如果旧端口的撤销步骤失败，合成观察 `OpenPortFixture.RevokeFailed` 会返回步骤失败并保留旧白名单，便于重试和审计。只保留原端口的别名更新不触发撤销。`Manager.OpenPortStatus` 返回一份独立副本。`Manager.OpenPortsList` 按分区编号排序，省略已拆除和无配置的分区，不包含别名。

默认情形下，活动分区返回 `listening`，停机后为 `stopped`，重新启动后恢复。保留目录拆除时，状态投影会隐藏端口与别名，原编号继续保留。完全释放后，即使重新分配同一编号，也从空白名单开始。

Go 测试可调用 `Manager.SetOpenPortsWithFixture` 提供合成占用、撤销失败、步骤失败或多次观察。测试观察只在当前生命周期阶段生效，下一次启动会重新采用默认状态。只读判定函数 `OpenPortState` 按下表顺序匹配。

| 合成观察 | 状态 |
| --- | --- |
| 活动且运行中，只有一条本地回环记录，唯一的归属编号与有效主编号相同 | `listening` |
| 存在记录但不满足以上条件 | `conflict` |
| 无记录，且模拟服务报告失败 | `failed` |
| 其余 | `stopped` |

运行中若仍有 `stopped` 项，可提供从第 0 秒至第 5 秒的连续观察，无需真实等待。`conflict` 和 `failed` 是单项状态，不会使整次保存回滚。系统服务写入、进程退出和实际可连接性都未模拟。

## 复测

在仓库根目录执行 `go test -run OpenPort -shuffle=on ./workspace`。测试包含并发争用、成员数量和请求字节上限、汉字长度、跨分区冲突、状态重试、失败回滚、停机重启及编号复用。私有差分另用部署中的独立判定函数和模拟记录核对请求、归属、清单和回滚结果，未执行部署服务。
