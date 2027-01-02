# v0.1.77-offline 复测记录

[本轮变化](RELEASE-0.1.77.md) · [场景索引](SCENARIOS.md) · [详细验收](VALIDATION.md) · [未完成事项](../TODO.md)

北京时间 2027-01-02。Windows x64 使用 Go 1.26.11、Python 3.12.10 和 Node.js 24.24.0。Linux 使用无网卡的 QEMU amd64 客机。各测试集合有交集，不能相加推算还原比例。

## 从档案到交互

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax
python -I -B -X utf8 scripts/workspace_desktop_status_compare.py --json
python -I -B -X utf8 scripts/workspace_file_service_compare.py --json
python -I -B -X utf8 scripts/wechat_watch_reload.py
python -B -X utf8 scripts/three_zones.py --json
python -B -X utf8 scripts/three_zones.py --all --json
python -I -B -X utf8 scripts/check.py --require-panel
```

| 核查范围 | 实测结果 |
| --- | --- |
| [服务器归档](ORIGINAL-DEPLOYMENT-ARCHIVE.md) | 另指定保存的部署副本，逐字节核对 129 份文件，零差异。84 份 Python 通过语法检查 |
| [开源程序](COMPUTE-STATION-LIVE.md) | 命令目录 13 个原样文件，3 个仅改导入路径，3 个另有排序调整。内部包 16 个原样文件。两个控制程序各 21 步，结果对应 |
| [桌面静态记录](WORKSPACE-DESKTOP-STATUS.md) | 13 次只读查询，9 次与归档原文对照，4 次兼容性检查。另核对[智能体清单](WORKSPACE-AGENT-STATUS.md)的 25 次查询、76 条记录 |
| [文件服务](WORKSPACE-FILE-SERVICE.md) | 8 次启动，7 次主服务已在运行。原版检查有 4 次失败。另测运行、监听和文件存在三项独立变化 |
| [微信看守](WECHAT-WATCH-RELOAD.md) | 48 次合成观察，含 36 次正常轮次、10 次空名单、2 次关闭。原文对照限于纯逻辑和入口条件 |
| [任务提示](VM-NATIVE-JOB-MESSAGES.md)和[电源](VM-POWER-OBSERVATIONS.md) | 使用留存的 IDA 记录和电脑端静态页面核对字段与判断分支。启动次数和首轮分配估计属于离线模型 |
| 三区 | 默认 9 组、799 次交互、47 个会话。完整 105 组、97 个分项、8,333 次交互、516 个会话 |
| 构建 | 全量 Go 测试及静态检查通过。Windows amd64 构建 10 个程序，Linux amd64、arm64 各 11 个。arm64 仅交叉构建。50,331,785 字节传输样本经过 4 次计划中断，最终摘要一致 |

## 这次新增的五组

| 组别 | 交互 | 会话 | 观察结果 |
| --- | ---: | ---: | --- |
| [101 群中断](WECHAT-GROUP-NOTICE.md) | 103 | 15 | 按原顺序提醒私聊主控，归属不足时保留原有消息 |
| [102 群提及](WECHAT-GROUP-MENTION.md) | 136 | 18 | 只提醒一次，撤权后旧确认失效 |
| [103 文件服务](WORKSPACE-FILE-SERVICE.md) | 93 | 8 | 主服务独立运行，带历史备份保留文件服务观测 |
| [104 群提醒失败](WECHAT-GROUP-DELIVERY.md) | 185 | 23 | 区分不归档和只归档一次，补充说明不会递归发送 |
| [105 表格统计](TABLE-CALENDAR.md) | 33 | 3 | 核对日期、布尔、混合列和原会话领取 |

## 专项测试

```powershell
go test -count=1 -v ./cmd/station ./station ./cmd/vm-agent ./vmagent ./gate ./workspace ./cmd/wxbridge ./wxbridge -run '^Test(FileServiceStart|NativeGroup|GroupMention|GroupHint|BridgeTick|PowerObserved|NativeJob|TableCalendar|PCNativeJobSummaries|AssistantNative|DesktopJobListDetails|OfflineRootDesktopStatus|LifecycleFileService|WatchLoop|ControlWatch|StoreMode|HostRefresh|ObservedLifecycleReplay)'
go test -count=1 -v ./cmd/station -run '^TestPanel'
python -I -B -X utf8 scripts/panel_examples.py --json
```

- 第一条在 Windows 上通过 97 个顶层测试、258 个末级用例。`TestWatchLoopMovedHome` 仅在无网 Linux 客机核验。
- 管理面板通过 85 个顶层测试、97 个末级用例。另用[原版接口清单](ORIGINAL-MANAGEMENT-API-AUDIT.md#如何复查)指定已存副本，核对 5 段服务端、18 段前端。原路由 40 条，含 12 条 GET 和 28 条 POST。另有 7 条本地扩展示例，共 51 步。只运行内置示例时不声明已检查外部副本。

## 旧存档升级

请把路径换成对应旧体验包中已核验的 `station.exe`。每个脚本都会检查该版文件摘要，复测在临时目录完成。

```powershell
python -I -B -X utf8 scripts/upgrade_v71.py --v71-station "D:\lab\71\station.exe"
python -I -B -X utf8 scripts/upgrade_v72.py --v72-station "D:\lab\72\station.exe"
python -I -B -X utf8 scripts/upgrade_v73.py --v73-station "D:\lab\73\station.exe"
python -I -B -X utf8 scripts/upgrade_v74.py --v74-station "D:\lab\74\station.exe"
python -I -B -X utf8 scripts/upgrade_v75.py --v75-station "D:\lab\75\station.exe"
python -I -B -X utf8 scripts/upgrade_v76.py --v76-station "D:\lab\76\station.exe"
```

| 来源 | 交互 | 外层会话 | 核验内容 |
| --- | ---: | ---: | --- |
| v0.1.71 | 142 | 20 | 旧 ZIP 领取与缺件失败记录 |
| v0.1.72 | 74 | 14 | 群聊提示、答复时间和旧统计表 |
| v0.1.73 | 170 | 19 | 旧文件回执和群聊中断处理 |
| v0.1.74 | 110 | 8 | 保留旧排序和已记录的失败，新查询按当前规则 |
| v0.1.75 | 181 | 13 | 三项已提交任务，在 20、28、31 条记录时分别升级。最终历史一致，未重复派单或通知。另核对 6 条旧记录，旧答复未补发，新答复只提示一次 |
| v0.1.76 | 292 | 56 | 原整机与独立通信区的历史不被重写。旧提及保留原文，仍待确认时可以迁移。新标记只提醒一次，旧程序拒读新语义 |

六版共 969 次交互、130 个外层会话。所有用例均在临时目录操作。

## 断网客机

```powershell
python -I -B -X utf8 scripts/offline_lab_test.py
python -I -B -X utf8 scripts/offline_lab.py --runtime "D:\lab\linux" --jobs 2
```

将路径换成本机准备的[断网运行时](OFFLINE-LAB.md)。汇总器自身 12 项测试通过。13 组客机实验全部通过，`complete=true`、`passed=true`，同名程序摘要一致。

| 分项 | 结果 |
| --- | --- |
| 隔离区与微信 | 90 次 `workspace-ctl`、15 次 `station`，工作区 72 项、微信状态与看守 31 项。看守 7 次、暂停 7 次、状态查询 1 次，模式生效 4 次 |
| 站端、PC 与 VM | 站端 143 项、PC 六包 444 项和 VM 75 项。含[切站后的任务恢复](PC-JOB-REGRANT.md)、[管道短写与回执](GATE-UPLOAD-INTERRUPT.md)和内存预留 |
| 原命令对照 | `pc` 337 组，含 4 组扩展。VM 95 组、路由 115 组、工具链 243 组。路由保留[两处报错站号修正](PC-ROUTING.md) |
| 进程和数据 | 单站五进程、三站独立重连、同步、双向续传。1 MiB 内存盘五个写入位置测试空间耗尽，共启动 33 次独立进程 |

## 包与复建

```powershell
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

两个 ZIP 和校验文件存放在 `dist/`。在 Git 工作区使用 `--git` 核对索引。源码包包含 2,118 份文件，未签名的 Windows x64 体验包包含 21 份文件。干净目录复建后分别逐字节比较。重建包内的 `station.exe` 运行 6 个单进程示例共 74 条应答，另核对第 95 至 105 组，共 1,307 次交互、104 个会话。

测试未连接真实微信、外部助手、生产主机或另一台实际电脑。真实安装、跨机配对、虚拟机桌面与物理掉电恢复仍待验收。
