# v0.1.71-offline 复测记录

[版本说明](RELEASE-0.1.71.md) · [原版入口](ORIGINAL-MANAGEMENT-API-AUDIT.md) · [完整验收方法](VALIDATION.md) · [待办](../TODO.md)

2027-01-02 北京时间。Windows x64，Go 1.26.11、Python 3.12.10、Node.js 24.24.0。Linux 使用断网 QEMU amd64 临时客机，常规测试进程为 UID 1000。下列统计有重叠，不作为项目完成率。

## 面板与原版证据

```powershell
python -I -B -X utf8 scripts/verify_original_deployment.py --syntax
python -I -B -X utf8 scripts/panel_evidence_test.py
python -I -B -X utf8 scripts/panel_examples.py --json
node --check cmd/station/panel/panel.js
go test -count=1 ./cmd/station ./workspace -run "^Test(Panel|Locale)"
```

| 核对项 | 结果 |
| --- | --- |
| 归档 | 129 个文件摘要一致，84 个 Python 文件通过语法检查。原管理服务的两份 JS 打包文件另作本机静态核对，不计入 129 个文件 |
| 接口表 | 12 条 GET、28 条 POST。另 7 条扩展示例。47 个独立回放场景的末次请求共 51 个完成步骤，其中 1 个创建请求返回 202，其他 46 个返回 200。启动条件的准备步骤另计 |
| 可选原包 | 按[样本复查命令](ORIGINAL-MANAGEMENT-API-AUDIT.md#如何复查)另跑，`saved_bundles_checked=true`，核对服务端 4 段、前端 7 段和 40 条方法与路径。无原包模式返回 `false`。5 个脚本测试覆盖改动、漏项、重项和取证范围 |
| 面板与区域 | 80 个顶层测试、83 个末级用例通过，无跳过。`cmd/station` 59/62，`workspace` 21/21。使用 Node 运行复原版页面函数，使用 Go 内存 HTTP 请求核验表单内容 |
| 重开与刷新 | [工作区详情](PANEL-WORKSPACE-DETAIL.md)验证了服务观测与记录不一致、旧响应晚到、读失败、切换弹窗、地区默认值、内存与心跳、事件记录重开。测试不读取生产主机 |
| 名单和站端 | [微信名单](PANEL-CONTACTS.md)覆盖逐行修改、带标点旧名、失败草稿、保存回读和撤权。[站点报告](PANEL-COMPUTE-STATUS.md)以合成快照覆盖一号站的运行与取消、刷新为空、离线、过期以及与二号站状态不同的情况 |

## 实际打开页面

使用本机临时进程的 `-offline-panel demo`，浏览器仅打开本机回环地址。默认视口和 360×780 视口都检查了弹窗。表单中的名称、区域、工作区与文件都是合成值。

1. 工作区显示「运行中」及默认区域。两台站端均显示生效 ①，最多 3 台。未上报任务观测时明确留空。窄屏下档位表转为带列名的行，弹窗没有水平溢出。浏览器示例没有持续运行的任务。合成页面测试核对任务内容，长编号的实际换行仍需实测。
2. 新增群，使用逗号、顿号、分号和换行输入五名成员。切换助手清掉该行试填的模型名，保存重开仍为五人，原有主控和项目群保留。
3. 创建工作区，组合搜索 `Asia 北京` 后选择上海、中文及自定义 `1440x900`。详情回读三个字段均符合。原先输入 `799x600` 时错误显示在滚动区外，修复后重开检查，提示紧贴输入框，改为 `800x600` 时提示消失，保存和回读成功。
4. 演示通信区收到私聊自检并确认完成回执。另一次合并两张表，核对东区 15、西区 2，未匹配的丁店不计入。CSV 停在待保存状态，这一步没有模拟下载后的确认。浏览器无错误或警告日志。真实读屏软件和微信均未参与。

## 三区与交付

```powershell
python -I -B -X utf8 scripts/check.py
python -B -X utf8 scripts/three_zones.py --all --json
python -I -B -X utf8 scripts/compute_station_control_compare.py
python -B -X utf8 scripts/package_windows.py
python -I -B -X utf8 scripts/verify_release.py --git --rebuild
```

- 三区完整联调 90 组，6,834 次交互，392 个外层会话。默认入口另测 799 次交互、47 个外层会话。两个电脑端控制器分别完成 21 步。带本机开源树额外核对的结果不作为默认包内原始文件。
- [断网实验](OFFLINE-LAB.md)的 12 项全部通过。`station-tests` 72 项，含 6 项新增工作区详情测试。`pc-tests` 380 项，`vm-tests` 75 项，工作区测试 43 项。四次部分写入对应四次存档回退。三个站端进程先后启动，原隔离区与复原客户端读到的用量均为 2、2、1、1、0 MiB，两次任务列表分别有 2 项和 3 项。
- `check.py` 含 Go 测试、静态检查和 Windows x64、Linux amd64 与 arm64 构建。arm64 仅交叉编译。Windows 未签名体验包 21 个文件，74 次离线应答。源码包 1,970 个文件，按 Git 索引、摘要与干净目录重建核对。解压的源码包没有 `.git` 时省略 `--git`。
