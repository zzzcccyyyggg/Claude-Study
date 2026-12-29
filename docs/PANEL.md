# 隔离工作区面板

在根目录执行 `go run ./cmd/station -offline-panel demo`，打开终端打印的地址。按 Ctrl+C 退出并清空本次记录。从空白主机开始时去掉 `demo`。

1. 创建工作区，配置算力站槽位。勾选模拟已配对的站点，取消勾选会清除对应测试目录。
2. 创建通讯区，指定目标工作区和私聊备注。通讯区详情可选择会话配对、文件通道、人工模式及微信名单。分区关闭、人工接管或会话撤权会阻止联调。
3. 运行自检，观察消息分配、站点调用和回执。需打包时另开文件通道。网页会送入一份 CSV 和一份文本，确认回执后以原联系人身份领取，可下载 ZIP。
4. 点击「调度状态」，查看合成私聊与群聊的排队情况。文件通道已开启时还可[核对收发记录](CLAIMS.md)。自检和打包均用合成画面分别检查开始回执和最终答复，下载前另查媒体送达状态。
5. 若要拆除，输入显示名。保留目录时保留编号，再次确认释放才可复用。删除后新建的同编号分区不能确认旧回执。

[网页源码](../cmd/station/panel/panel.js)和[本地服务](../cmd/station/panel_http.go)编进同一程序，无前端依赖。服务只绑定 IPv4 回环地址。数据请求要求 `X-Local-Panel: 1`，POST 要求同源和 JSON 正文。仅放行指定的 `/lab/event` 操作。此模式无用户认证，仅供单机合成测试，请勿转发端口或输入个人数据。

## 操作转换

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

算力站模式写入成功后会查询一次状态。若查询失败，写入依然有效，此时 `completed` 为 1，并返回 `enabled: true` 的默认视图。单独的 GET 查询失败时会报告错误。正常查询展示三个槽位，包括空位。顶层状态固定对应一号站，当前实际派发目标可另查[站点状态](STATIONS.md)。未实测的延迟和版本保留为空，站点作业内容不会进入面板结果。

## 逐条复测

在仓库根目录运行 `python scripts/panel_examples.py`。该[脚本](../scripts/panel_examples.py)直接读取下表中的方法、路径和 JSON，用本机编译的程序为每个示例启动一个独立进程。每项都先准备所需状态，再检查请求成功、状态码和完成步骤数。例如，`provision` 需要新分配的编号，`setup` 需要先执行 `provision`，调整区域需要先停机。脚本不连接网络，不会改动已打开的演示面板。

所留存版本的服务端中辨认出 40 个直接登记的 API 和 7 个循环登记的 API，按方法和路径共计 47 项。表内 31 项各有一个本地成功样例。剩余 16 项包括代理配置 7 项、出站配置及测试 3 项、访问通道 3 项，以及远程桌面口令、客户端脚本、服务器地址各 1 项。这个清单只描述所查版本的请求入口。原版响应字段、权限检查、后台服务和页面流程需要分别验证。

## 已映射的 31 条路由

下表中 `W` 表示 `/api/workspaces/ws01` 或换成对应编号后的路径。ID 来自路径，必须是 `ws01` 至 `ws08`。每个事件只选一个方法和一条路径。

| 方法及路径 | 示例正文 | 本地操作 |
|---|---|---|
| GET `/api/host` | 无 | host-status |
| GET `/api/workspaces` | 无 | 查看工作区、配属、组件、智能体与运行状态 |
| POST `/api/workspaces` | `{"name":"研发","role":"work"}` | 分配、配置、准备并尝试启动 |
| GET `W` | 无 | status |
| POST `W/setup` | `{}` | 重新准备 |
| POST `W/agents` | `{"action":"check","agent":"all"}` | 检查、安装、更新或卸载 |
| POST `W/repair-agents` | `{}` | 修复异常，保留主动卸载的选择 |
| POST `W/destroy` | `{"name":"研发","deleteHome":false}` | 检查显示名，拆除并保留目录 |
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
| GET `/api/orca-runtime` | 无 | 查看合成版本、缓存和更新任务 |
| POST `/api/orca-runtime/update` | `{}` | 登记更新，网页自动运行本地模拟任务 |
| GET `/api/host/clean` | 无 | 预览模拟磁盘的清理项 |
| POST `/api/host/clean` | `{"items":["apt-cache"]}` | 仅修改所选模拟记录 |
| GET `W/link` | 无 | 查询工作区浏览器入口状态 |
| POST `W/pairing` | `{}` | 核对配对状态，不执行真实交接 |
| POST `W/identity` | `{"timezone":"Asia/Shanghai","locale":"zh_CN.UTF-8","screen":"1440x900"}` | 停机或故障时设置区域和分辨率 |
| POST `W/identity/clear` | `{}` | 恢复默认区域 |
| POST `W/open-ports` | `{"ports":[8123],"names":{"8123":"示例"}}` | 替换模拟清单，不打开端口 |
| POST `W/compute/tiers` | `{"tiers":["task"]}` | 允许固定任务。空数组暂停新任务 |
| POST `W/compute/disconnect` | `{"slot":2}` | 断开二号站。`{}` 断开所有站 |

在创建请求中也可以嵌入上述 `identity` 对象。分配并配置工作区后先设置区域再准备环境。通过 JSON 事件提交更新时，需另用 `admin` 的 `["orca-runtime","run"]` 执行模拟作业。完整示例见[维护和恢复](MAINTENANCE.md)。

集合路径由[集合处理器](../cmd/station/zones_collection.go)直接处理。可用 `{"name":"联络","role":"comm","target":"ws01","contact":"主控"}` 创建通讯区，默认尝试配对会话，传入 `"orcalink":false` 可关闭自动配对。成功返回 202，离线版在返回前同步完成准备。步骤失败时保留已分配的编号便于恢复。显示名限 1 到 40 个汉字、英文字母、数字、空格、下划线或短横线。

管理请求正文上限为 4096 字节。组件开关要求布尔值。微信桥模式为 `manual` 或 `auto`。算力站模式为 `single` 或 `multi`，该面板路径只接收模式，不接收备注。资源必须同时给出 CPU 数量和内存，面板仅校验为正整数及上限，运行状态、最低内存和可用容量由管理模型检查。

## 范围

只覆盖表内路由的参数和操作顺序。端口接受显式数字或四位数字字符串，自动选端口依赖运行环境的占用报告，未映射。通道使用已有工作区配属，正文不能指定其他目标。登录、真实账号与配对、真实系统服务、缓存和异步作业均不在此转换器内。模拟回执采用统一的同步事件格式。网页布局和本机接口按上述范围重写，原版异步任务、响应字段与页面细节尚未全部复原。

可在仓库根目录运行 `go test -count=1 ./workspace ./cmd/station -run 'TestPanel|TestZonePanelAPI'`，核验计划、拒绝分支和本地执行顺序。
