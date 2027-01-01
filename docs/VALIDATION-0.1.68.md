# v0.1.68-offline 复测记录

[版本说明](RELEASE-0.1.68.md) · [场景索引](SCENARIOS.md) · [验收方法](VALIDATION.md) · [待办](../TODO.md)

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
| [三区联调](SCENARIOS.md) | 84 组、76 个脚本分项、6,493 次交互、348 个外层会话。默认 9 组，799 次交互、47 个会话 |
| [第 84 组群任务](WECHAT-GROUP-WAITING.md#第-84-组群任务) | 65 次交互、9 个会话。二号站执行一次自检，原工作区经整机与通信区两次普通迁移，主控和原群各自确认。另测成员撤权、更换主控、旧确认与错会话 |
| [资源与功能](WORKSPACE-INSTALLED-PROFILE.md) | 对照 23 组安装配置，6 组完整往返，13 组有无效资源，4 组离线额外拒绝。共 41 次 `workspace-ctl`、47 次 `station`。12 次状态查询区分省略、0、99 和保留端口 |
| [清单补发](WORKSPACE-REPUBLISH.md) | 九轮刷新计数为 `[2,0,1,4,1,0,1,0,1]`。Windows 在普通副本上实测公开文件被占用。补发前导入拒绝，关闭及再次开启后两轮均为 `8 → 21 → 21`，没有恢复旧授权 |
| [日常上传续传](VM-UPLOAD-RESUME.md) | 18 种旧记录、1 种稀疏上传、10 种暂存文件变化。异类用途与七种畸形区间在修复前误报首块。另验同长替换可在提交时检出，旧目标和用量保持不变 |
| [定向回归](../cmd/station/zones_group_waiting_test.go) | 本轮新测试在 Windows 上共 27 个顶层、94 个末级用例，均未跳过。站端 12 个顶层、42 个末级，工作区 12 个顶层、23 个末级，VM 代理 3 个顶层、29 个末级 |
| [传输与接续](PC-TRANSFER.md) | `pc_transfer_scale.py --via-vm` 实测 50,331,785 字节、7 块，上传与下载分阶段中止后接续，上传无重复写入，最终摘要一致 |
| [电脑控制面](COMPUTE-STATION-CLI.md) | 以 `--source` 指定留存的开源源码。两套程序各 21 步，输出和退出结果一致 |
| [构建与静态检查](../scripts/check.py) | 格式检查、原版函数对照、Go 单元测试和 `go vet`。Windows amd64 的 10 个及 Linux amd64、arm64 各 11 个入口。arm64 只交叉编译 |

以下命令单独执行本轮的 27 个顶层测试。顶层数、包含子测试的数量与末级数使用不同口径。末级数只统计没有子测试的项目。

```sh
go test -count=1 ./cmd/station ./workspace ./vmagent -run "^Test(GroupWaiting|HostTaskPolicyResource|InstalledProfile|OfflineRootTaskResource|OfflineRootComputeLimitsRepublish|FolderUploadResume)"
```

## 断网 Linux 客机

运行 [12 组实验](OFFLINE-LAB.md)时使用 `--jobs 2`，全部选中并通过，`failed=[]` 且 `inconsistent_binaries=[]`。每个客机均无外部网卡，不挂载宿主目录。测试使用 UID 1000，两项常驻实验中的网关为 UID 1001。

| 入口 | 本次结果 |
| --- | --- |
| `client`、`vm-cli`、`route`、`tools` | 依次为 241、95、115、243 组。第一项含 237 组直接对照和 4 组扩展。路由对照有 2 处报错站号修正。每项另核对 9 个客机 Go 测试 |
| `workspace` | `workspace-ctl` 80 次、`station` 15 次、工作区测试 31 个，含 8 个链接子例。无配对副本关闭、重复、重开、重复的改动计数为 `[1,0,1,0]`，授权保持为空 |
| `station-tests` | [三区站端 32 个顶层测试](../scripts/station_guest_tests.py)通过。含 4 个部分写入失败的原版可见结果和 4 次重开后的回退。文件大小限制只作用于测试子进程 |
| `pc-tests` | 350 个顶层测试通过。`pc` 201、`gate` 97、`pcagent` 35、`station` 5、`vmagent` 12。这里的 `station` 是包级测试，与上一行的 `cmd/station` 分开 |
| `vm-tests` | VM 代理另测 75 项，无跳过。两轮使用的 `vmagent.test` 构建摘要相同 |
| `sync` | 两轮各 6 步，8,388,685 字节的大文件按 2 块上传，转交时有 43 帧。两轮均收到 2 次进度，次数随调度变化。最终文件树和输出一致 |
| `transfer` | 共享目录 10 步、VM 4 步、跨客户端接续 3 步。两套客户端结果一致 |
| `agent`、`keep` | 单站五进程的 24 项、三站常驻的 9 项检查通过，涵盖晚加入、重连、站号与锁释放 |

Windows 主机的 Unix 符号链接子例在 Linux 运行。进度和超时分支的模拟时钟不能证明任何真实链路的实际吞吐或等待时长。整机掉电、真实微信、真实助手、SSH 配对与 Windows 更新仍需单独验收。

## 生成和复验交付包

```powershell
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

核对源文件清单、Git 索引、压缩包和各文件摘要、干净目录重新构建及 Windows 离线入口。已解压且没有 `.git` 的源码包省略 `--git`。Windows 体验包未签名。
