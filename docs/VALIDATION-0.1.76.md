# v0.1.76-offline 复测记录

[本轮变化](RELEASE-0.1.76.md) · [场景索引](SCENARIOS.md) · [详细验收](VALIDATION.md) · [未完成事项](../TODO.md)

北京时间 2027-01-02。Windows x64 使用 Go 1.26.11、Python 3.12.10 和 Node.js 24.24.0，Linux 使用无网卡的 QEMU amd64 客机。表中各组有交集，不能相加推算整套产品的还原比例。

## 明文、开源与行为证据

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax
python -I -B -X utf8 scripts/workspace_agent_status_compare.py --json
python -I -B -X utf8 scripts/workspace_file_unit_compare.py --json
python -I -B -X utf8 scripts/wechat_watch_reload.py
python -B -X utf8 scripts/three_zones.py --json
python -B -X utf8 scripts/three_zones.py --all --json
python -I -B -X utf8 scripts/check.py --require-panel
```

| 核验对象 | 结果 |
| --- | --- |
| [明文归档](ORIGINAL-DEPLOYMENT-ARCHIVE.md) | 129 份文件的字节匹配，84 份 Python 通过语法检查 |
| [开源算力站](COMPUTE-STATION-LIVE.md) | 命令目录 13 个原样文件、3 个仅导入路径变化、3 个另有排序调整，内部包 16 个原样文件。两个控制程序各运行 21 步，结果对应 |
| [Windows 电脑端](STATION-VM-CAPACITY.md#样本依据) | 静态核对保存的同一份样本与 IDA 记录，确认内存预留、槽位和调度的判断位置。未执行供应方程序 |
| [隔离区](WORKSPACE-FILE-UNIT.md) | 23 次只读查询，含 6 次清单和 17 次单项状态。核对服务文件存在、缺失与无法核实。另对照[智能体](WORKSPACE-AGENT-STATUS.md)的 25 次查询、76 条记录 |
| [微信看守](WECHAT-WATCH-RELOAD.md) | 30 次合成观察，含正常轮次 21 次、空名单 7 次和关闭状态 2 次。原版对照限于抽取的纯逻辑与入口规则 |
| 三区 | 默认 9 组、799 次交互、47 个会话。完整 100 组、92 个分项、7,783 次交互、449 个会话。所有联系人、消息和数据均为合成样本 |
| 构建 | Go 单测与静态检查通过。Windows x64 构建 10 个程序，Linux amd64、arm64 各 11 个。断点传输用 50,331,785 字节样本核对 4 次中断。arm64 只做交叉构建 |

## 四种中断和恢复情形

- [第 50 组](ASSISTANT-EXEC.md)共 107 次交互。在客机已关机时，即使恢复权限也不能直接读回执。再次启动后原结果一致。
- [第 98 组](STATION-VM-CAPACITY.md)共 247 次交互、6 个会话。虚拟机和自检共用额度。检查等待、释放、取消和撤权，原任务只提交一次。
- [第 99 组](ASSISTANT-LOST-JOBS.md)共 184 次交互、10 个会话。重开工作区后仍可查单。原站进程也退出时，仅按原归属提示结果未知。不同私聊的相同提示分别确认。
- [第 100 组](WECHAT-MISSING-CHANNEL.md)共 109 次交互、6 个会话。核对原版文字分支的 4 个样例。未开通文件的原私聊在正文之后确认提示，同名联系人和旧编号均不能代收。

## 专项和面板

```powershell
go test -count=1 -v ./cmd/station ./station ./cmd/vm-agent ./vmagent ./gate ./workspace ./cmd/wxbridge ./wxbridge -run '^Test(MissingChannel|PCExecLiveRevoke|PanelTrialAfterStationChange|SlotJobBusyStationCannotSwitch|GuestCapacity|PowerReservation|GuestReservation|DesktopGuest|StationJobRegrant|PanelWorkAllocations|PanelTargetAllocation|ZoneVMGuestControlAndPolicy|ZoneVMGuestSyncPolicyAndAbort|ZoneVMGuestPolicyBeforeNextFile|FolderAccountingUpload|OfflineRootFileUnit|WatchLoop|ControlWatch)'
go test -count=1 -v ./cmd/station -run '^TestPanel'
python -I -B -X utf8 scripts/panel_examples.py --json
```

- 八个包的专项测试通过 52 个顶层测试、83 个末级用例。Windows 跳过 `TestOfflineRootFileUnitSymlinks` 和 `TestWatchLoopMovedHome`。无网 Linux 客机要求两项都通过。
- 面板通过 85 个顶层测试、97 个末级用例，无跳过。包含合成 DOM 和内存 HTTP 处理器。新测试核对[同号替换、重开草稿和过期列表](PANEL-TARGET-ALLOCATION.md)。
- [管理接口](ORIGINAL-MANAGEMENT-API-AUDIT.md#如何复查)另指定已保存的部署副本，核对 5 段服务端、18 段前端。原路由 40 条，其中 GET 12 条、POST 28 条，另有 7 条本地扩展示例，共 51 步。只执行本地样例时不声明外部副本已核对。
- 直连样本初态写为运行中，分别核验 512、1024、1535、1536 MB，总额度刚好足够时保留分配。未开放客机或已暂停时保持关机。低内存、撤权和区域同时变化的重点测试另重复 5 次。

## 旧存档升级

请把路径换成对应旧体验包中已核验的 `station.exe`。每个脚本都会检查该版文件摘要，复测在临时目录完成。

```powershell
python -I -B -X utf8 scripts/upgrade_v71.py --v71-station "D:\lab\71\station.exe"
python -I -B -X utf8 scripts/upgrade_v72.py --v72-station "D:\lab\72\station.exe"
python -I -B -X utf8 scripts/upgrade_v73.py --v73-station "D:\lab\73\station.exe"
python -I -B -X utf8 scripts/upgrade_v74.py --v74-station "D:\lab\74\station.exe"
python -I -B -X utf8 scripts/upgrade_v75.py --v75-station "D:\lab\75\station.exe"
```

| 来源 | 交互 | 外层会话 | 核验内容 |
| --- | ---: | ---: | --- |
| v0.1.71 | 142 | 20 | 旧 ZIP 领取与缺件失败记录 |
| v0.1.72 | 74 | 14 | 群聊提示、答复时间和旧统计表 |
| v0.1.73 | 170 | 19 | 旧文件回执和群聊中断处理 |
| v0.1.74 | 110 | 8 | 保留旧排序和已记录的失败，新查询按当前规则 |
| v0.1.75 | 181 | 13 | 三项已提交任务，在 20、28、31 条记录时分别升级。最终历史一致，未重复派单或通知。另核对 6 条旧记录，旧答复未补发，新答复只提示一次 |

## 断网客机

```powershell
python -I -B -X utf8 scripts/offline_lab_test.py
python -I -B -X utf8 scripts/offline_lab.py --runtime "D:\lab\linux" --jobs 2
```

将路径换成本机准备的[断网运行时](OFFLINE-LAB.md)。汇总器自身 12 项测试通过。13 组客机实验全部通过，`complete=true`、`passed=true`，同名程序摘要一致。

| 分项 | 结果 |
| --- | --- |
| 隔离区与微信 | 90 次 `workspace-ctl`、15 次 `station`，工作区 63 项、微信状态与看守 26 项。看守 7 次、暂停 7 次、状态查询 1 次，模式生效 4 次 |
| 站端、PC 与 VM | 站端 127 项、PC 六包 431 项和 VM 75 项。含[切站后的任务恢复](PC-JOB-REGRANT.md)、[管道短写与回执](GATE-UPLOAD-INTERRUPT.md)和内存预留 |
| 原命令对照 | `pc` 337 组，含 4 组扩展。VM 95 组、路由 115 组、工具链 243 组。路由保留[两处报错站号修正](PC-ROUTING.md) |
| 进程和数据 | 单站五进程、三站独立重连、同步、双向续传。1 MiB 内存盘五个写入位置测试空间耗尽，共启动 33 次独立进程 |

## 包与复建

```powershell
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

两个 ZIP 和校验文件存放在 `dist/`。在 Git 工作区使用 `--git` 核对索引。源码包包含 2,081 份文件，未签名的 Windows x64 体验包包含 21 份文件。干净目录复建后分别逐字节比较。重建包内的 `station.exe` 运行 6 个单进程示例共 74 条应答，另核对第 95 至 100 组。

测试未连接真实微信、外部助手、生产主机或另一台实际电脑。真实安装、跨机配对、虚拟机桌面与物理掉电恢复仍待验收。
