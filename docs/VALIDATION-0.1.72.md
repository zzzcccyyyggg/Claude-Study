# v0.1.72-offline 复测记录

[本轮变化](RELEASE-0.1.72.md) · [运行方法](SCENARIOS.md) · [完整验收](VALIDATION.md) · [缺口](../TODO.md)

2027-01-02 北京时间。在 Windows x64 上使用 Go 1.26.11、Python 3.12.10 和 Node.js 24.24.0。Linux 使用不带网卡的临时 QEMU amd64 客机。下列测试有重叠，各项结果单列。

## 三个区的新增用例

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax
python -I -B -X utf8 scripts/wechat_unsent_notices.py
python -I -B -X utf8 scripts/assistant_archive_budget.py
python -I -B -X utf8 scripts/wechat_missing_output.py
go test -count=1 ./cmd/station ./vmagent -run "^Test(FixedZIP|PanelHostStorage|PCArchiveMemberBudget|PCArchiveRetryAfterOverlongMember|UnsentMissingNotice|ObservedIncomingDrop)"
```

| 核对项 | 结果 |
| --- | --- |
| 原版明文 | 129 个文件与清单一致，84 个 Python 文件通过语法检查。微信缺件 1 组、收件时间 4 组均与指定的原函数输出一致 |
| [第 91 组](FIXED-ZIP-PARITY.md) | 57 次交互、5 个外层会话。两次独立领取相同 ZIP，解包最长路径正好 1,024 字节。982 字节的成员在提交前被拒绝，拒绝前后会话文件相同 |
| [第 92 组](WECHAT-UNSENT-NOTICES.md) | 33 次交互、5 个会话。两次明确失败只归档一份缺件原文。撤销授权或更换联系人后，按编号、文件名和清单都不可见 |
| Go 定向测试 | 23 个顶层测试、66 个末级用例通过，没有跳过。`cmd/station` 分别为 16、44，`vmagent` 为 7、22 |

## 从上版体验包升级

这项独立对照需要本项目 **v0.1.71-offline Windows x64** 体验包里的 `station.exe`。它不在新版源码包中。以下命令中 `old` 指上版解压目录。程序只执行摘要为 `ea424c76ae77a612edd2ee2fc174cb26e3fc5b05ce78c9230ed9ff5af8560dce` 的指定文件，所有历史均在临时目录新建。

```powershell
python -I -B -X utf8 scripts/upgrade_v71.py --v71-station .\old\Claude-Study\station.exe
```

[升级脚本](../scripts/upgrade_v71.py)共完成 142 次交互、20 个外层会话。每份 ZIP 由上版打包一次，复制已关闭的测试存档后分别用新旧程序领取。两个副本的 ZIP 字节相同，保留旧时间头。再次打开已确认的会话不能重复领取。用新回合重新上传时得到以下结果。

| 成员名的最大 UTF-8 字节数 | 旧包字节数 | 新版解包 |
| ---: | ---: | --- |
| 981 | 2,274 | 成功，两份内容可读 |
| 982 | 2,276 | 明确失败，没有输出路径或下载请求 |
| 989 | 2,290 | 明确失败，没有输出路径或下载请求 |

微信侧从旧版第一次发送失败处分两路继续。一路让旧版完成第二次失败，升级后没有凭空补档。另一路在新版发生第二次失败，产生一个可读存档。读取会话摘要后比较，先前的 41 版记录保持一致，新事件按 42 版写入。

## 主机空间与面板

`python -I -B -X utf8 scripts/panel_examples.py --json` 在没有原包时仅验证本地示例。用[已保存的管理端文件](ORIGINAL-MANAGEMENT-API-AUDIT.md#如何复查)额外对照，`saved_bundles_checked=true`，共核对 5 段服务端代码、7 段前端代码，未运行原版脚本。40 条原始入口中 12 条为 GET、28 条为 POST，另有 7 个扩展示例。47 个示例共 51 个完成步骤，1 个请求返回 202。

打开 `-offline-panel demo` 复查[主机空间](PANEL-HOST-STORAGE.md)，进度条对应已用 16,880 MiB，工作区与通讯区分别为 150 和 4 MiB。修正了共用三列布局导致的容量换行。桌面与 360、320、300 像素宽度下，清单、弹窗与页面都没有横向溢出。没有点击清理。面板打包示例还显示两份入件、一次任务和一份待保存 ZIP。浏览器检查到领取入口为止，独立脚本验证实际文件和领取确认。

## 整体验收

```powershell
python -I -B -X utf8 scripts/check.py
python -B -X utf8 scripts/three_zones.py --all --json
python -B -X utf8 scripts/three_zones.py --json
python -I -B -X utf8 scripts/compute_station_control_compare.py
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

- 三区完整联调实测 92 组，84 个分项，6,924 次交互，402 个外层会话。默认九组另测 799 次交互、47 个会话。两份电脑端控制程序与本机保存的开源文件对照，各 21 步。
- `go test -count=1 -v ./cmd/station -run "^TestPanel"` 覆盖面板的 64 个顶层测试、67 个末级用例，没有跳过。它和上方专项有重合。Node.js 已在命令行可用。
- `check.py` 的 Go 测试和静态检查通过。50,331,785 字节的传输模拟 4 次中断，最终摘要一致，没有重复写入已提交的块。Windows x64、Linux amd64 和 Linux arm64 都完成构建，arm64 没有上机运行。
- 在 Windows 单独执行 `four_process_smoke.py` 返回 `skipped=true`，虽然退出码为 0，也不计为通过。多进程验证使用[断网 Linux 客机](OFFLINE-LAB.md)。

固定面板样式后重新运行全部 12 组断网实验，结果为 `passed=true`、`complete=true`，没有失败或构建不一致。首次实验期间调整过样式，产生两种 `station` 摘要，该次汇总已作废。第二轮所有使用 `station` 的实验均报告同一份程序。

| Linux 客机项目 | 实测 |
| --- | --- |
| `station-tests` | 87 项通过。包括主机空间、ZIP 路径及微信区新增 15 项。四次模拟部分写入分别回退到上次存档 |
| `pc-tests` | 387 项通过。覆盖网关 97、PC 客户端 218、PC 代理 35、站端 6、VM 文件与任务 27、桌面 4 |
| `workspace` 与 `vm-tests` | 工作区 43 项、VM 75 项。另有隔离区控制器 80 次检查、站端 15 次、文件通道 12 次 |
| 三次独立启动 | 已用空间按 2、2、1、1、0 MiB 变化。归档客户端与复原版查询均读到两项和三项任务的清单 |

Windows x64 未签名体验包包含 21 个文件，离线应答 74 次。源码包 1,985 个文件。发布前按 Git 索引、摘要和解压后的独立重建逐项检查。解压后的源码目录没有 `.git` 时省去 `--git`。
