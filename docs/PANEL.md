# 隔离工作区面板

[工作区详情](PANEL-WORKSPACE-DETAIL.md) · [区域与桌面](LOCALE.md#在面板里操作) · [微信名单](PANEL-CONTACTS.md) · [算力站状态](PANEL-COMPUTE-STATUS.md) · [原版接口复查](ORIGINAL-MANAGEMENT-API-AUDIT.md#如何复查)

在根目录执行 `go run ./cmd/station -offline-panel demo`，打开终端打印的地址。按 Ctrl+C 退出并清空本次记录。从空白主机开始时去掉 `demo`。要在重启后保留名单、校准和队列，可双击 Windows 包内的 `resume.cmd` 或使用[本机保存模式](PANEL-STORE.md)。

1. 创建工作区，配置算力站槽位。勾选模拟已配对的站点，取消勾选会清除对应测试目录。
2. 创建通讯区。只有一个工作区时会自动选中，有多个时先[选择目标](PANEL-COMM-CREATE.md)。启用私聊时填写微信备注，仅启用群聊时在建好后配置群。通讯区详情可选择会话配对、文件通道、人工模式及微信名单。分区关闭、人工接管或会话撤权会阻止联调。
3. 以下私聊示例需要启用私聊。运行自检，观察通信区分配消息、[隔离区助手](ASSISTANT.md)建立模拟终端、算力站执行和原会话读取结果。连续执行两次可对照新建和复用会话。开启文件通道后，点「打包示例文件」可把一份 CSV 和一份文本打成 ZIP。
4. 点击[合并两张表](ASSISTANT-JOIN.md)。面板在本地模拟同一联系人发来销量和门店两张表。销量按区域合计后，面板核对待发 CSV，展示两行结果。ZIP 和 CSV 都需要[先下载，再模拟确认](#保存算力成果)。
5. 点击「调度状态」，查看合成私聊与群聊的排队情况。用 `/模型` 查看当前设置。网页只接受带编号的派发和原任务结果读取，不能传入自定义助手答复。文件通道已开启时还可[核对收发记录](CLAIMS.md)。每次用合成画面[核对一段投递](DELIVERY.md)，必要时自动推进模拟时钟。用 `/桥` 看上一条消息从识别到开始回执的耗时。
6. 点击「工作区出件」生成一份合成的「示例报告.txt」。系统模拟两次目录扫描，核对文件内容并确认送达。此按钮要求自动模式、两区运行、文件通道开启、唯一私聊联系人为「主控」，且没有待处理消息或通知。它不需要启动算力任务。[多联系人示例](OUTPUTS.md)可在命令行运行。
7. 若要拆除，输入显示名。保留目录时保留编号，再次确认释放才可复用。删除后新建的同编号分区不能确认旧回执。

[群聊自检](PANEL-GROUP-TRIAL.md)可在仅群或双开环境模拟成员点名小号。若另一个窗口切站导致流程中断，请切回原站，在「待处理」选择「继续原任务」。已有站端编号时只查单并等待。

[网页源码](../cmd/station/panel/panel.js)和[本地服务](../cmd/station/panel_http.go)编进同一程序，无前端依赖。服务只绑定 IPv4 回环地址。数据请求要求 `X-Local-Panel: 1`，POST 要求同源和 JSON 正文。仅放行指定的 `/lab/event` 操作。此模式无用户认证，仅供单机合成测试，请勿转发端口或输入个人数据。

## 保存算力成果

在「三区联调」找到当前私聊的「待保存的算力成果」，按文件名和大小区分不同任务。点击「下载示例 ZIP」或「下载汇总 CSV」，在浏览器的下载目录打开文件核对。下载取消、失败或需要第二份副本时，直接点同一行的下载按钮。**确认文件已保存后，再点这一行的「模拟确认」。** 浏览器无法替你判断是否已保存成功。模拟确认结束该次投递，之后无法从面板再次下载。

刷新页面可重新查看待保存文件。若要退出站端再继续，使用 `resume.cmd` 或重新打开同一份[保存目录](PANEL-STORE.md)。临时模式退出程序即清空记录。切换通讯区、人工接管或停用文件通道后，需要恢复原配属、原主控和授权。待保存文件受[领取期限](CLAIMS.md)和[暂存清理](XFER.md)限制，建议当天保存。

ZIP 使用原私聊已经申请的领取回执，重复下载不会再次发送 `/取`。CSV 使用待发队列中的原附件，模拟确认时依次核对剩余文字和附件。若写入文字回执后重启，面板从下一段继续。只读接口 [`POST /lab/download`](../cmd/station/panel_download.go) 每次都检查当前通讯区、分配代次、主控和文件授权。请求需要 `X-Local-Comm` 和 `X-Local-Allocation`。正文 `{"peer":"主控"}` 列出回执编号、类型、文件名及字节数，加入对应的 `id` 才返回附件。读取不推进模拟时间，也不写会话记录。

若调换主控顺序，原 CSV 不会显示在其他联系人的清单里。恢复原主控后再下载。清单暂不可用时，「待处理」也不会把 CSV 当作普通文字确认。

运行 `go test ./cmd/station -run TestPanelDownload -count=1` 可复测两个 ZIP、一个 CSV、保存会话重启、撤权和过期。页面测试使用 Node.js 执行内嵌脚本。

## 启动余量

总览显示[运行名额与内存](PANEL-HOST-CAPACITY.md)。主机可用内存是系统读数，工作区余量还要扣除各工作区预订的内存。在演示模式中，点击「创建」再选「用满整机」，可以看到超出余量时的提示。保存后新工作区保持停止，先点「详情」调整配额，再启动。所有数值均为合成样本。

## 主机空间

在演示模式打开顶部的「主机空间」。[清单](PANEL-HOST-STORAGE.md)中根分区剩余 3,600 MiB，工作区与通讯区家目录分别占用 150 和 4 MiB。`project/示例资料` 包含在工作区的 150 MiB 内。未使用的 `vdb` 单独列出。只有下方「可清理项」的复选框能进入模拟操作。页面不读取或删除本机文件。

## 站点状态

工作区列表把[站点徽标和编辑清单](TELEMETRY.md#面板的两种时钟)分开读取。列表首次打开时，徽标可能稍后出现。打开「本地算力站」再选「查看站点状态」即可直接查询。页面可见期间定期刷新状态，不会清掉未保存的勾选。面板进程会在后台巡检已经打开的站点，无需保持浏览器处于前台。

## 详情和设置

点工作区卡片的「详情」查看显示状态。列表保存的上次状态与服务观测不同时，详情会同时说明两者，按钮仍按保存的状态提供。关闭弹窗、换区或刷新全表后，旧请求返回的状态不会写到新窗口。微信桥的状态文件和合成消息的处理是两项独立观测。演示刚启动时可能尚没有状态文件，模拟私聊仍可单独运行。

「创建」里的「区域与桌面设置」默认折叠。填完名称和资源就能沿用默认值。展开后可搜城市、地区或时区名，选择语言和分辨率。已有工作区需停止后再改。另见[表单边界](LOCALE.md#在面板里操作)。

「微信名单」逐行编辑私聊和群聊，保存前可以核对成员数。旧名单中含标点的昵称支持原样保留。「本地算力站」里的「查看站点状态」显示每台电脑允许的档位与一号站任务。列表为空、未报告、离线有不同含义，见[算力站状态](PANEL-COMPUTE-STATUS.md)。

## 工作区内存提示

打开运行中工作区的「详情」，点击「模拟内存吃紧」。列表与详情都会显示 3.0 GB 用量、2.5 GB 上限和 10% 的等待比例。点击「清除样本」即可移除。通信区不显示这条提示。

触发条件是最近一分钟所有活跃任务都在等待内存的时间占比达到 10%。只看 `fullAvg60`。即便用量超过上限，9.99% 也不触发。上限为零或未设置时省略上限文字。提示不改变配额、任务或通信区状态。

这是本机面板的[合成观测](WORKSPACE-RESOURCES.md#面板如何使用样本)。浏览器刷新后仍可查看，停止工作区或退出面板程序会清除。保存模式也不会把它写入历史。

## 微信桥状态

选中通讯区后，展开「三区联调」下方的「微信桥状态」。可以查看轮询状态、处理模式、当前智能体、私聊与群聊数量、各智能体排队数、待发回条数和最近问题。尚未执行轮询时显示「尚无轮询记录」。有时间记录时按浏览器的本地时区显示。

展开区域或点击「刷新微信桥状态」会通过原有的 `POST /lab/event` 发送 `{"op":"bridge-status"}`。面板刷新时也会更新已展开的区域。此查询不会发送聊天指令、确认消息或推动模拟时钟。网页没有开放 `bridge-tick`。移除当前通讯区后，面板会清空并隐藏该区域。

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

算力站模式写入成功后会查询一次状态。若查询失败，写入依然有效，此时 `completed` 为 1，并返回 `enabled: true` 的默认视图。单独的 GET 查询失败时会报告错误。正常查询展示三个槽位，包括空位。顶层状态固定对应一号站，当前实际派发目标可另查[站点状态](STATIONS.md)。在「本地算力站 → 查看站点状态」可核对版本、连接时间、任务并发上限与最近一次传输。运行打包后，「最近取回」应等于下载的 ZIP 字节数。没有观测的延迟和版本保留为空。[站点观测](TELEMETRY.md)只显示过滤后的元数据。

## 逐条复测

在仓库根目录运行 `python -I -B -X utf8 scripts/panel_examples.py --json`。其中 40 条与原部署登记的方法和路径一致，另有 7 条 `/api/mihomo` 相关扩展示例。该[脚本](../scripts/panel_examples.py)直接读取下表中的方法、路径和 JSON，用本机编译的程序为每个示例启动一个独立进程。每项都先准备所需状态，再检查请求成功、状态码和完成步骤数。例如，`provision` 需要新分配的编号，`setup` 需要先执行 `provision`，调整区域需要先停机。脚本不连接网络，不会改动已打开的演示面板。

所留存版本的服务端中辨认出 40 个直接登记的 API 和 7 个循环登记的 API，按方法和路径共计 47 项。表内 47 项各有一个本地样例。其中 7 项为合成目录管理，3 项为分区出口状态，6 项为桌面与客户端预览。后六项不返回连接命令、脚本内容、地址或口令。这个清单只描述所查版本的请求入口。原版响应字段、权限检查、后台服务和页面流程需要分别验证。

## 47 条路由的本地示例

下表中 `W` 表示 `/api/workspaces/ws01` 或换成对应编号后的路径。ID 来自路径，必须是 `ws01` 至 `ws08`。每个事件只选一个方法和一条路径。

| 方法及路径 | 示例正文 | 本地操作 |
|---|---|---|
| GET `/api/mihomo` | 无 | 目录、引用与默认选择 |
| POST `/api/mihomo/add` | `{"kind":"manual","name":"示例甲","dryRun":true}` | 预览添加 |
| POST `/api/mihomo/update` | `{"id":"s1","name":"示例乙","dryRun":true}` | 预览更名 |
| POST `/api/mihomo/refresh` | `{"id":"s1","nodes":[{"name":"节点乙"}],"dryRun":true}` | 预览替换合成快照 |
| POST `/api/mihomo/remove` | `{"id":"s1","dryRun":true}` | 查看移除影响 |
| POST `/api/mihomo/default` | `{"source":"s1","name":"示例甲","dryRun":true}` | 预览切换默认项 |
| POST `/api/mihomo/test` | `{"source":"s1","name":"示例甲","delay":12}` | 返回所给观测 |
| POST `W/egress` | `{"mode":"follow"}` | 跟随默认项 |
| POST `W/egress/clear` | `{"direct":true}` | 确认清除选择 |
| POST `W/egress/test` | `{}` | 查看已有观测 |
| GET `W/tunnel` | 无 | 工作区端口预览 |
| GET `W/rdp-tunnel` | 无 | 已准备桌面的 RDP 端口预览 |
| GET `W/novnc-tunnel` | 无 | 已准备桌面的 noVNC 端口预览 |
| POST `W/rdp-password` | `{}` | 只读就绪标记 |
| GET `/api/client-script` | 无 | 客户端类型和文件名预览 |
| GET `/api/server-address` | 无 | 地址已隐去的提示 |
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
| POST `W/wxbridge-mode` | `{"mode":"manual"}` | [模式请求](ASSISTANT-MODE.md)，可在停机时预设。非当前通信区会显示待切换状态，直到该区下一轮处理 |
| POST `W/orcalink` | `{"on":true}` | 开启依次 add、pair，关闭 remove |
| POST `W/filelink` | `{"on":true}` | 开启依次 add、key，关闭 remove。key 只更新合成状态 |
| POST `W/resources` | `{"cpus":2,"memoryMB":4096}` | set-resources |
| POST `W/contacts` | `{"contacts":[{"name":"主控"}]}` | set-contacts，整份替换名单 |
| POST `W/port` | `{"port":6771}` | set-port，手动指定端口。空请求体、`null` 或 `{}` 自动选择 |
| POST `W/compute/mode` | `{"mode":"single"}` | compute stations 后查询 compute status |
| GET `/api/orca-runtime` | 无 | 查看合成版本、缓存和更新任务 |
| POST `/api/orca-runtime/update` | `{}` | 登记更新，网页自动运行本地模拟任务 |
| GET `/api/host/clean` | 无 | 显示模拟磁盘、各区占用、大目录、未用盘与可清理项 |
| POST `/api/host/clean` | `{"items":["apt-cache"]}` | 仅修改所选模拟记录 |
| GET `W/link` | 无 | 查询工作区浏览器入口状态 |
| POST `W/pairing` | `{}` | 核对配对状态，不执行真实交接 |
| POST `W/identity` | `{"timezone":"Asia/Shanghai","locale":"zh_CN.UTF-8","screen":"1440x900"}` | 停机或故障时设置区域和分辨率 |
| POST `W/identity/clear` | `{}` | 恢复默认区域 |
| POST `W/open-ports` | `{"ports":[8123],"names":{"8123":"示例"}}` | 替换模拟清单，不打开端口 |
| POST `W/compute/tiers` | `{"tiers":["task"]}` | 允许固定任务。空数组暂停新任务 |
| POST `W/compute/disconnect` | `{"slot":2}` | 断开二号站。`{}` 断开所有站 |

在创建请求中也可以嵌入上述 `identity` 对象。分配并配置工作区后先设置区域再准备环境。通过 JSON 事件提交更新时，需另用 `admin` 的 `["orca-runtime","run"]` 执行模拟作业。完整示例见[维护和恢复](MAINTENANCE.md)。

出口设置参见[目录](CATALOG.md)与[工作区出口](EGRESS.md)。修改目录时先用 `dryRun` 查看影响，再把返回的 `check` 代替 `dryRun` 提交。示例预先创建 `s1`，刷新使用合成订阅快照，其余使用手动项。五条只读的[访问预览](LOCALACCESS.md)不调用管理命令，`completed` 为 0。

集合路径由[集合处理器](../cmd/station/zones_collection.go)直接处理。可用 `{"name":"联络","role":"comm","target":"ws01","contact":"主控"}` 创建通讯区，默认尝试配对会话，传入 `"orcalink":false` 可关闭自动配对。成功返回 202。首次尝试未成功时，符合条件的通讯区会[继续重试或等待定时巡检](PAIR-RETRY.md)。重试占用期间对同一编号的面板作业返回 409 和 `BUSY`。步骤失败时保留已分配的编号便于恢复。显示名限 1 到 40 个汉字、英文字母、数字、空格、下划线或短横线。

管理请求正文上限为 4096 字节。组件开关要求布尔值。微信桥模式为 `manual` 或 `auto`。算力站模式为 `single` 或 `multi`，该面板路径只接收模式，不接收备注。资源必须同时给出 CPU 数量和内存，面板仅校验为正整数及上限，运行状态、最低内存和可用容量由管理模型检查。

## 更换工作区端口

在分区详情中点击**更换端口**，选择自动或手动，再确认。运行中的分区会模拟重启服务，停止的分区保持停止。更换隔离区端口后，连到该隔离区的通信区需要重新配对。通信区更换自己的端口时，原目标配对仍保留。开放端口清单单独编辑。上述操作只更新本机演示数据。

自动选择按[端口组](PORTGROUP.md)从小到大查找，跳过当前端口和所有已占用或预留的端口。即使工作区编号全部用完，只要还有可用端口，就能为现有工作区换端口。找不到可用端口时，返回 `409 NO_RESOURCE` 并保留原设置。传入 `{"port":null}` 表示提供了无效的端口值，返回 `400 BAD_REQUEST`。

[计划函数](../workspace/panel_port.go)接受合成的宿主、命名空间、声明及保留端口清单。清单结构不完整时，自动选择失败。演示面板的默认清单只反映内存中的工作区和保留端口。它不会读取本机网络环境或开放新端口。静态 `PlanPanel` 保留原有的显式参数解析，带工作区状态的 `PlanPortChange` 负责自动选择。面板在执行时仍会检查当前状态和占用。

## 范围

只覆盖表内路由的参数和操作顺序。端口接受显式数字或四位数字字符串。省略端口时，[本地面板](../cmd/station/zones_panel_port.go)使用[工作区清单](INVENTORY.md)的合成占用报告自动选择。通道使用已有工作区配属，正文不能指定其他目标。登录、真实账号与配对、真实系统服务、缓存和异步作业均不在此转换器内。模拟回执采用统一的同步事件格式。网页布局和本机接口按上述范围重写，原版异步任务、响应字段与页面细节尚未全部复原。

可在仓库根目录运行 `go test -count=1 ./workspace ./cmd/station -run 'TestPanel|TestZonePanelAPI'`，核验计划、拒绝分支和本地执行顺序。
