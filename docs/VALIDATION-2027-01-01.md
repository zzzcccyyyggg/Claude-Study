# 2027-01-01 复测记录

[本轮版本](RELEASE-0.1.62.md) · [通用验收步骤](VALIDATION.md) · [未验证项目](../TODO.md)

适用版本为 `v0.1.62-offline`，功能提交为 `815c2f8`。本轮在 Windows x64、Go 1.26.11 和 Python 3.12.10 下复测。Linux 实跑使用独立的 QEMU amd64 临时客机。arm64 只做交叉构建。下文命令均从仓库根目录执行，尖括号表示需替换为本地实际路径的参数。

## 只需仓库和编译工具的验证

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax
python -I -B -X utf8 scripts/check.py
python -B -X utf8 scripts/three_zones.py --all --json
python -I -B -X utf8 scripts/compute_station_control_compare.py
```

| 检查 | 观察到的结果 |
| --- | --- |
| 部署清单 | 129 个文件通过。84 份 Python 语法检查通过。单独指定保留的原始部署副本后逐字节一致 |
| 微信与助手 | `wechat_source_compare.py` 直接使用 9 个归档明文文件中的相关逻辑。名单 18、消息 18、群聊 15、答复 11、状态 8、助手交接 37，合计 107 组无差异。另有 10 条 v34 合成摘要用于回放 |
| Linux 用户端 | `pc_source_compare.py` 对照 48 组命令、45 组固定任务，另验证 4 组全局 JSON 扩展。测试不需要网关或在线账号 |
| 工程检查 | 检查格式、13 项 Orca 样例、两份源码对照、`go test -count=1 ./...` 和 `go vet`。使用离线 Go 工具链构建 Windows amd64 10 个入口、Linux amd64 和 arm64 各 11 个入口 |
| 三区联调 | 79 组全部通过，共 5,990 次交互、279 个外层会话进程。消息、联系人和助手答复使用合成数据，文件操作在临时目录执行 |
| Windows 本地控制入口 | `compute-station` 和 `compute-station-live` 每个程序执行 21 步，在不同的临时目录中比较暂停、恢复、停止的结果。未触发配对或常驻工作进程 |

`check.py --quick` 跳过跨平台构建。各个外层脚本的计数口径不同，不应简单相加作为功能覆盖率。

## 需要独立对照材料的验证

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax --compare-root "<留存的原始部署目录>"
python -I -B -X utf8 scripts/compute_station_control_compare.py --source "<开源仓库的 compute-station 目录>"
```

电脑端 19 个文件中 13 个相同，3 个只替换导入路径，3 个另有排序差异。独立的 7 个内部包共 16 个文件完全一致。详细范围见[电脑端](COMPUTE-STATION-LIVE.md)和[网关](COMPUTE-GATE-LIVE.md)。部署副本核对仅证明当前留存文件一致，不反映远端服务的实时状态。

## 断网 Linux 客机

需要自备内核、QEMU、固件和基础 initramfs。脚本在内存中生成一次性客机，不使用宿主共享目录或磁盘。下列验证均检查 `skipped=false`、`no_nic=true`、客机及 QEMU 退出码为 0。缺少运行时时的跳过不能计作通过。

```powershell
$runtime = "<本地 QEMU 运行时目录>"
python -I -B -X utf8 scripts/workspace_qemu_smoke.py --runtime "$runtime"
python -I -B -X utf8 scripts/pc_agent_qemu_smoke.py --runtime "$runtime"
python -I -B -X utf8 scripts/pc_keep_qemu_smoke.py --runtime "$runtime"
python -I -B -X utf8 scripts/vm_guest_tests.py --runtime "$runtime"
python -I -B -X utf8 scripts/vm_tool_proxy_qemu.py --runtime "$runtime" --original "<留存的 vm-agent-installed.elf>"
```

| 客机检查 | 通过条件及结果 |
| --- | --- |
| [隔离区副本](ISOLATION-PARITY.md) | 以 UID 1000 执行 26 次 `workspace-ctl` 和 2 次 `station`。原始模块版本 `5.3.30-compute55`，导入 7 个文件、导出 29 个文件。六项异常路径拒绝、三个单元的冲突回滚、重试和心跳过滤通过 |
| [单站联调](PC-AGENT-LAB.md) | 五个程序实际运行。代理为 UID 1000，网关为 UID 1001。连接状态先后为 `false, true, true, false`。两次握手、重连、任务与环境转发、工具配置、端口重置、进程和锁清理通过 |
| [三站常驻](PC-AGENT-KEEP.md) | 先开第 1、3 站，再启动第 2 站并单独重启。其余两站保持原登记。重复启动退出码 4，进程停止后三把锁均释放 |
| [VM 回归](../scripts/vm_guest_tests.py) | UID 1000、`umask 0077`，68 个顶层测试通过，无跳过。含工具安装与移除、索引补记、记录冲突、APT、环境、代理及链接约束 |
| [工具配置双程序](VM-TOOL-PROXIES.md) | 原程序与复原程序各处理 121 组初始文件，每组执行两遍，各另做 13 项保护检查，共 510 次调用。文件内容、返回位和二次运行一致 |

原始 ELF 只在摘要匹配后进入无网客机。省略 `--original` 时只跑复原程序并核对预设结果，不能作为两份程序已经比对的证据。未使用真实下载源、外部模型或系统包安装服务。

## 源码包和 Windows 体验包

```powershell
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

两个 ZIP 的权威摘要保存在 `dist/` 下同名 `.sha256` 文件中。`--git` 检查每个文件的路径、模式与 Git 索引中对应内容的原始字节，包括换行符。只有本地暂存区与待打包文件一致时才使用此选项。若从解压的源码运行，请省略该选项。

[包核验脚本](../scripts/verify_release.py)逐项比较源码字节、ZIP 成员顺序和权限、内部校验表、附带说明与全部样例。`--rebuild` 在空目录中重新编译并比较两份 ZIP 的摘要。Windows 下还运行四个重建后的程序，检查命令计划、微信桥版本、控制程序版本以及六个场景的 74 条回复。逐项检查动作顺序、投递重试与失败、预设启动错误和恢复后的状态。不同工具链或平台产生的构建结果可能不同。

## 限制

- Windows 环境缺少实际创建符号链接所需的权限，真实目录联接测试也未完成。已验证重解析点属性拒绝逻辑，另在 Linux 客机实建符号链接、硬链接和 FIFO。两种平台的验证分别记录。
- 真实微信登录、外部助手、跨机 SSH、系统服务安装、真实 VM 桌面、撤权时序和 8 GiB 往返仍见 [TODO](../TODO.md)。本轮没有更改生产环境。
