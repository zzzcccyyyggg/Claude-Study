# 电脑端设置页的 18 条离线路径

原版 Windows 1.6.7 的设置页会读取首页的 `vm_desktop` 和配置页的 `desktop_state`。本次把同一个桌面层状态接到两处。使用者可以在同一会话内核对准备、重启、停机和再次开机的结果。这里仅回放页面的数据交互，没有提供可操作的原版图形界面。

## 怎样核对原件

以下原件路径相对留存的 `原版复原/电脑端/`。无需运行原程序。原件不属于下述离线入口的运行依赖。

- 表中行号均指 `界面原件/app.js.txt`。该文件的 SHA-256 为 `a2474ccb5ae1ba5cf65164e79b37a38d7bc0a41ad614319efd90cea9b802feb2`。页面直接证明请求和显示分支。部分动作由第 790 行把动作名接在 `/api/vm/` 后。
- 原函数名据 `index.json` 的 Windows amd64 函数索引。表中函数名用于定位对应逻辑，不能据此推断成功安装、实际连接或持久化结果。此前留存的 `netns-egress-infra/compute-station` 命令行源码不能直接证明这版图形设置页的实现。
- `layouts.json` 第 2717–2741 行给出 `station.UIState` 的 JSON 字段和内存偏移。`IDA/compute-station-windows-amd64/` 中 `station._ptr_Station.uiState.txt` 第 693 行调用 `fillVMOwnerStatus`。同目录 `station._ptr_Station.fillVMOwnerStatus.txt` 第 194–207 行调用 `desktopLayerStatus`，结果写到第 84 个八字节偏移处，即 `vm_desktop` 的偏移 672。`station._ptr_Station.vmConfigView.txt` 第 194 行也调用该函数。

## 可运行入口与边界

**浏览器入口**　从 v0.1.78 起，[电脑端页面](STATION-OWNER.md)把下表操作接到临时设置会话。在本机打开 `station -offline-owner` 或 `station -offline-owner mac` 打印的地址。HTTP 只接受限定的演示数据，配对和导入请求不接受用户文件。

[站端离线入口](../cmd/station/ui.go) 用 `station -offline-ui` 或 `station -offline-ui-mac` 从标准输入逐行收发 JSON。它创建临时工作盘和合成的在线、已配对状态，退出时清理。下表各行均有离线入口，平台或前置条件另列。`*.go` 默认位于 `station/`，工具查询在 `vmagent/`。测试名可在对应包查找。

[原覆盖表](COVERAGE.md) 的 57 次交互包括两个测试回调，表内 18 条路径合计 44 次成功响应。下表沿用该轮记录。本轮针对桌面状态和重连另做了对照，未重新统计整张表。

| 路径 | 方法及原成功次数 | 原页行号与静态证据 | 离线行为、回归入口及未覆盖部分 |
| --- | --- | --- | --- |
| `/api/connection` | POST × 2 | 207–213、410–412、1528–1540，`disconnected`，重新连接后延时刷新 | `control_owner.go` 接受断开及重连请求。`TestOwnerConnectionReauthorization` 和 `TestOperatorSessionReconnect` 单独模拟新授权。未收到确认时保持离线。 |
| `/api/install-update` | POST × 1 | 1711–1726，macOS 提交 `version` | `update.go`，`TestUpdateMacConfirmedHandoff`。仅 macOS 模式接受就绪版本并返回 204，Windows 模式返回 404。未安装程序或做系统回退。 |
| `/api/pair` | POST × 2 | 1598–1617、1637–1645，二进制预览与 `apply=1`，`ParsePairFile`、`finishPair` | `pair.go`、`registration.go`，`TestPairPanelCommitAndLateEvents`。只接受合成包和单独的 `FIXTURE` 事件。没有真实登记。 |
| `/api/settings` | POST × 4 | 1440–1464、1520–1526，七个基础字段及单项变更，`SetSettings` | `control_owner.go`、`preferences.go`，`TestOwnerSettingsValidationIsAtomic`。保存、暂停、档位和资源取交集，回传首页。仅本会话生效。 |
| `/api/state` | GET × 6 | 443–477、702、1755–1762，`uiState`、`fillVMOwnerStatus` | `vm_ui.go`、`maintenance.go`，`TestMaintenanceHomeDesktopSequence`。返回首页、桌面层、更新和配对信息。主机资源、在线状态和活动来自样例。 |
| `/api/update/check` | POST × 1 | 1098–1111，`CheckUpdateNow`、`UpdateOffer` | `update.go`，`TestUpdateCheckOfferAndReady`。只检查样例签名、版本和更新状态。无远端更新源。 |
| `/api/vm/clear` | POST × 1 | 922–926，`confirm` 与 `disk_token`，`ClearVMWorkDisk` | `maintenance.go`，`TestMaintenanceDiskTokenAndRetention`。核实本次工作盘后更换临时盘，旧确认失效。不会触及用户工作盘。 |
| `/api/vm/config` | GET、POST 共 4 | 585、621–646、711、845–871，`VMResources`、`SaveVMResources`、`vmConfigView` | `vm_ui.go`、`maintenance.go`，`TestVMUIStateConfigRestart`。校验内存、盘上限、空闲时间、分辨率与 DPI，区分待重启值。没有调整真实虚拟机。 |
| `/api/vm/import-package` | POST × 1 | 996–1026，文件名和二进制内容，`extractPinnedMember` | `import.go`，`TestImportPinnedMembers`。入口内置 `qa-guest.zip` 样例，逐项核验。未导入真实发行包，命令行每行上限 8192 字节。 |
| `/api/vm/prepare-desktop` | POST × 1 | 906–911、939–946，`prepareDesktopLayer` | `maintenance.go`，`TestMaintenanceDesktopActivation`。校验合成成员，准备完成后等待下一次开机。没有下载或安装。 |
| `/api/vm/reset-system` | POST × 1 | 916–920，`confirm` 与 `disk_token`，`resetVMSystem` | `maintenance.go`，`TestMaintenanceResetContextRoutesVMLifecycle`。清除模拟系统改动并开机，保留项目、桌面资料和工具记录。未恢复真实系统盘。 |
| `/api/vm/restart` | POST × 1 | 909–914、946，确认重启，`vmController.apply` | `vm_ui.go`、`manual_power.go`，`TestVMUIStateConfigRestart`。应用待生效内存并切换开机代次。没有启动宿主机上的虚拟机。 |
| `/api/vm/start` | POST × 6 | 1474–1512，空对象请求，`vmController.apply` | `vm_ui.go`，`TestVMUICancelInFlightStart`。检查有效权限和资源，成功回传首页。取消及迟到回复由单元测试模拟。 |
| `/api/vm/stop` | POST × 5 | 120、1491–1503，忙碌时二次确认，`vmController.apply` | `vm_ui.go`，`TestVMUIConflictAndConfirmedShutdown`。模拟忙碌时先返回 409 和 `X-VM-Confirm`，成功回传首页。没有结束真实进程。 |
| `/api/vm/tools` | GET × 4 | 728–768，`VMOwnerTools` | `vmagent/vm_ui_tools.go`，`TestVMOwnerToolListAndRemove`。开机后读取临时客机的工具记录，未盘点真实安装。 |
| `/api/vm/tools/remove` | POST × 1 | 762–768，`name`、`kind`，`RemoveVMOwnerTool` | `vmagent/vm_ui_tools.go`，`TestVMOwnerToolRequests`。该入口仅移除临时记录，不调用系统包管理器。 |
| `/api/vm/verify` | POST × 2 | 928、1026–1030、1059–1060，`local_only` 或空对象，`checkOwnerVMAssets` | `import.go`、`maintenance.go`，`TestMaintenanceVerifyAndStage`。核验样例长度、摘要和修复准备结果，未替换真实安装文件。 |
| `/api/vm/viewer` | POST × 1 | 959–984，macOS 请求窗口网址，`ownerViewer` | `viewer.go`，`TestViewerWindowAndOneTimeClaim`。仅模拟单窗口和空白页回执。领取、心跳与帧处理另在包内测试。未打开 Windows 专用启动器或连接桌面。 |

## 桌面状态如何复测

在仓库根目录用本地 Go 工具链运行以下命令。已有依赖即可离线测试。

```text
go test -count=1 ./station -run "^(TestMaintenanceHomeDesktop|TestOwnerConnectionReauthorization)"
go test -count=1 ./cmd/station -run "^TestOperatorSession"
```

[双模式会话测试](../cmd/station/ui_desktop_test.go) 按每种模式 15 次调用核对 11 份首页状态、3 份配置和最后 1 次拒绝。修复前 22 份首页均缺少 `vm_desktop`，配置已有 `desktop_state`。两种模式都从同一组资源样例开始。

1. 初始和首次开机都为 `missing`。准备好样例后，当前开机仍为 `ready`。把内存设为 3072 MB 并确认重启后为 `attached`，保存设置不改变挂接结果。停机回到 `ready`，再次开机恢复 `attached`。
2. 断开连接会停机并清空旧授权。提交重连请求后依然是 `ready`，`online` 为假。未收到新确认便开机返回 409。
3. [维护层测试](../station/maintenance_home_test.go) 还直接注入忙碌状态，检查首页和配置都给出 `preparing`。准备失败、换盘后使用旧确认和错误请求方式也各自检查。首页不会生成、更新或返回工作盘确认。原有配置响应仍保留自身的确认逻辑。

五条会返回首页的路径是状态、保存设置、连接、开机和停机。[维护层](../station/maintenance.go) 在成功时只增加 `vm_desktop`。普通 `VMUI` 单独使用时没有桌面层资料。`attached` 根据准备和开机代次判断，只表示模型内已挂接，不证明能连接桌面。原页第 395、477 行还单独检查 3072 MB 的开启条件。本地样例没有真实下载进度、发行包大小、通道观测和未核实的既有安装，故不填 `vm_desktop_download_percent`、`vm_desktop_size`、`vm_channel`，也不推断 `unverified`。

## 重连确认如何复测

原页第 1529–1532 行在请求重连后分别等待 700 和 1800 毫秒刷新。第 207–213 行区分已断开、正在连接、已连接但尚无生效档位。第 410–412 行将开机资格与在线状态和 `native` 关联。静态材料不证明真实协商顺序或网络报文。

[两条本地回放事件](../cmd/station/ui_connection.go) 仅供上述两种离线会话复测。`FIXTURE`、`epoch`、`nonce` 均为复原测试约定，不属于原版 18 条设置页路径，也不能用来登录。标识只在这一进程的合成会话内区分连接轮次与不同会话，未写入离线档案或首页。[三区面板的独立上线流程](STATION-PREFERENCES.md) 不使用这些事件。

在仓库根目录用 `go run ./cmd/station -offline-ui` 或 `go run ./cmd/station -offline-ui-mac` 启动一次离线会话。用同一进程逐行输入以下请求。前两次保留配对并清空授权，第三次应返回 409。第四次的回复正文仅含 `epoch` 和 `nonce`。

```jsonl
{"method":"POST","path":"/api/connection","body":{"disconnected":true}}
{"method":"POST","path":"/api/connection","body":{"disconnected":false}}
{"method":"POST","path":"/api/vm/start","body":{}}
{"method":"FIXTURE","path":"connection.request"}
```

下面以首轮的 `epoch` 值 2 为例。将数字和占位字符串换成本次收到的值，原样传回。确认仅回复 `{"ok":true}`，再次读取首页才会看到有效档位。仅允许固定任务时可以模拟在线，开机仍返回 409。

```jsonl
{"method":"FIXTURE","path":"connection.confirm","body":{"epoch":2,"nonce":"本次收到的值","allowed":["task"]}}
{"method":"GET","path":"/api/state"}
{"method":"POST","path":"/api/vm/start","body":{}}
```

重新断开再请求重连，使用新回复重复上述流程。`allowed` 必须显式提供，可为空数组或从 `task` 和 `native` 中选择且不重复。只有本机设置也同意、未暂停且资源满足要求时，允许 `native` 才能开机。空数组表示本轮没有任何授权。重复请求仍返回同一份待确认信息，重复确认返回 409。

[重连回归](../cmd/station/ui_connection_test.go) 使用内存管道驱动独立会话。它检查同轮次的值不能跨会话使用、旧轮次和重复确认失效、缺项或重复字段返回 400、未配对与成功切换配对后拒绝。此处只支持初始合成站，切换到另一配对后不能申请初始站的确认。

另用编译后的站端程序在两种模式各复测 37 次重连交互。每种模式各有 17 次成功、6 次格式或档位不符返回 400、14 次不满足条件返回 409。再同时启动两个独立离线进程，分别请求重连、交换同轮次的回复并取回首页，两边都返回 409 且保持离线。改用各自的原回复后，两边都仅有指定的 `task` 生效。这项交叉检查另计 14 次交互。全程没有真实认证、网络传输、桌面连接或系统管理操作。
