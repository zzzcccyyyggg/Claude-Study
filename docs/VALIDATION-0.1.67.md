# v0.1.67-offline 复测记录

[版本说明](RELEASE-0.1.67.md) · [场景索引](SCENARIOS.md) · [验收方法](VALIDATION.md) · [待办](../TODO.md)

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
| [三区联调](SCENARIOS.md) | 83 组、75 个脚本分项、6,428 次交互、339 个有效外层会话。默认 9 组，799 次交互、47 个会话 |
| [第 83 组](WECHAT-ANSWER.md#第-83-组明细复核) | 43 次交互、4 个会话。二号站生成 3 行明细。普通导出和导入各 32 个文件。核对暂存、原件和索引，拒绝错聊、撤权、重复确认和其他人领取 |
| [微信答复](WECHAT-ANSWER.md) | 原有 124 组通用检查通过。另有 8 组答复专项对照，含 4 种附件提及、1 个模型提示、3 组进度消息。用六条旧版结果摘要检查 v37 导入、v38 续写、再次恢复与降版拒绝 |
| [投递失败](WECHAT-ARCHIVE-COLLISION.md) | 8 组同名冲突的无历史模式结果与原版相符，持久化情形中 4 组回滚、4 组豁免。部分写入另在下表测量 |
| [算力上限](WORKSPACE-COMPUTE-LIMITS.md) | 8 次刷新中改动的工作区数为 `[2,0,1,4,1,0,1,1]`。前两次均报告同一受阻区。关闭和重开分别导入、导出、再导入，均为 8 → 21 → 21。另有停机组件 9 组、任务策略 15 组原版对照 |
| [长扫描](PC-TRANSFER.md#长传输和下一条请求) | 新增 7 个顶层测试、17 个独立情形。模拟 6 分钟空闲，包含实际读取 256 MiB 文件、目录遍历、初次扫描、提交前复核。保留已有数据确认后的 7 个顶层测试、21 个情形 |
| [同步计划分页](PC-SYNC.md#计划页的省略值与空值) | 新增 5 个顶层测试、54 个独立情形。修复前 8 组失败，含第二页异常后仍上传和提交。修复后拒绝异常页并核对取消和未确认事务 |
| [电脑控制面](COMPUTE-STATION-CLI.md) | 以 `--source` 指定留存的开源源码。两个程序各 21 步，结果一致 |
| [电脑设置页](STATION-UI-PARITY.md) | 逐项列明 18 条路径的证据。两个离线模式共 30 次桌面状态交互，其中 22 份首页型响应返回桌面层。另有合成重连 74 次、独立进程交叉确认 14 次。未实际安装桌面或连接外部系统 |
| [构建与静态检查](../scripts/check.py) | 格式检查、原版函数对照、Go 单元测试和 `go vet`。Windows amd64 的 10 个及 Linux amd64、arm64 各 11 个入口。arm64 只交叉编译 |

## 断网 Linux 客机

运行 [12 组实验](OFFLINE-LAB.md)时使用 `--jobs 2`，全部选中并通过，`failed=[]` 且 `inconsistent_binaries=[]`。每个客机均无外部网卡，不挂载宿主目录。测试使用 UID 1000，两项常驻实验中的网关为 UID 1001。

| 入口 | 本次结果 |
| --- | --- |
| `client`、`vm-cli`、`route`、`tools` | 依次为 241、95、115、243 组。第一项含 237 组直接对照和 4 组扩展。路由对照有 2 处报错站号修正。每项另核对 9 个客机 Go 测试 |
| `workspace` | `workspace-ctl` 80 次、`station` 15 次、工作区测试 19 个，含 8 个链接子例。无配对副本关闭、重复、重开、重复的改动计数为 `[1,0,1,0]`，授权保持为空 |
| `station-tests` | [三区站端 20 个顶层测试](../scripts/station_guest_tests.py)通过。含 4 个部分写入失败的原版可见结果和 4 次重开后的回退。文件大小限制只作用于测试子进程 |
| `pc-tests` | 347 个顶层测试通过。`pc` 201、`gate` 97、`pcagent` 35、`station` 5、`vmagent` 9。这里的 `station` 是包级测试，与上一行的 `cmd/station` 分开 |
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
