# v0.1.80-offline 复测记录

[本轮变化](RELEASE-0.1.80.md) · [场景索引](SCENARIOS.md) · [验收命令](VALIDATION.md) · [未完成事项](../TODO.md)

北京时间 2027-01-02。Windows x64 使用 Go 1.26.11、Python 3.12.10、Node.js 24.24.0 和本机 Chrome。Linux 在无网卡的 QEMU amd64 客机中运行，业务进程使用普通用户身份。各集合有交集，不能相加推算还原比例。

## 从归档到三区

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax
python -I -B -X utf8 scripts/workspace_status_facts_compare.py --json
python -I -B -X utf8 scripts/wechat_recovery_hints.py
python -I -B -X utf8 scripts/panel_examples.py --json
python -I -B -X utf8 scripts/verify_scenarios.py --json
python -B -X utf8 scripts/three_zones.py --json
python -B -X utf8 scripts/three_zones.py --all --json
```

| 项目 | 可复核结果 |
| --- | --- |
| 原始部署 | 129 个文件逐字节对照本地留存目录，差异 0。84 个 Python 文件通过语法检查。公开命令校验归档清单，加 `--compare-root` 可核对另一份本地副本 |
| [系统信息](WORKSPACE-STATUS-FACTS.md) | 20 次只读查询，含 15 组原版字段对照、3 组旧结构兼容和 2 组硬链接保护。没有读取宿主机身份 |
| [群内等待确认与私聊重连](WECHAT-RECOVERY-HINTS.md) | 第 110 组单独运行 91 次交互、18 个外层会话。覆盖两种迁移、授权变化和第二次明确失败 |
| 管理面板 | 47 条路径、51 步。其中 40 条对应原管理端，7 条为离线扩展。另带保留的服务端和网页文件验证 5 段与 18 段代码 |
| 三区 | 默认 9 组、799 次交互、47 个外层会话。完整 110 组、102 个分项、9,132 次交互、616 个外层会话。目录表比对 89 个详细分项，9 种文档计数或顺序错误均被检测到 |

## 本轮专项

```powershell
go test -count=1 -json ./cmd/station ./cmd/pc ./gate ./vmproto ./vmagent ./workspace ./wxbridge -run '^Test(DiskProject|DiskRestartAndLocalChange|DiskMetadataOnlyChange|LocalMarkerCannotBeReused|LinkPlan|DiskSessionExpiryAndMarker|GuestProjectSyncRequiresSetup|GuestReplacementReleasesProject|SyncGuestFilesAcrossPlans|SyncCommit|ZoneSyncCommitReceipt|RecoveryHint|NativePrivateNotice|PausedOutput|OfflineRootRecordStatus|PanelStation|PanelTargetAllocation|PanelComputeCache|DesktopStation|PanelStoreCommitFailure|VMProject|VMSync|StationRecount)'
go test -count=1 -json ./cmd/station -run '^TestPanel'
go test -count=10 ./workspace ./cmd/station -run '^TestPanelStation(Edit|Page)'
python -I -B -X utf8 scripts/owner_http_smoke.py --json
```

- Windows 定向回归 96 个顶层测试通过、206 个末级用例通过。另有 4 个顶层或子测试需要 Unix 文件或链接语义，涉及智能体路径、核心单元、系统信息、链接目录。无网客机实际运行相关测试。
- 97 个面板顶层测试、109 个末级用例通过。第一次运行发现表单中新加的局部 `render` 被旧测试当作页面顶层函数，导致 Node.js 读取了不完整的代码。修正测试的函数定位方式后，面板组全部通过。11 个后端和 3 个内嵌页面用例重复十轮。
- [单站表单](PANEL-STATION-EDIT.md)使用 Playwright 实测两个标签页和九个宽度。10 次变更，7 次成功，3 次过期请求被拒。确认操作和恢复均保留其他设置。独立机主页面另测试两种平台、16 个宽度。两套测试均无页面异常和外站请求。
- [机主 HTTP 复测](OWNER-HTTP-CHECK.md)使用三个临时进程、四个页面和 18 条原路径。289 次请求中 105 次为预期拒绝。进程全部清理。
- [项目重复请求](PC-SYNC-RETRY.md)的四个新测试先在旧实现上失败，修复后连同超时、换连接与配置检查重复三轮。空闲中止返回空对象，重复提交仍被拒绝。时限边界核对到 1 纳秒。

## 旧存档升级

本版新增 `python -I -B -X utf8 scripts/upgrade_v79.py --v79-station PATH`。传入本项目指定版本体验包内的 `station.exe`。脚本会核对固定摘要，在临时目录中运行旧程序，不打开已有用户会话。之前的升级命令见[上一版复测](VALIDATION-0.1.79.md#旧存档升级)。

| 生成旧记录的版本 | 交互 | 外层会话 |
| --- | ---: | ---: |
| v0.1.71 | 142 | 20 |
| v0.1.72 | 74 | 14 |
| v0.1.73 | 170 | 19 |
| v0.1.74 | 110 | 8 |
| v0.1.75 | 181 | 13 |
| v0.1.76 | 292 | 56 |
| v0.1.77 | 106 | 10 |
| v0.1.78 | 599 | 73 |
| v0.1.79 | 82 | 16 |
| 合计 | 1,756 | 229 |

v0.1.79 生成群聊、私聊各两条路径，分别在第一次和第二次失败后重开。核对旧前缀未变，新收到的第二次明确失败只归档一次。

另做[新版记录交给旧版只读](WECHAT-MISSING-CHANNEL-OLD-READ.md)。共 15 次旧版尝试，12 次成功，v0.1.75 对 3 份带标记记录明确拒绝。所有副本均可交回新版再次读取。共 168 次交互，47 个成功会话。三次预期拒绝和这组反向测试不计入上表。

## 无网客机和打包

```powershell
python -I -B -X utf8 scripts/offline_lab_test.py
python -I -B -X utf8 scripts/offline_lab.py --runtime PATH --jobs 2
python -I -B -X utf8 scripts/check.py --require-panel
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

使用已有的[无网卡 Linux 运行时](OFFLINE-LAB.md)。汇总器单测 13 项。13 组客机均完成，同名程序构建摘要一致。

| 范围 | 验收结果 |
| --- | --- |
| 工作区与微信 | 90 次 `workspace-ctl` 和 15 次 `station`。工作区 97 项，核对 18 个链接子项，微信状态和看守 31 项 |
| 站端、PC、VM | 站端 189 项，PC 六包 487 项，独立 VM 75 项。客机含 Linux 文件权限、目录链接与 FIFO 专项 |
| [项目同步](PC-SYNC-OBSERVE.md) | 原有两轮各六步核对 8,388,685 字节及提交回执。新增两套客户端各三轮，发送量 24、7、0 字节。保留 6 个文件身份，按返回目录读回全部 25 字节的客机修改 |
| [跨重启上传复用](PC-UPLOAD-REUSE.md) | 三次启动共 22 条调用。两次换名复用各一帧，工作区与 PC 的每次计数相符 |
| 故障恢复 | 站点重连、后台进程、双向续传与 1 MiB 内存盘的五种空间耗尽位置。33 次独立进程核对失败前后的内容 |

Windows x64 与 Linux amd64、arm64 编译检查通过。arm64 未在实机运行。源码包 2,205 个文件，未签名的 Windows x64 包 23 个文件。重建包核对六组示例 74 条回复以及第 95 至 110 组，共 2,106 次交互和 204 个会话。另把两个 ZIP 放进新临时目录分别解开，用包内程序和脚本重新运行完整 110 组，按分项与开发副本比较。

真实账号、跨机配对、外部助手、实际系统安装及突然断电恢复仍待实测。
