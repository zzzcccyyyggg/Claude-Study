# v0.1.64-offline 复测记录

[版本说明](RELEASE-0.1.64.md) · [场景列表](SCENARIOS.md) · [长期复测说明](VALIDATION.md) · [待办](../TODO.md)

2027-01-02 北京时间，Windows x64、Go 1.26.11、Python 3.12.10。Linux 实跑使用临时 QEMU amd64 客机。以下几组的测试内容有重叠，分开报告。

## 源码和三区

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax
python -I -B -X utf8 scripts/check.py
python -B -X utf8 scripts/three_zones.py --all --json
python -I -B -X utf8 scripts/compute_station_control_compare.py
```

| 核对内容 | 结果 |
| --- | --- |
| [归档](ORIGINAL-DEPLOYMENT-ARCHIVE.md) | 129 个文件与已保存的部署目录逐字节一致。84 份 Python 通过语法检查。对照留存目录可以加 `--compare-root <目录>` |
| [三区联调](SCENARIOS.md) | 81 组、73 个脚本分项、6,281 次交互、311 个外层会话。基础九组为 799 次交互、47 个会话 |
| [微信通信区](WECHAT-PARITY.md) | 124 组原版明文对照通过，另做[八对中断轨迹](ASSISTANT-REVIEW.md)。16 条轨迹两两生成完全相同的三份原始队列文件，第 81 组导入并复核共有的八份状态，192 次交互、24 个会话 |
| [隔离区](ISOLATION-PARITY.md) | 六组原版算力站状态查询和三次目录检查。导入 7 个文件、导出和再次导入各 21 个。正常读取、损坏拒绝和恢复通过，查询没有改动索引 |
| [pc 基本命令](PC-SOURCE-PARITY.md) | 237 组原版和 4 组 JSON 扩展通过。另有 [95 组 VM 命令](PC-VM-FILE.md)通过 |
| [多站连接与端口](PC-ROUTING.md) | 115 组中 113 组逐项相同，2 组纠正其他站离线时报错的站号。退出码、站点选择、调用目标与顺序、模拟进程启动及等待时间没有其他差异 |
| [Windows 控制面](COMPUTE-STATION-CLI.md) | 开源移植版和离线版各执行 21 步，状态和退出结果匹配。另用 `--source <开源站端目录>` 核对开源文件来源，详情见[站端移植](COMPUTE-STATION-LIVE.md) |

`check.py` 已通过 Python 原始函数对照、13 个助手样例、Go 单元测试、`go vet` 和 32 个目标构建。三个构建平台为 Windows amd64 的 10 个程序、Linux amd64 和 arm64 各 11 个程序。Linux arm64 未做真机运行。

本版通过的中等文件测试为 50,331,785 字节、7 块、8 个进程、4 次计划中断。上传和下载各复用 1 块，重复上传写入 0 块，最后一次下载不读数据块，只核对 1 次整文件摘要。前一版的[本机 8 GiB 实盘记录](VALIDATION-0.1.63.md)单独保留。两者都无法证明跨机断电恢复。

## 可选的 Linux 客机测试

已有试验运行时时，可以给以下脚本追加 `--runtime <目录>`。`skipped` 不能算通过。命令和样本只在临时内存文件系统、无外部网卡的环境使用。

```powershell
python -I -B -X utf8 scripts/pc_source_compare.py --qemu
python -I -B -X utf8 scripts/pc_vm_compare.py --qemu
python -I -B -X utf8 scripts/pc_routing_compare.py --qemu
python -I -B -X utf8 scripts/pc_guest_tests.py
python -I -B -X utf8 scripts/pc_agent_qemu_smoke.py
python -I -B -X utf8 scripts/pc_keep_qemu_smoke.py
python -I -B -X utf8 scripts/pc_transfer_qemu_smoke.py
python -I -B -X utf8 scripts/workspace_qemu_smoke.py
```

三份命令对照中的 Go 输出，按各自脚本稳定序列化后，宿主与客机的 SHA-256 均一致。

| 对照脚本 | 组数 | 输出摘要 |
| --- | ---: | --- |
| `pc_source_compare.py` | 241 | `8e6bb8904ef97b53e84665788602f7d0a06e097a73fe05957061a57847192c32` |
| `pc_vm_compare.py` | 95 | `af29eeb32a557f99f6fa52ed02fd72cedd9e3d603924498f50173fe943febda9` |
| `pc_routing_compare.py` | 115 | `de28d0cd32d76241a706ad6abffe55dd1a1b2979ab14bd9ece173055f310a500` |

- `pc_guest_tests.py` 共通过 169 项，无跳过。包括 `pc` 155、`station` 2、`gate` 3、`vmagent` 9。
- [单站五进程](PC-AGENT-LAB.md)和[三站独立重连](PC-AGENT-KEEP.md)均通过。流未连接时的拒绝、中文端口登记与关闭、网关重启后的清空均符合预期。二号站重启前后均核对了三个网关的实际新增审计记录。没有监听 TCP 端口。
- [四进程传输](PC-TRANSFER-LAB.md)由两套客户端分别执行 17 步，覆盖跨客户端接续、VM 文件放取和同名冲突。对照通过。
- [隔离区客机](ISOLATION-PARITY.md)使用原版 `5.3.30-compute55` 模块。运行 `workspace-ctl` 46 次、`station` 5 次，核对名单、站点状态、索引副本、拒绝读取链接后恢复，以及资源设置失败后的回滚。全量目录从 7 个文件导出 29 个，筛选目录从 5 个文件导出 25 个。

## 发布包复核

```powershell
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

在仓库中可用 `--git` 核对索引和源码包每个文件。单独解压源码后去掉该选项。`--rebuild` 在干净目录复建源码和 Windows 包，并检验 Windows 离线程序。Windows 体验包未签名，真实微信、外部助手、系统安装、跨机配站及撤权仍待实测。
