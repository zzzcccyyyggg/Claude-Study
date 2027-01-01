# v0.1.66-offline 复测记录

[版本说明](RELEASE-0.1.66.md) · [场景索引](SCENARIOS.md) · [验收方法](VALIDATION.md) · [待办](../TODO.md)

2027-01-02 北京时间。宿主机为 Windows x64，使用 Go 1.26.11 和 Python 3.12.10。Linux 实跑在无外部网卡、无宿主机挂载的临时 amd64 客机中进行。以下测试部分重叠，不能把行数直接相加当成功能总数。

## 主仓复测

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax
python -I -B -X utf8 scripts/check.py
python -B -X utf8 scripts/three_zones.py --all --json
python -I -B -X utf8 scripts/compute_station_control_compare.py
```

| 路径 | 结果 |
| --- | --- |
| [部署归档](ORIGINAL-DEPLOYMENT-ARCHIVE.md) | 使用 `--compare-root` 与私有留存目录核对。129 个文件逐字节一致，84 份 Python 通过语法检查 |
| [三区](SCENARIOS.md) | 全部 82 组，74 个脚本分项，6,385 次交互、335 个外层会话。默认 9 组，799 次交互、47 个会话 |
| [微信](WECHAT-PARITY.md) | 124 组明文对照。第 81 组有 8 对中断记录，192 次交互、24 个会话。第 82 组有 8 个正常存档样例，104 次交互、24 个会话。另 8 个原版写入异常均与[同名冲突](WECHAT-ARCHIVE-COLLISION.md)配对，持久化模式另测 4 组回滚和 4 组豁免 |
| [工作区](WORKSPACE-RECORD-STATUS.md) | 13 次记录查询中含 2 次预期拒绝。4 个初始文件导入，19 个文件导出再导入。另有 9 次算力站状态查询和 7 → 21 → 21 文件往返 |
| [停机组件和授权](ISOLATION-PARITY.md#停机组件和固定任务授权) | 组件选择 9 组原版输入，20 次控制器与 4 次站端调用。任务授权 15 组原版输入，30 次控制器与 15 次站端调用。含索引保护与二号站已有登记的往返 |
| [网关](../gate/control_put_test.go) | 内存管道模拟超时，验证大文件去重时保留控制连接、并行等候、断线清理和迟到回复。项目提交另测 [12 个分支](../gate/project_progress_test.go)，含整文件先验、首帧确认后写失败、关机、暂停和撤权 |
| [传输后继续请求](../cmd/pc/transfer_control_test.go) | 7 个顶层测试，21 个独立情形。模拟 6 分钟空闲。下一条请求绑定原路由，保留取消与绝对期限，丢失确认不重发。未测真实跨机长时传输 |
| [电脑控制面](COMPUTE-STATION-CLI.md) | 另用 `--source` 指向已留存开源仓库。开源移植版和离线版各执行 21 步，状态与退出结果匹配 |

`check.py` 通过 13 个助手样例、源码对照、Go 全包测试、静态检查和 32 个构建目标。Windows amd64 10 个程序，Linux amd64、arm64 各 11 个。arm64 只做交叉编译。

中等文件传输核对 50,331,785 字节、7 块、8 个进程与 4 次计划中断。上传和下载分别复用 1 块。重复上传写入 0 块。最后一次下载读取 0 块并完成整文件校验，往返摘要一致。[8 GiB 本地实盘验收](VALIDATION-0.1.63.md)沿用此前独立记录。真实跨机传输仍待测。

## 客户端行为对照

用 `python -I -B -X utf8 scripts/脚本名 --qemu --runtime <目录>` 复测下表。去掉末尾两个选项可只跑宿主。两地输出按各自脚本序列化后具有相同摘要。

| 脚本 | 范围 | SHA-256 |
| --- | --- | --- |
| [pc_source_compare.py](PC-SOURCE-PARITY.md) | 237 组明文与 4 组 JSON 扩展 | `8e6bb8904ef97b53e84665788602f7d0a06e097a73fe05957061a57847192c32` |
| [pc_vm_compare.py](PC-VM-FILE.md) | 95 组 VM 命令 | `af29eeb32a557f99f6fa52ed02fd72cedd9e3d603924498f50173fe943febda9` |
| [pc_routing_compare.py](PC-ROUTING.md) | 115 组中 113 组完全相同，2 组修正其他站离线时的提示站号 | `de28d0cd32d76241a706ad6abffe55dd1a1b2979ab14bd9ece173055f310a500` |
| [pc_toolchain_compare.py](PC-TOOLCHAIN.md) | 243 组，含 9 组中断与 17 组续读 | `e8a22dd2d45920821bd8f1089a6168b56767165440678407d9dcc2b843d59960` |

## 无网 Linux 实跑

以下脚本可以指定 `--runtime <目录>`。缺少运行时报 `skipped` 的结果不能计为通过。

```powershell
python -I -B -X utf8 scripts/pc_guest_tests.py
python -I -B -X utf8 scripts/vm_guest_tests.py
python -I -B -X utf8 scripts/pc_agent_qemu_smoke.py
python -I -B -X utf8 scripts/pc_keep_qemu_smoke.py
python -I -B -X utf8 scripts/pc_transfer_qemu_smoke.py
python -I -B -X utf8 scripts/pc_sync_qemu_smoke.py
python -I -B -X utf8 scripts/workspace_qemu_smoke.py
```

- [VM 代理](../scripts/vm_guest_tests.py)以 UID 1000 运行 75 个测试，无跳过。
- [Linux 客户端与网关](../scripts/pc_guest_tests.py)通过 335 项，无跳过。`pc` 189、`gate` 97、`pcagent` 35、`station` 5、`vmagent` 9。包括完整的 `pc` 和 `gate` 包以及选定的代理和文件传输测试。
- [五进程](PC-AGENT-LAB.md)的 24 项检查通过，验证单站常驻、重连、锁、身份、固定任务、工具清单、原版与复原端的输出续读和端口登记。清单读取仅使用临时 Linux 客机已有工具。
- [三站常驻](PC-AGENT-KEEP.md)的 9 项检查通过。验证站点晚加入、独立重连、端口冲突和锁释放。未建立 TCP 监听。
- [四进程文件交换](PC-TRANSFER-LAB.md)由两套客户端各执行 17 步。跨客户端接续、VM 文件放取、同名冲突、分块与摘要一致。
- [项目同步](PC-SYNC.md#两套客户端交替同步)两轮各 6 次命令，终端输出和文件树一致。每轮核对 12 个清单页、2 个上传块、43 个连续 VM 数据帧、2 次撤销与 4 次提交。网关两轮分别发出 3 次和 2 次进度，具体次数随处理速度变化。归档 `pc` 的 SHA-256 为 `3d293c4f3c3117c23e1e98bfb4618f84d483e108ade7a7440a3ebc1c14099e65`。
- [隔离区](ISOLATION-PARITY.md)对照 `5.3.30-compute55`。共调用 `workspace-ctl` 72 次、`station` 9 次。原有 57 + 6 次保留。新增的合成副本导入 5 个文件，导出、再导入均为 20 个文件。工作区顶层测试 14 个，含 6 个链接子例，在 Linux 中无跳过。

## 可单独复测的新增项目

```powershell
python -I -B -X utf8 scripts/workspace_component_compare.py --roundtrip --json
python -I -B -X utf8 scripts/workspace_task_policy_compare.py --roundtrip --json
python -I -B -X utf8 scripts/wechat_archive_collision.py
go test -count=1 ./gate ./station -run '^Test(ProjectCommitProgress|ProjectUploadVerifiedBytes|PCLargePut|PCShortPut)'
go test -count=1 ./cmd/pc -run '^Test(PCSyncAdmission|TransferProgressBounds|TransferControl)'
```

Windows 无法创建的符号链接样例在断网 Linux 客机补测。模拟时钟的结果仅证明处理分支，实际网络、磁盘和持续时间仍需另测。

## 发布包

```powershell
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

第一条生成源码与 Windows 体验包。第二条核对 Git 索引、文件摘要、Windows 入口和干净目录的复建结果。单独解压源码时去掉 `--git`。Windows 体验包未签名。真实账号、真实助手、跨机器配对、系统更新和断电恢复仍需专用环境。
