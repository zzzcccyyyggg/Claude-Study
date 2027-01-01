# v0.1.75-offline 复测记录

[本轮变化](RELEASE-0.1.75.md) · [场景索引](SCENARIOS.md) · [完整验收](VALIDATION.md) · [未完成事项](../TODO.md)

北京时间 2027-01-02。宿主为 Windows x64，使用 Go 1.26.11、Python 3.12.10、Node.js 24.24.0。Linux 验收使用不带网卡的 QEMU amd64 客机。以下各组有重叠，不能相加作为覆盖率。所有联系人、群消息和表格均为合成样例。

## 明文与三区联调

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax
python -I -B -X utf8 scripts/workspace_agent_status_compare.py --json
python -I -B -X utf8 scripts/assistant_query_extrema.py
python -B -X utf8 scripts/three_zones.py --json
python -B -X utf8 scripts/three_zones.py --all --json
python -I -B -X utf8 scripts/check.py --require-panel
```

| 检查 | 本轮结果 |
| --- | --- |
| [服务器明文](ORIGINAL-DEPLOYMENT-ARCHIVE.md) | 129 份文件均匹配，84 份 Python 通过语法核验 |
| [工作区智能体](WORKSPACE-AGENT-STATUS.md) | 25 次独立查询。22 次与已核对的原版函数比较，76 条结果中正常 40、异常 13、未安装 23。另 3 次测试缺配置、无效 UTF-8 和配置超限。目录快照未改变 |
| [开源站端](COMPUTE-STATION-LIVE.md) | 本地已有的上游副本与复原树对照。命令目录中 13 个文件一致，3 个仅导入路径变化，3 个另有排序调整。内部包 16 个文件一致。两个控制程序各执行 21 步，结果对应 |
| 基础与完整联调 | 默认 9 组、799 次交互、47 个外层会话。完整 97 组、89 个分项、7,242 次交互、427 个外层会话 |
| [第 97 组](QUERY-TEXT-EXTREMA.md) | 二号站完成两次查询。联表前未匹配的文字行影响整列判断，单表数字仍按数值比较。工作区重开后继续等原任务。另一联系人被拒，原私聊领取两份 CSV，重开不能重复领取。共 56 次交互、3 个会话 |
| 综合检查 | Go 测试、`go vet`、脚本检查、Windows x64 的 10 个入口和 Linux amd64、arm64 各 11 个入口构建通过。50,331,785 字节合成文件经历 4 次中断，最终摘要相同。arm64 未在实机运行 |

## 面板与专项测试

```powershell
go test -count=1 -v ./cmd/station ./cmd/pc ./vmagent ./workspace ./cmd/wxbridge ./wxbridge -run "^Test(PanelComm|PanelGroup|PanelPendingCSV|PanelTrial|PanelPrivateFileSteps|StationJobSnapshot|PCStationSwitchJob|QueryExtrema|OfflineRootRecordStatus|InspectAgentTree|WatchMode|WatchStatus|StoreMode)"
go test -count=1 -v ./cmd/station -run "^TestPanel"
go test -count=3 -v ./cmd/station -run "^TestPanel(Group|PrivateFileSteps|Trial|PendingCSV|Comm)"
python -I -B -X utf8 scripts/panel_examples.py --json
```

- 六包定向回归通过 57 个顶层测试、82 个末级用例。Windows 跳过 `TestOfflineRootRecordStatusAgentUnixLinks` 与 `TestOfflineRootRecordStatusBlocksLinkedSamples/linked-tree`，链接与权限用例另在 Linux 客机检查。
- 全部面板测试通过 80 个顶层测试、92 个末级用例，无跳过。选择通讯区、群聊、换站、待领文件另连续运行三轮。
- [管理接口](ORIGINAL-MANAGEMENT-API-AUDIT.md#如何复查)另用已保存的部署副本核对 5 段服务端和 18 段前端，`saved_bundles_checked=true`。40 条原路由含 GET 12 条、POST 28 条。另有 7 条本地扩展示例。47 个示例合计 51 步。
- [群聊与换站](PANEL-GROUP-TRIAL.md)覆盖发送前名单变化、仅群模式和私聊。另五例在提交、查单或等待前切站，换页后切回原站。已提交的任务只按原编号领取。独立存档还覆盖助手启动前、提交前、取回后关闭并重开程序。主控换序和读取清单暂时失败都不消耗待领 CSV。
- 实际浏览器重开一份已切到二号站的存档。显示原群为项目组、发话人为张三、原站号为一号。此时不能继续。切回一号后沿用相同的请求编号，显示 `run → jobs → wait` 并回到原群。随后以主控私聊合表，显示 `put → put → run → jobs → wait → get`。下载的 CSV 共 33 字节，东区 15 件、西区 2 件。模拟确认后待处理清空，无控制台错误。
- [看守](WECHAT-WATCH-MODE.md)另测重放旧序号、停用、空名单、恢复、无效群与有效私聊共存、名单已空但旧快照仍为运行中。等待提示不覆盖原有状态或伪造心跳。
- [切站查单](STATION-JOB-SNAPSHOT.md)用模拟时钟验证第 12 秒到达的有效清单可以阻止提前切站。离线站端在任务交替时只读取一次清单。真实跨机延迟仍待实测。

## 旧存档升级

将下列路径换成以往各版体验包的 `station.exe`。升级脚本校验对应旧版的程序摘要，使用临时目录。旧程序不随仓库分发。

```powershell
python -I -B -X utf8 scripts/upgrade_v71.py --v71-station "D:\lab\71\station.exe"
python -I -B -X utf8 scripts/upgrade_v72.py --v72-station "D:\lab\72\station.exe"
python -I -B -X utf8 scripts/upgrade_v73.py --v73-station "D:\lab\73\station.exe"
python -I -B -X utf8 scripts/upgrade_v74.py --v74-station "D:\lab\74\station.exe"
```

| 来源 | 交互 | 外层会话 | 核对内容 |
| --- | ---: | ---: | --- |
| v0.1.71 | 142 | 20 | 缺件、投递失败和旧 ZIP 领取 |
| v0.1.72 | 74 | 14 | 群提示、上次答复时间和既有统计表 |
| v0.1.73 | 170 | 19 | 文件回执和旧群目录的中断处理 |
| v0.1.74 | 110 | 8 | 原有数值顺序和已记录的失败保持原样。旧事件版本 44 不改写。新提交的两次查询分别交付文本批次和城市、日期范围 |

## 断网客机

```powershell
python -I -B -X utf8 scripts/offline_lab_test.py
python -I -B -X utf8 scripts/offline_lab.py --runtime "D:\lab\linux" --jobs 2
```

替换为本机已有的[断网运行时](OFFLINE-LAB.md)。汇总器自身 12 项测试通过。13 组客机实验全部通过，`complete=true`、`passed=true`，同名程序摘要一致。

| 分项 | 观测 |
| --- | --- |
| 工作区与微信 | 90 次 `workspace-ctl`、15 次 `station`，工作区 56 项、存储与模式 16 项。看守 7 次、暂停状态 7 次、状态查询 1 次，新请求生效 4 次。重复、停用和空名单分别验证 |
| 站端、PC 与 VM | 站端 111 项，PC 六包 417 项，VM 75 项。含两种任务快照、JSON 解码后的零字符、站点切换和授权限制 |
| 原命令对照 | `pc` 337 组（含 4 组扩展）、VM 95 组、路由 115 组、工具链 243 组。路由保留[两项报错站号修正](PC-ROUTING.md) |
| 进程和数据 | 单站五进程、三站独立重连、同步和双向续传。微信存储空间耗尽检查在 1 MiB 内存盘的五个写入位置运行 33 次独立进程 |

## 包与复建

```powershell
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

两个 ZIP 和校验文件放在 `dist/`。源码包 2,044 份文件，Windows x64 未签名包 21 份文件。重建后分别逐字节核对。6 份单进程示例共 74 条应答。另用重建包中实际的 `station.exe` 分别执行第 95、96、97 组，交互和会话为 84 / 7、77 / 5、56 / 3。无 Git 索引的解压目录可去掉 `--git`。

测试未接入真实微信、外部助手、生产主机或另一台实际电脑。真实安装、跨机配对、虚拟机桌面与掉电后的恢复没有据此验收。
