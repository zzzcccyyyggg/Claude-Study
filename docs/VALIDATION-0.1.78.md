# v0.1.78-offline 复测记录

[本轮变化](RELEASE-0.1.78.md) · [场景索引](SCENARIOS.md) · [详细验收](VALIDATION.md) · [未完成事项](../TODO.md)

北京时间 2027-01-02。Windows x64 使用 Go 1.26.11、Python 3.12.10 和 Node.js 24.24.0。Linux 使用无网卡的 QEMU amd64 客机。各测试集合有交集，不能相加推算还原比例。

## 从档案到交互

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax
python -I -B -X utf8 scripts/workspace_port_group_compare.py --roundtrip --json
python -I -B -X utf8 scripts/owner_http_smoke.py --json
python -I -B -X utf8 scripts/wechat_echo_compare.py
python -I -B -X utf8 scripts/assistant_table_receipts.py
python -B -X utf8 scripts/three_zones.py --json
python -B -X utf8 scripts/three_zones.py --all --json
python -I -B -X utf8 scripts/check.py --require-panel
```

| 核查范围 | 实测结果 |
| --- | --- |
| [服务器归档](ORIGINAL-DEPLOYMENT-ARCHIVE.md) | 另指定保存的部署副本，逐字节核对 129 份文件，零差异。84 份 Python 通过语法检查 |
| [开源程序](COMPUTE-STATION-LIVE.md) | 命令目录 13 个原样文件，3 个仅改导入路径，3 个另有排序调整。内部包 16 个原样文件。两个控制程序各 21 步，结果对应 |
| [隔离区端口组](WORKSPACE-PORT-GROUP.md) | 59 次命令调用，含 21 次与原文一致的正常结果、32 次错误和 6 次离线专有检查。另通过站端重开验证 4 次 |
| [电脑端](STATION-OWNER.md) | 复核留存的设置页、脚本和 Windows 静态资料。4 个页面共享 3 个测试进程，覆盖 18 条原路径和两条演示操作。289 次本机 HTTP 请求中有 105 个预期拒绝，三个进程退出后工作盘均清理完毕 |
| 浏览器 | 使用 Playwright 和 Chrome 159.0.8154.113，按[可选步骤](STATION-OWNER.md#浏览器复测)验证 Windows 和 macOS 两种页面、16 种宽度、配置草稿、延迟轮询和跨页确认。旧工作盘确认返回 409，无外部页面请求或意外错误。这里两种页面都运行在 Windows 上 |
| 三区 | 默认 9 组、799 次交互、47 个会话。完整 107 组、99 个分项、8,600 次交互、551 个会话 |
| 构建 | 全量 Go 测试及静态检查通过。Windows amd64 构建 10 个程序，Linux amd64、arm64 各 11 个。arm64 仅交叉构建。50,331,785 字节传输样本经过 4 次计划中断，最终摘要一致 |

## 本次新增的两组

| 组别 | 交互 | 会话 | 观察结果 |
| --- | ---: | ---: | --- |
| [106 回显匹配](WECHAT-ECHO.md) | 191 | 29 | 提问和回显字形不同时仍能找到新答复，旧答复和文件提示不串入新请求。原正文和消息归属不变 |
| [107 表格回执](FIXED-TABLE-RECEIPTS.md) | 76 | 6 | 概览、统计、查询、转 Excel 四类任务使用对应回执。单项输入未通过检查时不占用新任务号 |

## 专项测试

```powershell
go test -count=1 -v ./cmd/station ./station ./cmd/vm-agent ./vmagent ./orca ./workspace ./cmd/pc ./cmd/workspace-ctl -run '^Test(OwnerHTTP|OperatorSession|OfflineRootPortGroup|OfflineRootCLI|ObservedEchoKey|UnicodeEcho|PCTable|FixedTable|ObservedCLIQueryPreview|ObservedCLIV39Replay|Screen|AssistantRoundTrip|MissingChannelHistory44|OfflineRootHostStatus|OfflineRetiredSummary|FixedFileMessage)'
go test -count=1 -v ./cmd/station -run '^TestPanel'
python -I -B -X utf8 scripts/panel_examples.py --json
```

- 第一条在 Windows 上通过 64 个顶层测试，192 个末级用例通过。另有两个符号链接分支 `linked-proc`、`symlinks` 只在无网 Linux 客机验证。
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
python -I -B -X utf8 scripts/wechat_echo_compare.py --v77-station "D:\lab\77\station.exe"
python -I -B -X utf8 scripts/assistant_table_receipts.py --v77-station "D:\lab\77\station.exe"
```

| 来源 | 交互 | 外层会话 | 核验内容 |
| --- | ---: | ---: | --- |
| v0.1.71 | 142 | 20 | 旧 ZIP 领取与缺件失败记录 |
| v0.1.72 | 74 | 14 | 群聊提示、答复时间和旧统计表 |
| v0.1.73 | 170 | 19 | 旧文件回执和群聊中断处理 |
| v0.1.74 | 110 | 8 | 保留旧排序和已记录的失败，新查询按当前规则 |
| v0.1.75 | 181 | 13 | 三项已提交任务，在 20、28、31 条记录时分别升级。最终历史一致，未重复派单或通知。另核对 6 条旧记录，旧答复未补发，新答复只提示一次 |
| v0.1.76 | 292 | 56 | 原整机与独立通信区的历史不被重写。旧提及保留原文，仍待确认时可以迁移。新标记只提醒一次，旧程序拒读新语义 |
| v0.1.77 | 106 | 10 | 回显旧档 30 次、4 个会话，表格旧档 76 次、6 个会话。这里只计旧版建档再由新版接手的部分 |

七版共 1,075 次交互、140 个外层会话。所有用例均在临时目录操作。

## 断网客机

```powershell
python -I -B -X utf8 scripts/offline_lab_test.py
python -I -B -X utf8 scripts/offline_lab.py --runtime "D:\lab\linux" --jobs 2
```

将路径换成本机准备的[断网运行时](OFFLINE-LAB.md)。汇总器自身 12 项测试通过。13 组客机实验全部通过，`complete=true`、`passed=true`，同名程序摘要一致。

| 分项 | 结果 |
| --- | --- |
| 隔离区与微信 | 90 次 `workspace-ctl`、15 次 `station`，工作区 78 项、微信状态与看守 31 项。看守 7 次、暂停 7 次、状态查询 1 次，模式生效 4 次 |
| 站端、PC 与 VM | 站端 156 项、PC 六包 451 项和 VM 75 项。含[切站后的任务恢复](PC-JOB-REGRANT.md)、[管道短写与回执](GATE-UPLOAD-INTERRUPT.md)和内存预留 |
| 原命令对照 | `pc` 337 组，含 4 组扩展。VM 95 组、路由 115 组、工具链 243 组。路由保留[两处报错站号修正](PC-ROUTING.md) |
| 进程和数据 | 单站五进程、三站独立重连、同步、双向续传。1 MiB 内存盘五个写入位置测试空间耗尽，共启动 33 次独立进程 |

## 包与复建

```powershell
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

两个 ZIP 和校验文件存放在 `dist/`。在 Git 工作区使用 `--git` 核对索引。源码包包含 2,142 份文件，未签名的 Windows x64 体验包包含 23 份文件。干净目录复建后分别逐字节比较。重建包内的 `station.exe` 运行 6 个单进程示例共 74 条应答，另核对第 95 至 107 组，共 1,574 次交互、139 个会话，并在解压目录再次运行电脑端 HTTP 检查。

测试未连接真实微信、外部助手、生产主机或另一台实际电脑。真实安装、跨机配对、虚拟机桌面与物理掉电恢复仍待验收。
