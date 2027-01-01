# v0.1.73-offline 复测记录

[本轮变化](RELEASE-0.1.73.md) · [运行方法](SCENARIOS.md) · [完整验收](VALIDATION.md) · [缺口](../TODO.md)

2027-01-02 北京时间。Windows x64，Go 1.26.11，Python 3.12.10，Node.js 24.24.0。Linux 用无网卡的临时 QEMU amd64 客机。各项存在重复覆盖，分开列数。

## 新增用例

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax
python -I -B -X utf8 scripts/assistant_query_cells.py
python -I -B -X utf8 scripts/wechat_model_hints.py
python -I -B -X utf8 scripts/wechat_hint_transfer.py
go test -count=1 -v ./cmd/station ./vmagent ./gate -run "^Test(PanelHostCapacity|QueryCells|ModelStatus|GroupHint|FolderAccounting)"
```

| 核对项 | 实测 |
| --- | --- |
| 原始明文 | 清单中 129 个文件逐一匹配，84 个 Python 文件语法正常。微信新增 5 对样例，比较群提示和 4 种模型切换结果。原有 124 组明文对照单列 |
| [第 93 组](QUERY-CELL-PARITY.md) | 47 次交互、2 个外层会话。拒绝微信 JSONL 入件后改发两份 JSON。二号站分别返回明细与计数。文件通道断开、重开工作区和关闭会话后仍可领取，确认后不能重领 |
| [第 94 组](WECHAT-MODEL-HINTS.md) | 54 次交互、8 个外层会话。群答复和主控提示分别确认。连续迁移后旧编号失效。两次发送失败仅留一份存档。另一分支改换主控、恢复名单后旧提示未重发 |
| Go 定向用例 | 共 29 个顶层测试、88 个末级用例，无跳过。`cmd/station` 为 13、69，`vmagent` 为 8、11，`gate` 为 8、8 |
| [目录传输计量](GATE-TRANSFER-ACCOUNTING.md) | 8 MiB 加 1 字节的文件只补末尾 1 字节，上传方向含帧共 137 字节。262,145 个相同字节压缩下载时为 621 字节。断开可留下读数，结果另验回执 |

## 旧存档升级

两次独立检查各需一份本项目的旧版 Windows x64 体验包。`v72` 和 `v71` 是各自的解压目录。脚本会先检查旧版 `station.exe` 的 SHA-256，只在临时目录创建合成历史。源码包不含旧程序或真实会话。

```powershell
python -I -B -X utf8 scripts/upgrade_v72.py --v72-station .\v72\Claude-Study\station.exe
python -I -B -X utf8 scripts/upgrade_v71.py --v71-station .\v71\Claude-Study\station.exe
```

[上版对照](../scripts/upgrade_v72.py)完成 74 次交互、14 个外层会话。使用的旧程序摘要为 `02f8373900143c4bec539c19531972c7e5c1fdb0cc486bb4314d947d95f7c44f`。同一份已关闭的存档复制后按两条路径继续，比较事件版本及旧记录。

| 操作 | 旧版先执行，再升级 | 升级后执行 |
| --- | --- | --- |
| 第二次给主控发送提示失败 | 不补造存档 | 保存原文一次，后续说明只发给主控 |
| 在答复两分钟后切换模型 | 上次答复显示“还没有” | 仍显示“2 分钟前” |
| 领取旧版已生成的表格 | 两端均交付 `3,1` | 新提交相同任务才返回 `3,2` |

[v0.1.71 对照](../scripts/upgrade_v71.py)完成 142 次交互、20 个外层会话。三份旧 ZIP 的长度分别为 2,274、2,276 和 2,290 字节。升级前后领取的内容一致，重开后不能再领。重新上传时，最长成员名为 981 字节的 ZIP 可解包，982 和 989 字节的请求被拒绝。微信缺件消息仍按[上版规则](VALIDATION-0.1.72.md#从上版体验包升级)处理。两份脚本还分别用错误摘要复测，在复制旧程序前即拒绝。

## 面板和电脑端

- [原版管理入口](ORIGINAL-MANAGEMENT-API-AUDIT.md#如何复查)对照 5 段服务端和 13 段前端代码。`saved_bundles_checked=true`。40 条入口含 GET 12 条、POST 28 条，另有 7 个扩展示例。47 个示例共 51 个完成步骤，1 个请求返回 202。静态读取原始文件，交互测试使用复原版。
- `go test -count=1 -v ./cmd/station -run "^TestPanel"` 通过 66 个顶层测试、69 个末级用例，无跳过。独立测试移除进程搜索路径中的 Node.js 后，`check.py --require-panel` 提前报错并返回 1。
- 使用桌面和 360 像素宽度查看[工作区内存](PANEL-HOST-CAPACITY.md#手动走一遍)。已占 3,072 MiB 时创建需要 15,616 MiB 的工作区，保存为停止状态。调整配额时拒绝 15,617 MiB，接受 1,153 MiB。启动后运行数为 2/4，余量为 11.1 GB。
- `scripts/compute_station_control_compare.py` 加本地开源文件路径对照两份电脑端控制程序，两份各通过 21 步。

## 整体检查

```powershell
python -I -B -X utf8 scripts/check.py --require-panel
python -B -X utf8 scripts/three_zones.py --all --json
python -B -X utf8 scripts/three_zones.py --json
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

完整联调 94 组，86 个分项，7,025 次交互、412 个外层会话。默认九组另测 799 次交互、47 个会话。

[无网 Linux 客机](OFFLINE-LAB.md)的 12 组实验均完成，`complete=true`、`passed=true`，没有失败或构建不一致。

| 项目 | 实测 |
| --- | --- |
| `station-tests` | 99 项，另测 4 次部分写入和 4 次恢复 |
| `pc-tests` | 403 项，含网关 105、PC 客户端 218、PC 代理 35、站端 6、VM 文件与任务 35、桌面 4 |
| `workspace` 与 `vm-tests` | 工作区 43 项、VM 75 项。另有控制器 80 次检查、站端 15 次、文件通道 12 次 |
| 客户端与重开 | 普通命令 337 组、VM 命令 95 组、路由 115 组、工具 243 组。三次独立启动后占用依次为 2、2、1、1、0 MiB |

初次全量 Go 测试的各包均报告成功，Windows 清理临时测试程序时文件被占用，整次命令返回 1。该次未计入通过。随后未修改业务程序，重新运行完整检查，`go test`、`go vet`、原函数对照和三个平台的构建均通过。50,331,785 字节的文件分成 7 块，经 4 次计划中断后完成传输，最终摘要相同，没有重复写入已提交的块。Linux arm64 只做交叉编译。

Windows x64 体验包未签名，包含 21 个文件。运行离线示例，核对 74 次应答。源码包有 2,003 个文件。发布校验会逐项对照 Git 索引，在新目录中从源码包重新构建并比对。
