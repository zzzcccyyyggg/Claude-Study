# v0.1.70-offline 复测记录

[版本说明](RELEASE-0.1.70.md) · [场景索引](SCENARIOS.md) · [验收方法](VALIDATION.md) · [待办](../TODO.md)

2027-01-02 北京时间。在 Windows x64 使用 Go 1.26.11 和 Python 3.12.10。Linux 实跑使用本地 QEMU、一次性 amd64 客机、合成身份与普通副本。各项有重叠，不能直接相加估算项目完成度。

## 仓库根目录复测

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax
python -I -B -X utf8 scripts/check.py
python -B -X utf8 scripts/three_zones.py --all --json
python -I -B -X utf8 scripts/compute_station_control_compare.py
```

| 项目 | 核对结果 |
| --- | --- |
| [部署明文](ORIGINAL-DEPLOYMENT-ARCHIVE.md) | 加 `--compare-root` 后与另存的部署目录逐字节核对，129 个文件一致，84 个 Python 文件通过语法检查 |
| [三区联调](SCENARIOS.md) | 90 组、82 个脚本分项、6,834 次交互、392 个外层会话。默认 9 组、799 次交互、47 个会话 |
| [第 86 组双助手查单](PC-JOBS-DETAILS.md#第-86-组查单) | 53 次交互、2 个外层会话。一个自检成功、一个查询失败。两次提交，工作区重启后按原回合查单，整机重开后各自收取短答复 |
| [第 87 组私聊重新对齐](WECHAT-ALIGNMENT.md) | 8 组原函数配对、57 次交互、8 个会话。核对已读记录、提醒、最近问题和上次收件时间 |
| [第 88 至 90 组读屏计时](WECHAT-CONFIRMATION-CLOCK.md) | 十分钟确认 16 组，群限流 8 组，私聊无文字提醒 5 组。合计 159 次交互、29 个会话。群内拒收和是否提醒另有一次分开采时的对照。合成时钟不代表真实客户端耗时 |
| [隔离区容量和功能](WORKSPACE-HOST-STATUS.md) | 39 次 CLI 调用，其中 35 次与原函数配对、4 次预期拒绝。28 次站端调用。7 套副本均可重新打开，含保留端口组的空清单 |
| [历史配属](WORKSPACE-RETIRED-SUMMARY.md) | 33 次 CLI 调用，含 10 次静态汇总对照和 23 次预期拒绝。5 次站端调用覆盖有效目标完整往返和两种无效目标拒绝。普通汇总不能恢复已拆除工作区的授权 |
| [定向回归](../cmd/station/zones_job_details_test.go) | Windows 48 个顶层测试、70 个末级用例通过。`cmd/pc` 1/1、`cmd/station` 27/27、`cmd/vm-agent` 2/2、`vmagent` 7/7、`workspace` 7/25、`wxbridge` 4/8。另 3 个与物理符号链接有关的用例在 Linux 运行 |
| [原版客户端](PC-SOURCE-PARITY.md) | 333 组直接比对与 4 组本地 JSON 扩展。文件校验及 ZIP 专项另验 240 组。客户端与站端验证分别计数 |
| [传输与接续](PC-TRANSFER.md) | `pc_transfer_scale.py --via-vm` 实测 50,331,785 字节、7 块，上传与下载分阶段中止后接续，上传无重复写入，最终摘要一致 |
| [电脑控制面](COMPUTE-STATION-CLI.md) | 以 `--source` 指定留存的开源源码。两套程序各 21 步，输出和退出结果一致 |
| [构建与静态检查](../scripts/check.py) | 格式检查、原版函数对照、Go 单元测试和 `go vet`。Windows amd64 的 10 个及 Linux amd64、arm64 各 11 个入口。arm64 只交叉编译 |

以下命令单独运行本轮定向检查。顶层和末级计数分别统计，一个顶层用例可有多个子用例。Windows 的三个跳过项是 `TestFileAreaRecountSymlinks`、`TestOfflineRootHostStatusRefusesUnsafeInput/linked-proc` 和 `TestOfflineRootRetiredSummaryLinkedMarkers`。Windows 硬链接用例通过。

```sh
go test -count=1 ./cmd/pc ./cmd/station ./cmd/vm-agent ./workspace ./vmagent ./wxbridge -run "^Test(PCJobsDetailsAndCompactJSON|Station(Guest)?JobListDetails|StationRecountStatus|AssistantJobs|StationJobStatusBeforeWait|PrivateLostAlignment|ConfirmationClock|NoticeClock|GroupClock|Desktop(JobListDetails|RecountStatus)|OfflineRoot(HostStatus|RetiredSummary)|FileAreaRecount|FixedJobSummaries|SeenPrivateLostAlignment|SeenLostGroupCommitsFullFrame)"
```

## 修正前后

- 旧版 [`pc jobs`](PC-JOBS-DETAILS.md) 只显示状态。修正后，执行中的任务有步骤，缺文件时能看到失败提示。站端和 VM 的三字段工作负载保持兼容。
- [目录用量](VM-FOLDER-RECOUNT.md)在 5 字节配额下先写 3 字节。旧版重开后还能再写 3 字节，修正后拒绝且保留原文。下面的客机实验另验完整进程重开。
- 首次露出确认命令时过了 599 秒，读屏稳定时已过 601 秒。旧版仍转发，修正后不再接受。反过来，连续滚动五秒后才开始识别确认的请求，在第 601 秒仍有四秒可确认。
- 保留家目录拆除旧目标后，旧版会连带拒绝正常工作区的文件汇总和容量查询。修正后只有普通副本且关闭证据完整时能查看两项汇总。

## 断网 Linux 客机

运行 [12 组实验](OFFLINE-LAB.md)时使用 `--jobs 2`，全部选中并通过，`failed=[]` 且 `inconsistent_binaries=[]`。每个客机均无外部网卡，不挂载宿主目录。测试使用 UID 1000，两项常驻实验中的网关为 UID 1001。

| 入口 | 本次结果 |
| --- | --- |
| `client`、`vm-cli`、`route`、`tools` | 依次为 337、95、115、243 组。第一项含 333 组直接对照和 4 组扩展。路由对照有 2 处报错站号修正。每项另核对 9 个客机 Go 测试 |
| `workspace` | `workspace-ctl` 80 次、`station` 15 次、工作区测试 43 个，另核对 12 个链接子项。新测主机容量、历史配属和链接标记。清单变动计数为 `[1,0,1,0]` |
| `station-tests` | [三区站端](../scripts/station_guest_tests.py) 66 个顶层测试通过。含私聊对齐、三类读屏计时、任务列表与用量，保留 4 次部分写入、4 次恢复回退和两种中断时机 |
| `pc-tests` | 380 个顶层测试通过。`pc` 218、`gate` 97、`pcagent` 35、`station` 6、`vmagent` 20、`desktop` 4。其中 `station` 是包级测试，与上一行的 `cmd/station` 分开 |
| `vm-tests` | VM 代理另测 75 项，无跳过。与 `pc-tests` 使用相同摘要的 `vmagent.test` |
| `sync` | 两轮各 6 步，8,388,685 字节的大文件按 2 块上传，转交时有 43 帧。两轮均收到进度，次数随调度变化。最终文件树和输出一致 |
| `transfer` | 共享目录 10 步、VM 4 步、跨客户端接续 3 步。两套客户端结果一致。另见下方同一网关的对照 |
| `agent`、`keep` | 单站五进程的 24 项、三站常驻的 9 项检查通过，涵盖晚加入、重连、站号与锁释放 |

### 两套程序读取同一个网关

[断网客机传输实验](PC-TRANSFER-LAB.md#三次独立启动)在运行原有传输对照后，另起三套独立进程，逐次交接同一份站端文件区。

| 核对对象 | 结果 |
| --- | --- |
| 两次上传、两次删除和五对 `du`、`status` | 14 次命令。实际字节依次为 1,048,577、1,048,577、1,048,576、1,048,576、0。修正前第一次重开误报 0 MiB，修正后为 2 MiB |
| [原隔离区函数](COMPUTE-PROTO.md#原隔离区查询复原网关) | 五次在线检查对照八组字段，两侧已用空间均为 2、2、1、1、0 MiB。另有六次启动前或结束后检查返回无可用套接字 |
| [原版查单与 Go 客户端](PC-TRANSFER-LAB.md#同一个网关上的任务列表) | Go 客户端 6 次、原版查询 2 次。两次列表先后包含 2、3 项，顺序和文字一致。JSON 扩展仅显示编号、任务名和状态 |

本次重开通过正常结束进程再启动复测。整机掉电、真实微信、外部助手、跨机配对和 Windows 更新仍需单独验收。

## 生成和复验交付包

```powershell
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

核对源文件清单、Git 索引、压缩包和各文件摘要、干净目录重新构建及 Windows 离线入口。已解压且没有 `.git` 的源码包省略 `--git`。本版源码包有 1,956 个文件，Windows 体验包 21 个文件、74 次离线应答。Windows 体验包未签名。
