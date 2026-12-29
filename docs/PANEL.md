# 面板请求的离线转换

[路由解析](../workspace/panel.go) · [公开测试](../workspace/panel_test.go) · [命令参数](CLI.md) · [离线消费入口](../cmd/station/zones_api.go)

`workspace.PlanPanel(method, path, body)` 只把请求翻译成有序的 `[]PanelStep`。每步的 `Argv` 经过 `ParseCommand` 校验，需要正文时才有 `Payload`。该函数不会执行管理动作、连接服务、监听端口或读取凭据。

## 本地示例

在仓库根目录运行 `go run ./cmd/station -offline-zones`，按行输入以下合成事件。默认工作区为 `ws01`，通讯区为 `ws02`。

```jsonl
{"op":"panel-api","api":{"method":"GET","path":"/api/workspaces/ws01"}}
{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces/ws02/orcalink","body":{"on":false}}}
{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces/ws02/orcalink","body":{"on":true}}}
{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces/ws02/filelink","body":{"on":true}}}
{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces/ws01/compute/mode","body":{"mode":"multi"}}}
{"op":"panel-api","api":{"method":"GET","path":"/api/workspaces/ws01/compute"}}
```

消费入口会先检查角色和运行条件，再按顺序调用本地管理模型。返回结果中的 `completed` 表示已经完成的步骤数。开启通道时两步都应成功。关闭只需要一步。工作区停止后无法开启通道，关闭桌面后无法通过面板开启 RDP。

算力站模式写入成功后会查询一次状态。若查询失败，写入依然有效，此时 `completed` 为 1，并返回 `enabled: true` 的默认视图。单独的 GET 查询失败时会报告错误。正常查询展示所有已登记槽位。未实测的延迟和版本保留为空，站点作业内容不会进入面板结果。

## 已映射的 14 条路由

下表中 `W` 表示 `/api/workspaces/ws01` 或换成对应编号后的路径。ID 来自路径，必须是 `ws01` 至 `ws08`。每个事件只选一个方法和一条路径。

| 方法及路径 | 示例正文 | 本地操作 |
|---|---|---|
| GET `/api/host` | 无 | host-status |
| GET `W` | 无 | status |
| GET `W/compute` | 无 | compute status |
| POST `W/start` | 无 | start |
| POST `W/stop` | 无 | stop |
| POST `W/provision` | 无 | provision |
| POST `W/components` | `{"component":"files","on":true}` | set-component |
| POST `W/wxbridge-mode` | `{"mode":"manual"}` | wxbridge-mode |
| POST `W/orcalink` | `{"on":true}` | 开启依次 add、pair，关闭 remove |
| POST `W/filelink` | `{"on":true}` | 开启依次 add、key，关闭 remove。key 只更新合成状态 |
| POST `W/resources` | `{"cpus":2,"memoryMB":4096}` | set-resources |
| POST `W/contacts` | `{"contacts":[{"name":"主控"}]}` | set-contacts，整份替换名单 |
| POST `W/port` | `{"port":6771}` | set-port |
| POST `W/compute/mode` | `{"mode":"single"}` | compute stations 后查询 compute status |

请求正文上限为 4096 字节。组件开关要求布尔值。微信桥模式为 `manual` 或 `auto`。算力站模式为 `single` 或 `multi`，该面板路径只接收模式，不接收备注。资源必须同时给出 CPU 数量和内存，面板仅校验为正整数及上限，运行状态、最低内存和可用容量由管理模型检查。

## 范围

只覆盖表内路由的参数和操作顺序。端口接受显式数字或四位数字字符串，自动选端口依赖运行环境的占用报告，未映射。通道使用已有工作区配属，正文不能指定其他目标。登录、真实账号与配对、真实系统服务、缓存和异步作业均不在此转换器内。模拟回执采用统一的同步事件格式。原版面板的完整网页和 HTTP 响应没有在这里复刻。

可在仓库根目录运行 `go test -count=1 ./workspace ./cmd/station -run 'TestPanel|TestZonePanelAPI'`，核验计划、拒绝分支和本地执行顺序。
