# v0.1.74-offline 复测记录

[本轮变化](RELEASE-0.1.74.md) · [场景索引](SCENARIOS.md) · [完整验收](VALIDATION.md) · [待办](../TODO.md)

北京时间 2027-01-02。Windows x64，Go 1.26.11，Python 3.12.10，Node.js 24.24.0。Linux 复测使用无网卡的 QEMU amd64 内存客机。以下各项有重叠，单列结果。

## 三区联调

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax
python -I -B -X utf8 scripts/assistant_file_results.py
python -I -B -X utf8 scripts/wechat_comm_profiles.py
python -B -X utf8 scripts/three_zones.py --all --json
python -B -X utf8 scripts/three_zones.py --json
```

- 归档 129 个文件与清单相符，84 个 Python 文件语法检查通过。微信明文对照 124 组无差异。两份电脑端控制程序与本机保留的开源文件对照各 21 步。
- [第 95 组](FIXED-FILE-MESSAGES.md#第-95-组实际文件往返)共 84 次交互、7 个外层会话。二号站并行接收打包和校验，工作区重启后分别等待，未重复提交。原 ZIP 重新解包并取回汇总。另用错误预期摘要复测一号站，只有该任务的终端显示实测值。
- [第 96 组](PANEL-COMM-CREATE.md#第-96-组连续迁移)共 77 次交互、5 个外层会话。四份整机导出均不带历史。实际给微信桥的名单与主机启用的渠道一致。二号站拒绝缺失迁移来源的请求，带本回合来源时自检成功。
- 完整联调 96 组、88 个分项、7,186 次交互、424 个外层会话。默认 9 组另测 799 次交互、47 个外层会话。

## 旧存档升级

以下三项分别需要本项目 v0.1.73、v0.1.72、v0.1.71 的 Windows x64 体验包。先解压至各自目录。每项先核对对应 `station.exe` 的摘要，只在临时目录创建合成会话。另给每份脚本传入错误摘要，三者均在复制旧程序前拒绝。新源码包不包含旧程序。

```powershell
python -I -B -X utf8 scripts/upgrade_v73.py --v73-station .\v73\Claude-Study\station.exe
python -I -B -X utf8 scripts/upgrade_v72.py --v72-station .\v72\Claude-Study\station.exe
python -I -B -X utf8 scripts/upgrade_v71.py --v71-station .\v71\Claude-Study\station.exe
```

| 旧程序 | 交互 | 外层会话 | 结果 |
| --- | ---: | ---: | --- |
| [v0.1.73](../scripts/upgrade_v73.py) | 170 | 19 | 打包、校验、解包与校验失败的旧记录未改。两端收到的旧 ZIP 逐字节相同。重新解包时才出现新提示。旧群目录按初次导入版本保留状态 |
| [v0.1.72](../scripts/upgrade_v72.py) | 74 | 14 | 已生成的统计表为 `3,1`，新查询为 `3,2`。主控提示的归档与私聊答复时间不追溯改写 |
| [v0.1.71](../scripts/upgrade_v71.py) | 142 | 20 | 三份旧 ZIP 可领取且不重复发件。重传后最长成员名 981 字节时可解包，982 和 989 字节时拒绝。缺件失败提示按发生时的版本处理 |

v0.1.73 的 `station.exe` 摘要为 `159132a9d66247f8892cd6154da4c7237ce40490ac4823abc87a9fded4ee643f`。把同一份含 8 个文件的无索引合成主机目录分别交给两个版本。旧程序导入后再升级，问题列表保持为空。新版第一次导入显示一条 `restarted`。两条路径均重开两次，无群任务、待发消息或重复中断。事件版本分别为 43 后接 44，以及两条 44。

## 面板和定向检查

```powershell
go test -count=1 -v ./cmd/station ./vmagent -run "^Test(PanelComm|FixedFile|PCArchiveReceipts|PCArchiveFailedChecksum|NativeGroupInflight|AssistantJobsOnlyCurrentTurn)"
go test -count=1 -v ./cmd/station -run "^TestPanel"
python -I -B -X utf8 scripts/offline_lab_test.py
```

| 项目 | 结果 |
| --- | --- |
| 定向 Go 测试 | 13 个顶层测试、38 个末级用例，无跳过。`cmd/station` 各为 10、35，`vmagent` 各为 3、3 |
| 全部面板测试 | 69 个顶层测试、74 个末级用例，无跳过。上面的定向检查与此处有重合 |
| [原管理页面静态取证](ORIGINAL-MANAGEMENT-API-AUDIT.md#如何复查) | 核验 5 段服务端和 18 段前端，`saved_bundles_checked=true`。原入口 40 条，含 GET 12、POST 28，扩展 7 条。复原版 47 个示例共 51 步，1 次返回 202 |
| 本机浏览器 | 没有工作区时不能创建通讯区。只有一个时自动选中。两个时未选择不能提交，选乙后只对乙建立会话。仅群主机名单显示两名成员、原模型与强度，私聊示例禁用。桌面和 360 像素宽下检查所用页面和弹窗，未见横向溢出或控制台错误 |

## 断网 Linux 客机

```powershell
python -I -B -X utf8 scripts/offline_lab.py --runtime "D:\lab\linux" --jobs 2
```

示例目录替换为[本机准备的运行时](OFFLINE-LAB.md)。13 组全部通过，`passed=true`、`complete=true`，无失败和程序摘要冲突。独立汇总检查 11 项通过，覆盖回执缺失、字段类型、错误码、恢复前后大小及构建差异。

| 项目 | 实测 |
| --- | --- |
| [微信空间耗尽](WECHAT-SESSION-ENOSPC.md) | 33 次独立进程，5 处实际返回 `ENOSPC`。正常写入 5,831 字节。只剩一页时接收标记提交后为 516 字节，最终提交和下一次恢复写入均失败。释放空间后只提示一次 |
| `station-tests` | 105 项，另核对 4 次部分写入及 4 次恢复。覆盖三种文件任务回执、校验失败和无署名群标记 |
| `pc-tests` | 406 项，网关 105、客户端 218、PC 代理 35、站端 6、VM 代理 38、桌面 4 |
| `workspace`、`vm-tests` | 工作区 43 项、VM 75 项。另有控制器检查 80 次、站端 15 次、文件通道 12 次 |
| 客户端、代理和文件 | 普通命令 337 组、VM 95 组、路由 115 组、工具 243 组。单站 24 项、三站 9 项。三次重开后文件用量按 2、2、1、1、0 MiB 变化 |

独立验证失败和跳过的区别。Windows 单独运行 `four_process_smoke.py` 会返回 0 并报告跳过。单站和三站脚本只设置无效的 `REPRO_QEMU` 时同样报告跳过。明确指定不可用的 `--runtime` 时两者均返回 2。统一脚本在上述两类缺少运行时的情况下都返回 2，未计为通过。

## 构建与发布

```powershell
python -I -B -X utf8 scripts/check.py --require-panel
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

Go 测试、静态检查和跨平台构建通过。断点传输共 50,331,785 字节、7 块，经 4 次计划中断后摘要一致，未重复写入已提交的块。移除进程搜索路径中的 Node.js 后，`--require-panel` 按预期返回 1。Linux arm64 只做交叉编译。

源码包 2,018 个文件，Windows x64 未签名体验包 21 个文件。重建后逐字节核对两个包。6 份单进程示例共 74 次应答。`portable_sessions` 另列重建包内 `station.exe` 执行第 95、96 组的结果，共 161 次交互、12 个外层会话，与完整联调重合。
