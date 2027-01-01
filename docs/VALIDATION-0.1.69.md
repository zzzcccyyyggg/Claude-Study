# v0.1.69-offline 复测记录

[版本说明](RELEASE-0.1.69.md) · [场景索引](SCENARIOS.md) · [验收方法](VALIDATION.md) · [待办](../TODO.md)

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
| [三区联调](SCENARIOS.md) | 85 组、77 个脚本分项、6,565 次交互、353 个外层会话。默认 9 组，799 次交互、47 个会话 |
| [第 85 组清单交付](WORKSPACE-FILES-DELIVERY.md) | 72 次交互、5 个会话。四个区选出两行，97 字节的 CSV 经普通迁移和工作区重启后只打包一次。核对 ZIP 条目、原文、收件归属、错误窗口和重复领取 |
| [文件清单](WORKSPACE-FILES-LIST.md) | 9 次命令行查询，其中 3 次预期拒绝。8 条混合记录列出 6 条。4 个文件导入，19 个导出及重新导入，另比较两次站端管理查询。文件内容、修改时间及索引保持不变 |
| [收件和确认中止](WECHAT-SESSION-INTERRUPT.md) | 结束临时测试进程后从磁盘恢复。收件改名前退出可以重试。确认已提交、答复未送回时退出，旧确认不会删掉下一条答复 |
| [电脑端任务](PC-TASK-OUTPUT.md) | 原版客户端对照 333 组，另有 4 组保留的 JSON 扩展。其中站点和任务相关 189 组。校验及 ZIP 专项另跑 240 组，含 174 组原版文本、48 组本地 JSON 和 18 组额外拒绝 |
| [站端领取](../cmd/station/zones_output_identity_test.go) | 直接取回与推迟取回各 28 种异常回执，均在下载或授权前拒绝。另测 4,800 次同状态轮询、明确限速后重试、旧记录重开、合法的空 VM 文件与实际生成的小图及 CSV |
| [定向回归](../cmd/station/zones_observed_cli_test.go) | Windows 36 个顶层测试、310 个末级用例通过。`cmd/pc` 16/218、`cmd/station` 14/86、`workspace` 4/4、`cmd/vm-agent` 和 `station` 各 1/1。另一个仅限 Unix 的符号链接子例由 Linux 补测 |
| [传输与接续](PC-TRANSFER.md) | `pc_transfer_scale.py --via-vm` 实测 50,331,785 字节、7 块，上传与下载分阶段中止后接续，上传无重复写入，最终摘要一致 |
| [电脑控制面](COMPUTE-STATION-CLI.md) | 以 `--source` 指定留存的开源源码。两套程序各 21 步，输出和退出结果一致 |
| [构建与静态检查](../scripts/check.py) | 格式检查、原版函数对照、Go 单元测试和 `go vet`。Windows amd64 的 10 个及 Linux amd64、arm64 各 11 个入口。arm64 只交叉编译 |

以下命令单独执行本轮的 36 个顶层测试。末级数只统计没有子测试的项目。

```sh
go test -count=1 ./cmd/pc ./cmd/station ./cmd/vm-agent ./workspace ./station -run "^Test(PCStatusDirectory|PCStatusCheckOrder|PCArchive|PCImageBatchFirstResult|PCOutputResultModes|PCOutputValidation|PCOutputPollAndBackground|FixedTable|OfflineRootFilesList|FixedOutput|ObservedCLI|DesktopFixedQueueStatus|ImageFormatsPCGateway|PCTransferHistory)"
```

全量回归首次检出空文件复制被拒。`fetchOutput` 同时服务于固定任务与普通传输，修正后由固定任务入口核对成果非空，已知大小为零的普通 VM 文件和压缩包成员仍允许复制。见[共享读取实现](../cmd/station/zones_station_jobs.go)和[空文件测试](../cmd/station/zones_vm_files_test.go)。

## 断网 Linux 客机

运行 [12 组实验](OFFLINE-LAB.md)时使用 `--jobs 2`，全部选中并通过，`failed=[]` 且 `inconsistent_binaries=[]`。每个客机均无外部网卡，不挂载宿主目录。测试使用 UID 1000，两项常驻实验中的网关为 UID 1001。

| 入口 | 本次结果 |
| --- | --- |
| `client`、`vm-cli`、`route`、`tools` | 依次为 337、95、115、243 组。第一项含 333 组直接对照和 4 组扩展。路由对照有 2 处报错站号修正。每项另核对 9 个客机 Go 测试 |
| `workspace` | `workspace-ctl` 80 次、`station` 15 次、工作区测试 35 个，含 10 个链接子例。无配对副本关闭、重复、重开、重复的改动计数为 `[1,0,1,0]`，授权保持为空 |
| `station-tests` | [三区站端 40 个顶层测试](../scripts/station_guest_tests.py)通过。含 4 个部分写入失败的原版可见结果、4 次重开后的回退、2 次会话进程中止和 6 个固定任务相关测试。文件大小限制只作用于测试子进程 |
| `pc-tests` | 369 个顶层测试通过。`pc` 217、`gate` 97、`pcagent` 35、`station` 6、`vmagent` 12、`desktop` 2。这里的 `station` 是包级测试，与上一行的 `cmd/station` 分开 |
| `vm-tests` | VM 代理另测 75 项，无跳过。两轮使用的 `vmagent.test` 构建摘要相同 |
| `sync` | 两轮各 6 步，8,388,685 字节的大文件按 2 块上传，转交时有 43 帧。两轮均收到进度，次数随调度变化。最终文件树和输出一致 |
| `transfer` | 共享目录 10 步、VM 4 步、跨客户端接续 3 步。两套客户端结果一致 |
| `agent`、`keep` | 单站五进程的 24 项、三站常驻的 9 项检查通过，涵盖晚加入、重连、站号与锁释放 |

Windows 主机的 Unix 符号链接子例在 Linux 运行。进度和超时分支的模拟时钟不能证明任何真实链路的实际吞吐或等待时长。整机掉电、真实微信、真实助手、SSH 配对与 Windows 更新仍需单独验收。

## 生成和复验交付包

```powershell
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

核对源文件清单、Git 索引、压缩包和各文件摘要、干净目录重新构建及 Windows 离线入口。已解压且没有 `.git` 的源码包省略 `--git`。Windows 体验包未签名。
