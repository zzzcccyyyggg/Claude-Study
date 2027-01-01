# v0.1.63-offline 复测记录

[版本说明](RELEASE-0.1.63.md) · [长期复测清单](VALIDATION.md) · [来源与边界](PROJECT-STATUS.md) · [待办](../TODO.md)

复测日期为 2027-01-02，按北京时间记录。宿主为 Windows x64、Go 1.26.11、Python 3.12.10。Linux 实跑使用一次性 QEMU amd64 客机。以下命令以仓库为工作目录。不同表格含有重复检查的内容，不能把所有数字相加当作功能数。

## 只用仓库的检查

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax
python -I -B -X utf8 scripts/check.py
python -B -X utf8 scripts/three_zones.py --all --json
python -I -B -X utf8 scripts/compute_station_control_compare.py
```

| 内容 | 结果 |
| --- | --- |
| 原版文件 | 清单 129 个文件均匹配。84 份 Python 文件通过语法检查 |
| [微信和助手](WECHAT-PARITY.md) | 124 组对照无差异。名单 18、消息 18、群聊 15、答复 11、状态 8、助手交接 37、丢弃 3、恢复 14 |
| [pc 客户端](PC-SOURCE-PARITY.md) | 237 组原版对照通过，另验 4 组保留的 JSON 扩展。命令入口 48、固定任务参数 45、图片批量 40、站点查询 22、任务操作与自检 35、共享目录 47 |
| [VM 命令](PC-VM-FILE.md) | 95 组原版对照通过。参数 23、放 11、取 9、异常回执 11、准入 18、打开 20、关机 3。测试中统一了随机复制编号，并单独验证编号格式和重试复用 |
| [三区联调](SCENARIOS.md) | 80 组、72 个脚本分项、6,089 次交互、287 个外层会话进程。默认九组仍为 799 次交互、47 个会话 |
| [三段正文和 ZIP](ASSISTANT-RESUME-REPLY.md) | 第 80 组含 89 次会话请求和 10 次目录操作，8 个外层会话。经过五轮目录迁移，保留原对话、待确认段落和 ZIP。重放确认和重复领取均拒绝 |
| [站端控制](COMPUTE-STATION-CLI.md) | 两套程序各执行 21 步，暂停、恢复、停止等状态和退出结果一致 |

本次 `check.py` 全部通过。脚本对照上述微信、pc 和 VM 的合成输入，也检查 Go 格式、13 项本地助手样例、`go test -count=1 ./...`、`go vet` 和带 VM 文件往返的中等大小实盘测试。交叉构建范围为 Windows amd64 的 10 个入口、Linux amd64 和 arm64 各 11 个入口。

## 另有本地对照材料时

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax --compare-root "<已保存的原始部署目录>"
python -I -B -X utf8 scripts/compute_station_control_compare.py --source "<开源仓库的 compute-station 目录>"
```

[原始部署](ORIGINAL-DEPLOYMENT-ARCHIVE.md)与留存副本 129 个文件逐字节相同。[开源站端](COMPUTE-STATION-LIVE.md)的 19 个入口相关文件中 13 个相同，3 个只替换导入路径，另 3 个涉及导入和排序。7 个内部包的 16 个文件均相同。这个结论只覆盖被比较的文件。服务器实时状态、作者身份和销售关系不在验证范围内。

## 断网 Linux 客机

需要本机已有的 QEMU、内核、固件和基础 initramfs。`--runtime` 指向这些文件所在的目录。脚本在 RAM 中运行临时客机，`-nic none`。检查返回中没有跳过、客机与 QEMU 退出码均为 0。缺少运行时的跳过不能算通过。

```powershell
python -I -B -X utf8 scripts/workspace_qemu_smoke.py --runtime "<运行时>"
python -I -B -X utf8 scripts/pc_source_compare.py --qemu --runtime "<运行时>"
python -I -B -X utf8 scripts/pc_vm_compare.py --qemu --runtime "<运行时>"
python -I -B -X utf8 scripts/pc_guest_tests.py --runtime "<运行时>"
python -I -B -X utf8 scripts/pc_transfer_qemu_smoke.py --runtime "<运行时>"
python -I -B -X utf8 scripts/pc_agent_qemu_smoke.py --runtime "<运行时>"
python -I -B -X utf8 scripts/pc_keep_qemu_smoke.py --runtime "<运行时>"
python -I -B -X utf8 scripts/vm_guest_tests.py --runtime "<运行时>"
python -I -B -X utf8 scripts/vm_tool_proxy_qemu.py --runtime "<运行时>" --original "<留存的原版 vm-agent ELF>"
```

| 检查 | 复测时观察到的结果 |
| --- | --- |
| [隔离区明文](ISOLATION-PARITY.md) | 版本 `5.3.30-compute55`。`workspace-ctl` 41 次，`station` 5 次。六轮名单刷新写入数为 `[2,1,3,3,3,0]`。完整导入导出为 7 和 29 个文件，筛选后为 5 和 25 个。路径拒绝、回滚及失败补写均通过 |
| [pc 与 VM 的原版对照](PC-SOURCE-PARITY.md) | 分别核对 241 和 95 组结果。每套测试的 Linux 输出与对应的 Windows 输出摘要一致。两组各自运行另外八个选择与图片批量测试。VM 组标准化结果的 SHA-256 为 `af29eeb32a557f99f6fa52ed02fd72cedd9e3d603924498f50173fe943febda9` |
| [文件与命令](../scripts/pc_guest_tests.py) | 普通用户在 320 MiB 临时文件系统中运行 `cmd/pc` 全包 140 项，并核对站端 2 项、网关 3 项和 `vmagent` 9 项文件回归 |
| [项目同步](PC-SYNC.md) | Linux 27 个顶层用例，含子测试 63 项无跳过。Windows 52 项通过，另 1 项因符号链接权限跳过，已在 Linux 上执行 |
| [共享文件夹](PC-TRANSFER-LAB.md) | 每套客户端先各运行 10 条命令、37 个请求帧。接着双方交换客户端，每个方向各 3 次接续下载、14 帧，缺块请求依次为 `[0,1]`、`[1]`、`[]` |
| [跨进程 VM 复制](PC-TRANSFER-LAB.md) | 每套再运行 4 条命令，8 帧，先放入和取回大文件，再替换客机同名文件并确认原成果保留。重名文件的随机部分单独检查 |
| [五进程](PC-AGENT-LAB.md) | 普通用户运行 `pc-agent`，独立 UID 运行网关，网关重启后重连。任务、环境、工具文件、端口状态、取消及 PID 锁释放通过 |
| [三站常驻](PC-AGENT-KEEP.md) | 二号站晚加入并单独重启。另两站仍可工作，重复进程退出码为 4，最终三把锁均释放 |
| [APT 记录](VM-AGENT-APT.md) | `vm_guest_tests.py` 共通过 75 项，无跳过。合成目录覆盖记录、持锁等待、取消、重复事件及异常恢复。没有调用真实包管理器 |
| [原版和复原 VM 工具配置](VM-TOOL-PROXIES.md) | 每份程序各 121 组初始文件，每组执行两遍，每份程序另加 13 次边界验证，合计 510 次调用。重复执行后文件稳定。这组双程序对照仅限独立配置入口 |

## 8 GiB 实盘

```powershell
python -I -B -X utf8 scripts/pc_transfer_scale.py --full
python -I -B -X utf8 scripts/pc_transfer_scale.py --via-vm --full
```

[文件传输](PC-TRANSFER.md)每轮写入 8,589,934,592 个合成字节，共 1,024 块。直接传输使用 6 个独立进程，加入 VM 文件服务后使用 8 个。同一轮在分块确认、提交确认、下载暂存和整文件校验四处中断。上行和下行各复用 1 块，重复上传写入 0 块，最后一次下载读取 0 块、只取 1 次校验结果。源文件、传输副本和最终结果的 SHA-256 均为 `0dd8938e695dea817f4defe6a74ac81d714b97ab498945d86a1053862257a4bb`。

本机实盘测试使用临时的 16 GiB 加 64 MiB 配额。默认站端配额仍为 4 GiB。`--via-vm` 使用同机内存管道、独立的客机目录和实际协议处理器。独立主机、真实 VM 镜像和断电场景仍在 [S3](../TODO.md) 中。

## 发布包

```powershell
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

`--git` 在 Git 工作树中核对索引和源码包的逐文件字节。只拿到解压后的源码时，去掉 `--git`。`--rebuild` 从空目录重建两个包并核对内容。Windows 包未签名。Linux arm64 只做交叉编译。真实微信、助手账号、主机安装和跨机配对未接入。
