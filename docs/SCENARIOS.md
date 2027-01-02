# 三区操作指南与场景索引

[首页](../README.md) · [待办](../TODO.md) · [110 组联调](#运行联调) · [单项复测](#单独复测某个流程) · [本机面板](#打开本机面板) · [消息示例](#单独运行消息与面板示例) · [代码入口](#三个区域如何协作) · [命令速查](#常用命令)

本页收录离线联调的详细步骤。所有命令均从仓库根目录运行。[Linux 客机的安装与核验](HOST-INSTALL.md)是独立检查，单独统计。

## 运行联调

在 Windows x64 或 Linux amd64 上安装 Go 1.26+ 和 Python 3.10+，从仓库根目录运行下列命令即可**跑完 110 组联调**。Linux arm64 仅验证过交叉编译和版本清单，尚未在该架构实测联调。

```sh
python scripts/three_zones.py --all
```

[WebP 与 BMP 解码源码及许可](../third_party/ximage/README.md)随仓库提供。构建时会从本地目录读取，无需下载 Go 模块。

完整联调使用合成数据和临时目录，按场景脚本统计为 [102 个分项](VALIDATION.md#仓库内可复测)，预期 **9,132 次交互、616 个外层会话**。

| 组别 | 核对什么 |
|---|---|
| 1–9 | 从未读私聊、配对授权到附件领取、双向续传和客机文件往返。第 3 组还核对[跨区迁移后的私聊确认提示](HOST-FILES.md#先验证四个分区) |
| 10–21 | 本地测试助手的两种 ZIP 交接、七种工作树和三种多目标配置 |
| 22–23 | 上传、提交和下载时重启工作区，微信桥断开后恢复 |
| 24–25 | 两位助手分站打包和校验，重启后临时查询一号站，默认仍选二号站 |
| 26 | [同站解包取件](ASSISTANT-FOLDER.md)，两份 ZIP 包含同名文本，重启后分别核对领到的字节 |
| 27 | [分步上传与文件管理](ASSISTANT-PUT.md)，两站各自保留目录，改名、移动和清理后按指定顺序打包，不重传附件 |
| 28 | [查询任务和客机取件](ASSISTANT-VM.md)，两位助手分开存取同名文件，再由原私聊领取 |
| 29 | [微信里按名称选择助手](ASSISTANT-ALIAS.md)，Writer 校验文件，Analyst 打包附件，重启后分别收取 |
| 30 | [把微信附件同步到客机](ASSISTANT-SYNC.md)，试运行并核对原件和覆盖前的备份 |
| 31 | [核对两台站的工具链](ASSISTANT-TOOLCHAIN.md)，检查版本差异、独立查单和重启后的记录 |
| 32 | [选择消息来源并核对收件人](ASSISTANT-MESSAGES.md)，私聊确认或取消、群提问交主控确认、原私聊领取打包附件 |
| 33 | [群任务长回复跨目录接续](ASSISTANT-REPLIES.md)，区分群内回执和主控通知，核对私聊打包、成员撤权与附件归属 |
| 34 | [从一次 ZIP 解包中选取多个文件](ASSISTANT-MULTI-GET.md)，迁移通信区后先领明细，迁移整机目录后再领摘要 |
| 35 | [二号站批量转图，迁移后逆序领取](ASSISTANT-IMAGE-BATCH.md) |
| 36 | [两张 WebP 经二号站转成 PNG，核对颜色和透明度](ASSISTANT-WEBP.md) |
| 37 | [二号站打包后暂停，跨目录恢复投递](ASSISTANT-MODE.md) |
| 38 | [关停组件后分两次迁移 ZIP 和回执](ASSISTANT-COMPONENTS.md) |
| 39 | [二号站到期后续期，恢复任务授权并从原私聊领取 ZIP](ASSISTANT-POLICY.md) |
| 40 | [取回 ZIP 后、助手答复前迁移整机](ASSISTANT-HANDOFF.md)，原私聊只领取一次 |
| 41 | [二号站先等待、再取件](ASSISTANT-DEFERRED.md)，核对取件权限和迁移后的交付 |
| 42 | [助手答复后迁移整机](ASSISTANT-COMPLETED.md)，分别验证微信桥首次检查文件前后如何领取 |
| 43 | [隔离区自动和手动换端口](ASSISTANT-PORTS.md)，恢复通信区配对，由原联系人领取二号站 ZIP |
| 44 | [二号站 ZIP 和普通工作区副本](ASSISTANT-OUTPUTS.md)，通信区重试、原私聊补取与确认 |
| 45 | [双站客机端口登记](ASSISTANT-VM-PORTS.md)，处理同号冲突、关闭、停机和跨回合查询 |
| 46 | [工作区资源不足后恢复](WORKSPACE-RESOURCES.md)，调额重启，微信桥重新连接，算力站校验新附件 |
| 47 | [二号站核对受控程序样本](ASSISTANT-SCRIPTS.md)，后台逆序收取，原私聊按提交顺序收到汇总 |
| 48 | [微信桥让出与重载](BRIDGE-WATCH.md)，恢复后只校验新增的私聊附件 |
| 49 | [正文已送达，附件继续领取](ASSISTANT-TAIL.md)，连续迁移主机和通信区目录 |
| 50 | [两位助手核对同名项目中的各自附件](ASSISTANT-EXEC.md)，检查摘要、字节数和后台取消 |
| 51 | [私聊第一段送达后迁移](ASSISTANT-PARTIAL.md)，续发第二、三段及 ZIP 领取提示 |
| 52 | [原收件清理后迁移，二号站仍能按原任务打包](ASSISTANT-INTAKE.md) |
| 53 | [两位助手在二号站复核表格，交回 CSV 和数值工作簿](ASSISTANT-TABLES.md) |
| 54 | [两位助手等待答复时迁移目录](NATIVE-TARGETS.md)，原私聊领取 ZIP |
| 55 | [失败回执、超大预览和文件改名](RETURNED-MENTIONS.md)，重启后核对原私聊收到的内容 |
| 56 | [从空主机到原私聊取件](STATION-PREFERENCES.md)，清点资源、分配分区、设置二号站并检查双向授权 |
| 57 | [跨表查询和重启后交付](ASSISTANT-JOIN.md)，两个助手分别汇总区域和门店，按原任务领取 CSV |
| 58 | [大结果只发摘要，恢复授权后交付统计表](ASSISTANT-LIMITS.md)，撤权清理失败后重启仍保持关闭 |
| 59 | [跨区交付 1 MiB 发货明细](ASSISTANT-DIRECTORY.md)，迁移微信领取提示和待确认的文件回执 |
| 60 | [两位助手共用一条微信发送队列](ASSISTANT-PENDING.md)，分段确认后查询剩余条数，重启后领取二号站生成的 ZIP |
| 61 | [二号站巡检与显式取件](ASSISTANT-POLL.md)，对照工作区最近传输、站端实测和迁移后的文件回执 |
| 62 | [群队列已满，私聊仍可自检](ASSISTANT-REFUSAL.md)，跨目录核对拒收通知、二号站答复和各自回执 |
| 63 | [旧目录缺少收件人](ASSISTANT-RECIPIENT.md)，保留有明确收件人的通知，向乙方交付二号站自检结果 |
| 64 | [微信命令回条与群提示](ASSISTANT-COMMAND-REPLY.md)，迁移后按原顺序核对收件人，再将二号站自检答复交给原私聊 |
| 65 | [原私聊补取二号站 ZIP](CLAIMS.md#站端附件如何补取)，两次切错会话或微信未确认送达后，由原联系人主动补取，核对原件和新回执 |
| 66 | [微信桥恢复后按目录打包两张图片](ASSISTANT-MEDIA-ARCHIVE.md)，隔离区只创建一个任务，主控领回 ZIP 后逐像素核对两份同名图片 |
| 67 | [一份 ZIP 分批取回同名文件](ASSISTANT-GET-SERIES.md)，图片重试时保留同屏说明，迁移后核对缺件提示和原私聊领取 |
| 68 | [递归取回项目目录](ASSISTANT-GET-TREE.md)，保留私有子目录，明确替换初稿后只交付顶层的汇总和明细 |
| 69 | [按目录上传本轮微信附件](ASSISTANT-PUT-TREE.md)，双站核对路径和大件去重，工作区重启后由二号站换序打包，原私聊领取 |
| 70 | [通信区角色与控制目录](COMM-ROLE.md)，修复两区配置，迁移后在一号站打包，防止跨区误领 |
| 71 | [撤销和补配文件通道](ASSISTANT-FILELINK.md)，保留私聊文字，恢复配对后由二号站打包原附件并交付一次 |
| 72 | [通信转发与配对](ASSISTANT-ORCALINK.md)，重启通信区并切换工作区端口，保留二号站任务及原私聊的领取权 |
| 73 | [读取通信区心跳](ASSISTANT-HEARTBEATS.md)，核对文件缺失、损坏、停机和重启，二号站只打包一次，原私聊确认 |
| 74 | [通信区模式文件](ASSISTANT-MODE-TREE.md)，模拟写入中断、人工接管、重启与恢复，原私聊领取二号站成果 |
| 75 | [待配对与取消回执](ASSISTANT-PAIR-CANCEL.md)，重发和撤销换机申请，检查已完成的任务摘要，重启后由原私聊领取 |
| 76 | [从电脑登记到微信取件](ASSISTANT-REGISTER.md)，三号站换机后拒绝旧电脑上线。隔离区重启后接回新电脑的任务，原私聊核验 ZIP |
| 77 | [目录取件中断后继续](ASSISTANT-TREE-RESUME.md)，二号站解包一次。工作区重启两次，只取缺件，原私聊反向领取三份文件 |
| 78 | [运行中刷新安装选项](ASSISTANT-HOST-REFRESH.md)，保留群聊和已配电脑，恢复私聊与站点名额，重新授权后由三号站交付 ZIP |
| 79 | [双区同名附件恢复](HOST-TWO-PENDING.md)，通信区停机后恢复两份积压任务，分别由乙区一号站和甲区二号站校验，核对回执与收件人 |
| 80 | [三段答复与附件恢复](ASSISTANT-RESUME-REPLY.md)，在答复待送和逐段确认后迁移队列，由原私聊领取二号站生成的 ZIP |
| 81 | [旧微信队列复核](ASSISTANT-REVIEW.md)，导入原版派发器生成的八对中断记录，逐段确认后保留待收取请求 |
| 82 | [原文归档与提示](ASSISTANT-REVIEW.md#待发正文连续失败)，核对私聊和群聊连续失败后的收件人、原文与提示次数 |
| 83 | [助手过程行中的明细附件](WECHAT-ANSWER.md#第-83-组明细复核)，二号站生成 CSV，普通整机迁移后原私聊确认，错聊和撤权均无法确认 |
| 84 | [群任务的两份回执](WECHAT-GROUP-WAITING.md#第-84-组群任务)，二号站完成自检，提示发给主控，答复只回原群，撤权或换人后拒绝错投 |
| 85 | [从文件通道清单到 ZIP 领取](WORKSPACE-FILES-DELIVERY.md)，按乙区配属生成 CSV，重开后核对附件和身份，拒绝跨区取件和重复确认 |
| 86 | [同一站上两个助手查单](PC-JOBS-DETAILS.md#第-86-组查单)，自检通过、表格失败，重启工作区后分别查询详情，重开整机后确认两个短答复 |
| 87 | [私聊失去对齐](WECHAT-ALIGNMENT.md)，以八组模拟画面对照原版明文中的已读基线、上次收件时间、问题和提醒 |
| 88 | [私聊及群聊的十分钟确认](WECHAT-CONFIRMATION-CLOCK.md)，比较滚动过程、读屏稳定与处理确认的时刻，覆盖超时、取消和替换 |
| 89 | [群成员的限流时间](WECHAT-CONFIRMATION-CLOCK.md)，核对滚动前后各成员的 60 秒窗口及提醒 |
| 90 | [私聊无文字提醒](WECHAT-CONFIRMATION-CLOCK.md)，核对两条无法识别的消息何时再次提醒，人工模式下的旧消息不会补发 |
| 91 | [ZIP 打包与解包](FIXED-ZIP-PARITY.md)，二号站在同一回合拒绝过长成员后接收缩短的文件名。两次独立领取的 ZIP 内容相同 |
| 92 | [缺件消息存档](WECHAT-UNSENT-NOTICES.md)，两次发送失败之间重启。验证原文、撤销授权、恢复和更换联系人 |
| 93 | [空文本与空值](QUERY-CELL-PARITY.md)，两个助手经二号站查询同一组记录。核对长列名、计数、跨回合拒绝与重开领取 |
| 94 | [模型提示迁移](WECHAT-MODEL-HINTS.md)，分开确认群答复和主控提示。核对更换主控、失败存档和私聊切换模型后的时间 |
| 95 | [文件任务回执](FIXED-FILE-MESSAGES.md)，两项任务同时交给二号站，重开后领取 ZIP 和校验结果，再取回解包文件。另查摘要不符的终端提示 |
| 96 | [通讯渠道](PANEL-COMM-CREATE.md)，四次整机迁移保留完整名单。核对仅群模式下二号站自检、私聊停用和重开 |
| 97 | [文本和数字范围](QUERY-TEXT-EXTREMA.md)，二号站处理两次查询。工作区重开后等原任务，私聊按原归属领取两份 CSV |
| 98 | [共用内存](STATION-VM-CAPACITY.md)，二号站先开虚拟机、再排自检。关机或调高额度后接续原任务，也可单独取消 |
| 99 | [提交后中断](ASSISTANT-LOST-JOBS.md)，二号站接单后丢失回执。重开时仅向原私聊提示，确认及迁移不重复派单 |
| 100 | [未开通文件时的提示](WECHAT-MISSING-CHANNEL.md)，私聊先确认正文，再单独确认原因。撤权、同号重建及重开都不能用旧回执代替新回执 |
| 101 | [旧群消息处理中断](WECHAT-GROUP-NOTICE.md)，用保存的名单和两个槽号表核实主控。只提醒一次，缺少归属证据时跳过。 |
| 102 | [群提及已滚出屏幕](WECHAT-GROUP-MENTION.md)，按七组画面确认是否漏读，保留主控与群归属，连续迁移后拒绝旧回执。 |
| 103 | [文件服务单独失败](WORKSPACE-FILE-SERVICE.md)，工作区已启动时独立记录文件服务，带历史恢复后，原私聊仍能领取待发附件。 |
| 104 | [群提醒投递失败](WECHAT-GROUP-DELIVERY.md)，两次失败后，中断提示直接结束，漏读提醒只存一次，失败说明不再触发提醒。 |
| 105 | [表格统计的日期与布尔列](TABLE-CALENDAR.md)，二号站前台和后台分别统计。不同会话不能代领，混合列保留文本。 |
| 106 | [助手回显与回复边界](WECHAT-ECHO.md)，只在识别回显时做字符归一。保留回复原字形，不把上一轮的出件提示发给当前会话。 |
| 107 | [四类表格任务的完成提示](FIXED-TABLE-RECEIPTS.md)，分别核对概览、统计、查询和转 Excel。旧任务按原记录领取，原 CSV 和工作簿保持可读。 |
| 108 | [私聊附件和磁盘提醒迁移](WECHAT-PRIVATE-NOTICES.md)，已暂停时迁移六种附件异常和低磁盘提醒，核对原收件人、顺序及撤权。 |
| 109 | [人工暂停期间的出件扫描](WECHAT-PAUSED-OUTPUTS.md)，已发布附件仍需两次稳定观察。暂停时禁止发送和领取，恢复后按原接收人确认。 |
| 110 | [群内待确认与私聊重连](WECHAT-RECOVERY-HINTS.md)。核对提示归属、已撤权收件人和失败存档。 |

- **只跑基础九组**可用 `python scripts/three_zones.py`。包含配对与撤权、跨区迁移、文件领取、双向续传和客机文件往返，共 799 次交互、47 个会话。两种命令均可加 `--json` 读取[分项统计](VALIDATION.md#仓库内可复测)。
- **手动操作面板**可先[构建 Windows x64 体验包](#打包到另一台-windows-电脑)。解压后双击 `demo.cmd`，用浏览器打开窗口打印的本机地址。需要保留记录时使用 `resume.cmd`。[常规面板](#打开本机面板)无需 Go 或 Python。

### 单独复测某个流程

**测试 ZIP 路径与时间戳**可运行 `python -I -B -X utf8 scripts/assistant_archive_budget.py`。第 91 组按 UTF-8 字节计算成员名。缩短 1 字节后，解包最长路径恰好达到 1,024 字节。

**测试私聊缺件消息**可运行 `python -I -B -X utf8 scripts/wechat_missing_output.py`。第 92 组以对话标题不一致模拟切换失败。失败消息会保存一次，后续失败说明不会递归归档。

**核对表格计数**可运行 `python -I -B -X utf8 scripts/assistant_query_cells.py`。三条输入中的备注依次为空文本、空值和普通文本。记录总数应为 3，有值的备注为 2。

**核对模型提示**可运行 `python -I -B -X utf8 scripts/wechat_hint_transfer.py`。两次迁移后确认主控提示，另测模型切换前后的上次答复时间。用 `python -I -B -X utf8 scripts/wechat_model_hints.py` 可单独复测五组明文函数。

**测试文件任务**可运行 `python -I -B -X utf8 scripts/assistant_file_results.py`。第 95 组检查原助手的等待结果与任务清单。摘要不符时不产生文件，公开列表和模拟私聊不显示实测摘要。

**测试私聊和群聊开关**可运行 `python -I -B -X utf8 scripts/wechat_comm_profiles.py`。第 96 组分别只开群聊、只开私聊、全部停用和重新双开。每次都导入一份只有普通文件的主机副本。

**测试按列取最小值与最大值**可运行 `python -I -B -X utf8 scripts/assistant_query_extrema.py`。第 97 组把未匹配的文字行也纳入类型判断，批次按文本比较，件数按数字比较。两次查询共 56 次交互、3 个外层会话。

**测试共用内存与冷启动**可分别运行 `python -I -B -X utf8 scripts/assistant_vm_capacity.py` 和 `python -I -B -X utf8 scripts/assistant_lost_jobs.py`。前者在原进程内保留正在排队的任务，后者模拟站端任务已经不可查。分别检查 247 次交互、6 个会话和 184 次交互、10 个会话。

**测试空间耗尽**需准备[断网 Linux 运行时](OFFLINE-LAB.md)。使用 `python -I -B -X utf8 scripts/offline_lab.py --runtime "D:\lab\linux" --only wechat-enospc`，把路径换成本机运行时目录。此项不计入 110 组联调。

**检查二号站失败原因与回合归属**可运行 `python -I -B -X utf8 scripts/assistant_job_details.py`。脚本对照两个回合各自的 `jobs` 和 `wait`，核对撤权与重开后的任务可见范围。

**核对跨区取件和文件内容**可运行 `python -I -B -X utf8 scripts/workspace_files_delivery.py`。测试用合成私聊提交两行 CSV，解开一号站的 ZIP 比较原始字节，并检查甲区开通自己的文件通道后仍不能领取。

**核对群任务的收件人**可运行 `python scripts/group_waiting_transfer.py`，依次经过整机和通信区迁移，验证等待提示、最终答复和两种撤权情形。

**查看隐藏过程行中的附件**可运行 `python scripts/assistant_hidden_output.py`，检查二号站生成的表格、原私聊的领取权限与确认后的重开。

**跟踪两个助手和两台算力站**可运行 `python scripts/assistant_pc.py`。Codex 在二号站后台打包两份文件，Claude 在当前站校验第三份。用 `pc jobs` 查看本轮任务，重启后核对原会话领取、错用回执与撤权处理。[查看工具请求格式](ASSISTANT-PC.md)。

**查看一批任务中有一项失败时的答复**可运行 `python scripts/assistant_scripts.py`。两个助手分别上传合成 ZIP，二号站解包后核对固定字符串。批次先收取失败项，再收取两项成功结果。原私聊按提交顺序收到三项摘要。[受控程序样本](ASSISTANT-SCRIPTS.md)只由离线校验器读取，不执行脚本。

**复测正文发完后迁移附件**可运行 `python scripts/assistant_tail.py`。二号站打包，隔离区取件，微信通信区确认正文。删除原会话后，新目录只投递剩余的领取提示，原联系人可领取一次。另可单独查看[群聊诊断](BRIDGE-GROUPDIAG.md)、[通知服务](BRIDGE-NOTIFY.md)和[敏感内容检查](BRIDGE-REDACT.md)。

**复测表格处理与交付**可运行 `python scripts/assistant_tables.py`。两位助手在二号站核对列统计，原私聊收到 CSV 和 Excel。脚本还会解开工作簿，确认数字可求和，等号开头的文本未变为公式。详见[表格回执](ASSISTANT-TABLES.md)。

**复测收件清理后的派单**可运行 `python scripts/assistant_intake.py`。两份材料经过整机迁移、到期清理和通信区迁移，二号站打包后由原私聊领取。详见[时间与所有权](ASSISTANT-INTAKE.md)。

**复测带附件的私聊答复发到一半时迁移**可运行 `python scripts/assistant_partial.py`。第一段确认且发送间隔结束后，依次迁移普通整机目录和通信区目录。恢复后只发余下两段及领取提示，文件权限同时约束剩余正文和 ZIP。[这组测试](ASSISTANT-PARTIAL.md)有 84 次交互、5 个外层会话。若送达结果不确定或仍待重试，应保留[含历史的完整备份](HOST-FILES.md)。

**复测微信桥恢复后的第一条消息**可运行 `python scripts/bridge_watch.py`。微信桥暂停收件让出桌面后，脚本检查[主机准备情况](HOST-STATUS.md)、[桌面状态](BRIDGE-STATUS.md)和[内存峰值](BRIDGE-MEMORY.md)。两次重启后，旧消息只用来定位，新增附件交给一号站校验，原私聊只确认一次。

**一次处理多张图片**可运行 `python scripts/assistant_image_batch.py`。助手把两张合成 PNG 交给二号站，逐张核对任务编号和 JPEG 尺寸。迁移通信目录后，原私聊先领竖图，再重启领取横图。[查看前后台执行和逐件领取规则](ASSISTANT-IMAGE-BATCH.md)。

**只取回 ZIP 里的部分文件**可运行 `python scripts/assistant_multi_get.py`。二号站解包三份文件，助手用一次 `pc get` 选取摘要和明细。通信区目录迁移后，原私聊先用 `/取 明细.txt` 领取 300 KiB 明细。再迁移整机目录，原私聊用 `/取 摘要.txt` 领取摘要，分别确认两个回执。[查看多文件取件规则](ASSISTANT-MULTI-GET.md)。

**跟踪助手请求打包**可运行 `python scripts/orca_tool.py`。第二轮的测试助手会提出一个只针对本轮附件的 ZIP 请求。隔离区校验入件、终端和工作区，把一次任务结果交回助手。微信通信区读到带文件名的答复后，原私聊才能领取。加 `--large` 可检查分块上传和下载。[查看请求格式和验证边界](ORCA-TOOL.md)。两次演示都使用固定测试逻辑，不连接真实模型。

**分开管理同一个联系人用的两个助手**可运行 `python scripts/orca_targets.py`。第一位私聊联系人的 Claude 使用专属工作树，Codex 继承全局设置。第二位联系人和群聊使用各自的终端。示例还会让算力站打包一份附件，再换模型并核对其他会话仍能继续。[目标表与演示步骤](ORCA-TARGETS.md)。

**检查消息落在哪个工作目录**可运行 `python scripts/orca_worktree.py`。同一个工作区可以有不同于编号的账号名。示例核对默认家目录、自定义账号、路径、名称和分支，并验证换模型时只关闭该会话自己的终端。[查看目录优先级与查询方法](ORCA-WORKTREE.md)。

**核对隔离区的终端调用**可单独运行 `python scripts/orca_cli.py`。站端实际启动临时 Orca 测试程序，完成初次提交、终端复用和第二轮自动收取。共 43 次交互、13 次 CLI 调用。演示由脚本把 ZIP 结果放入合成终端画面。[调用顺序、进程权限与限制](ORCA-PROCESS.md)说明了如何区分命令执行、助手答复和微信送达回执。

**更换工作区端口**可在[本机面板](PANEL.md#更换工作区端口)的分区详情中操作。用 `python scripts/assistant_ports.py` 复测[自动选择、手动指定、重新配对和私聊确认](ASSISTANT-PORTS.md)。

**核对答复后的文件交付**可用 `python scripts/assistant_completed.py`。脚本把同一份 ZIP 在三个时点分别迁移，确认原私聊只能领取一次。参见[答复后的迁移](ASSISTANT-COMPLETED.md)。

**分开运行等待和取件**可用 `python scripts/assistant_deferred.py`。等待完成时只有成果路径。取件时再核对站点、请求、文件权限与内容，成功后才允许迁移和领取。参见[分步取件](ASSISTANT-DEFERRED.md)。

**核对待答复成果的迁移**可运行 `python scripts/assistant_handoff.py`。它从普通整机目录恢复原私聊、助手队列和已下载的 ZIP，核对领取时没有重新运行任务。详见[目录内容和复验步骤](ASSISTANT-HANDOFF.md)。

**核对算力站续期**可运行 `python scripts/assistant_policy.py`。二号站到期时不能派单，恢复后即使切回单站模式，也能按原任务编号从受理站收取结果。

**核对跨区开关**可运行 `python scripts/assistant_components.py`。从[安装选项](HOST-FEATURES.md)查看整机能力。用[组件开关](COMPONENTS.md)模拟停用、部分生效和恢复，再检查原私聊能否领回二号站的 ZIP。

**核对人工接管**可运行 `python scripts/assistant_mode.py`。在二号站完成打包后切换到人工模式，迁移整机目录，模拟两种写入失败，再由原联系人恢复并领取同一份 ZIP。[模式时序](ASSISTANT-MODE.md) · [名单变化和会话保留](ROSTER-RELOAD.md)

**跟踪一条完整消息**可运行 `python scripts/integrated_route.py`。通信区先记住私聊和群聊的旧消息，再切回未读私聊。收到附件和说明后，主循环自动合并并派给隔离区助手。示例指定一个后台打包任务，算力站生成真实 ZIP，隔离区取回并保存。重启后，[主循环](ASSISTANT.md#主循环收取已提交的答复)按原请求编号、线程和终端句柄收取结果，无需再提交问题。再次重启后，只有原会话能确认收件。[查看 42 步的校验条件](../scripts/integrated_route.py)。屏幕文字、附件可用时间和回执均为合成观察。

**私聊附件能经隔离区送到指定客机，再交回原联系人吗？** 运行 `python scripts/vm_files.py`。两位联系人分别使用一号和二号站。示例将第一台临时客机关机后再取件，核对原文、收件人及回执。只有专用离线入口可以使用此文件服务。[查看权限、实际请求与限制](VM-FILES.md)。

**会话结束后才生成的文件交给谁？** 运行 `python scripts/turns.py`。两个联系人先后完成对话，调换名单顺序后迁移。任务结束后第 60 秒生成的文件仍交给原联系人，第 61 秒的文件留在工作区。两人的时间窗口重叠时只发提醒。[查看边界和撤权规则](TURNS.md)。

**只跑多分区示例**可直接运行 `python scripts/host_files.py`。示例使用两个工作区、两个通信区和不同的算力站。先让甲区保留待确认消息、乙区接收附件，再导出、移除源目录并恢复。最终核对站点选择、文件摘要、跨区拒领和重启回执。详见[整机目录与恢复](HOST-FILES.md)。

使用 Windows x64 包时可直接双击 `cycle.cmd` 运行[12 步自检](ASSISTANT.md#完整的-12-步自检)。第 4 步派发请求，第 9 步在同一终端收取结果，第 11 步确认原会话收到答复。

要复测上传中断，运行 `python scripts/upload_resume.py`。同一私聊的 17 MiB 附件上传一块后断线，重试只补两块。另一个小附件已全部上传，重试直接确认。两次打包结果均在下载中断后续传，原会话各确认一次。[查看上传进度和重启限制](STATION-CHUNKS.md#从上传中断继续打包)。

要复测下载中断，运行 `python scripts/resume.py`。接收进程在第一块落盘后退出，隔离区按原任务编号取回剩余内容，校验成功才可交给原会话。[查看分块记录和恢复条件](STATION-CHUNKS.md#分块中断与续传)。

要验证大文件来回传输，运行 `python scripts/results.py`。乙区把文本交给算力站打包，恢复整机备份后再领取 ZIP。原联系人可以解包核对，另一通信区即使有文件权限也不能代领。

要看三部分如何在没有操作历史时继续工作，运行 `python scripts/offer_files.py`。第一次迁移保留待领的算力站成果，第二次迁移保留原会话的确认凭据。可对照[附件目录与回执](STAGED-FILES.md)区分原版字段与本机补充信息。

有 Go 和 Python 时，在仓库根目录运行 `python scripts/workers.py`。用一条私聊附件和一条群聊提问检查三次重启后的结果，包括同一请求是否再次提交、算力站是否重复计算和答复是否进入原会话。详细步骤见[跨进程交接](WORKERS.md)。

## 打开本机面板

**要试电脑端设置**，用 `demo.cmd` 打开「电脑端设置演示」，或双击 `owner.cmd` 和 `owner-mac.cmd` 之一。两种平台使用独立临时会话，均不修改工作区已有站点。[查看操作和证据](STATION-OWNER.md)

**要试一台电脑的权限**，在工作区卡片打开「本地算力站」，再选「2 号电脑设置」。点「暂停接单」只影响这台电脑。没有可信的运行快照或仍有任务时，页面会再次询问。恢复接单保留原先的资源和授权选择。点「暂时离线」会保留配对，请求重连后仍需模拟上线。

**要核对多页操作**，在两个标签页打开同一台电脑的设置。第一张表单保存后，第二张表单再保存时应提示内容已过期。原输入仍可查看，点「放弃修改并重新读取」才会重载。详见[按站编辑](PANEL-STATION-EDIT.md)和[本机设置和队列](STATION-PREFERENCES.md)。

**首次体验**可以解压 Windows x64 包，双击 `resume.cmd`，在浏览器中打开窗口打印的本机地址。先运行自检，再试试[合并两张表](ASSISTANT-JOIN.md)或打包示例文件。运行中的工作区可在详情里[模拟内存吃紧](PANEL.md#工作区内存提示)。关闭程序后重新运行，可以看见之前的名单、校准和记录。资料以明文保存在 `%LOCALAPPDATA%\Claude-Study-Session`，只用合成内容。临时体验可双击 `demo.cmd`。

从源码运行[可保存的面板](PANEL-STORE.md)时，在仓库根目录用 PowerShell 或 Bash 执行以下命令。

```sh
go run ./cmd/station -offline-panel-store "$HOME/Claude-Study-State/demo"
```

保存目录使用仓库外的专用绝对路径，路径中不能有 `..`。使用 Windows 命令提示符时，将下文各示例中的 `$HOME` 换成 `%USERPROFILE%`。面板与命令行共用同一份本机记录，切换前先关闭占用目录的进程。要把当前通信区换到另一份测试环境，请按[原格式目录迁移](BRIDGE-FILES.md)操作。

在仓库根目录用 Go 1.26+ 启动，打开终端打印的本机地址。可运行算力站自检、打包示例文件，或点击「合并两张表」。最后一项按门店合并销量和区域表，从待确认的 CSV 显示汇总结果。**ZIP 和 CSV 先下载检查，再点「模拟确认」。** [待保存列表](PANEL.md#保存算力成果)支持刷新后重新下载。微信输入和回执都由本机模拟。

群聊可点[群聊自检](PANEL-GROUP-TRIAL.md)。按名单选择群和发话人，核对点名的小号，模拟发送。若提示已换站，在工作区的「本地算力站」切回原站，打开「待处理」再点「继续原任务」。已有任务号时直接等待并取回，不重发群消息。

自检和打包会让[隔离区助手](ASSISTANT.md)接收任务、从模拟终端读取当前任务的结果并回给原会话。连续点击两次自检可观察会话复用。在「调度状态」点 `/模型` 可查看设置。[模型切换](MODEL.md)和[旧终端处理](RELAUNCH.md)均使用本机测试数据。

在通讯区卡片打开[五点校准](CALIBRATION.md)，按图中橙色编号取点并保存。提交示例首屏，再提交下一屏，观察新增的 `/列表` 消息如何进入当前配属。重复提交同一画面不会重复派发。可以导入自己的合成 PNG 和 OCR 文字 JSON。浏览器不采集桌面。有本地模型时可按[识别面板](PANEL-OCR.md)直接识别 PNG，核对联系人和文字后再提交。

要看隔离区直接生成的文件怎样送回微信，点击「工作区出件」，再从「调度状态」查看 `/文件` 和 `/取`。运行 [多会话示例](OUTPUTS.md) 可验证同时有两人使用时只会收到提醒。用「调度状态 → /桥」查看上一条回执耗时。[投递和重启](DELIVERY.md)演示发送失败、部分送达与中断恢复。

```sh
go run ./cmd/station -offline-panel demo
```

省略 `demo` 可从空白主机开始。先创建工作区，在「本地算力站」勾选一个站点，再创建连接到该工作区的通讯区。消息默认配对，打包还需在通讯区详情单独开启文件通道。任务完成后，打开「本地算力站 → 查看站点状态」可核对版本、作业上限与最近传输字节数。[站点观测](TELEMETRY.md)使用本机网关记录。点击「调度状态」可核对排队情况、群聊状态和[附件收发记录](CLAIMS.md)。按 Ctrl+C 停止。`-offline-panel` 临时模式的记录随进程退出清空，保存模式会保留记录。详见[面板操作与 47 条本地示例](PANEL.md)。

工作区和通讯区都能通过「详情 → 出口管理」查看[共享目录](CATALOG.md)，分区停机后可跟随默认项或固定选择。更改目录时先预览受影响的分区。另有[访问预览](LOCALACCESS.md)与[宿主诊断](HOSTCHECKS.md)。目录、访问与健康状态均使用模拟记录，不包含真实连接、口令或脚本。

### 打包到另一台 Windows 电脑

体验包包含 4 个程序。第一次体验三区协作，解压后双击 `demo.cmd` 即可。其余程序可以在解压目录的命令提示符中单独检查。

| 程序 | 用途 | 体验入口 |
| --- | --- | --- |
| `station.exe` | 启动本机三区面板和联调子进程 | `demo.cmd` 使用临时示例，`resume.cmd` 可以保留记录。`owner.cmd` 和 `owner-mac.cmd` 分别演示两种电脑端设置 |
| `compute-station.exe` | 查看电脑端离线控制程序版本 | `compute-station.exe --version` |
| `workspace-ctl.exe` | 查看隔离区命令计划 | `workspace-ctl.exe --offline compute status ws02` |
| `wxbridge.exe` | 从专用演示目录查询通信区版本 | `wxbridge.exe --home "%TEMP%\Claude-Study-WX-Demo" version` |

网关、PC 代理与 VM 代理的独立构建和验证见[源码和独立程序测试](VALIDATION.md)。

运行 `python scripts/package_windows.py`，在 `dist` 下取得源码包、Windows x64 体验包和各自的 SHA-256 校验文件。解压体验包后，双击 `demo.cmd` 打开示例面板，或用 `empty.cmd` 从空白环境开始。双击 `runtime.cmd` 可直接看 17 步历史恢复与跨进程打包。用 `archives.cmd` 可查回发送失败的答复，核对 31 天后的过期清理。另附 `cycle.cmd`、`inbound.cmd`、`terminal.cmd` 和 `lifecycle.cmd`，分别演示消息处理、附件打包、助手中断和分区启动失败后的恢复。运行体验包无需 Go 或 Python。可选的截图识别需另备源码、Python 和本地模型。程序未签名，仅供本机离线测试。

## 单独运行消息与面板示例

以下是独立的 103 步示例。准备 Go 1.26+ 和 Python 3.10+，确认两者都在 PATH 中。Linux 可将 `python` 换成 `python3`。

```sh
git clone https://github.com/zzzcccyyyggg/Claude-Study.git
cd Claude-Study
python scripts/zones.py
```

脚本会执行 103 次交互，并在结束时清理测试目录。

1. 用合成截图、识别框和独立的复制文本确认新增说明，把它和两个附件合并。群消息走另一条会话。
2. 模拟助手发送时连接中断，带原请求编号重试。收到开始信号后，将两个文件送到第二台算力站，实际打包并取回 ZIP。
3. 从助手终端画面提取答复。重启后确认原私聊能通过 `/取 文件名` 领到结果，核对压缩包里的文件和字节，并验证群聊无法代领。
4. 回放管理面板请求，切换组件、站点模式与跨区通道，核对停机、改端口和撤销名单后的行为。检查合成资源和软件清单并解析诊断信息。再次启动进程，检查已确认回复不会重发。

还可以运行 `python scripts/maintenance.py`。这组 74 次交互会让隔离区更新后启动失败，保留通信区的待发回执和算力任务，重启两次再完成交付。它也会核对算力站实际收到的语言和时区。详见[维护与恢复](MAINTENANCE.md)。

要单独检验换站后的结果归属，运行 [`python scripts/jobs.py`](JOBS.md)。它会在一号站提交打包任务，改选二号站后从原站取回结果，再从原私聊领取 ZIP 并逐字节比对附件。

## 三个区域如何协作

```mermaid
flowchart LR
    M["私聊 / 群聊事件"] --> W["微信通信区 · wxbridge"]
    W -->|核对联系人与工作区| R["工作区管理 · workspace"]
    R --> Q["隔离区 · Orca 会话队列"]
    Q --> D{"工作区决定"}
    D -->|文字回复| B["发件箱与回执"]
    D -->|固定任务| G["站点选择 · compute-gate"]
    G <--> S["电脑端 · station"]
    S --> T["临时文件与固定任务"]
    S -.独立的 VM 通道.-> V["vm-agent"]
    T --> B
    B -->|原会话与文件领取| W
```

| 读代码的顺序 | 能看到的行为 | 入口 |
| --- | --- | --- |
| 1. 管理两个分区 | 工作区分配、通信区绑定、联系人、配对、站点与撤权 | [工作区](WORKSPACE.md) · [管理操作](CONTROL.md) · [面板请求](PANEL.md) · [配对与巡检](PAIRING-LOOP.md) · [容量](INVENTORY.md) · [主机检查](HOST-STATUS.md) · [依赖](PACKAGES.md) · [智能体维护](SETUP.md) · [文件状态](FILES.md) |
| 2. 接收微信事件 | 辨别方向、群内提及、附件合并、识别结果复核、去重 | [微信通信](WXBRIDGE.md) · [启动与重载](BRIDGE-WATCH.md) · [气泡](BUBBLES.md) · [可选 OCR](OCR.md) · [诊断](DIAGNOSTICS.md) · [文件诊断](FILEDIAG.md) |
| 3. 在隔离区处理 | 私聊与群聊使用不同会话，排队、重试、中断和恢复后确认 | [Orca](ORCA.md) · [CLI 实测](ORCA-PROCESS.md) · [终端回执](BACKEND.md) · [答复提取](SCREEN.md) |
| 4. 选择电脑并执行 | 策略判断、上传、排队、等待和下载结果 | [站端接入](../cmd/station/zones_station.go) · [算力协议帧](COMPUTE-PROTO.md) · [四个程序](ARCHITECTURE.md) |
| 5. 交付结果 | 文件稳定检查、外发规则、按会话领取和回执 | [跨区文件](XFER.md) · [领取](../cmd/station/zones_files.go) · [发送核对](CHAT.md) · [恢复](STORE.md) |

三部分联调使用匿名管道连接网关和独立的本地站端进程。通信区与隔离区之间的文件在本机临时目录读写。独立的跨进程测试覆盖 [compute-gate](../cmd/compute-gate/main.go)、[pc-agent](../cmd/pc-agent/main_linux.go)、[station](../cmd/station/main.go) 和 [vm-agent](../cmd/vm-agent/main.go)。两种测试的入口和范围见[验证记录](VALIDATION.md)。

## 常用命令

| 目的 | 仓库根目录下的命令 |
| --- | --- |
| [后台作业](STATION-JOBS.md)、撤权、切换电脑与原站领取 | `python scripts/jobs.py` |
| [微信查询助手状态与停止排队](TERMINAL.md) | `python scripts/terminal.py` |
| [两类分区的分阶段启动、失败与重试](LIFECYCLE.md) | `python scripts/lifecycle.py` |
| [并行私聊和群聊，重启后继续等待原回合](WORKERS.md) | `python scripts/workers.py` |
| [导出通信区、独立导入并跨区完成打包](BRIDGE-FILES.md) | `python scripts/bridge_files.py` |
| [四个分区和站点一起迁移，核对两种恢复方式](HOST-FILES.md) | `python scripts/host_files.py` |
| [从私聊选站、打包和领取结果](ASSISTANT-STATIONS.md) | `python scripts/assistant_stations.py` |
| [双站工具链清单、任务输出和附件交付](ASSISTANT-TOOLCHAIN.md) | `python scripts/assistant_toolchain.py` |
| [微信待发正文连续失败](ASSISTANT-REVIEW.md#待发正文连续失败) | `python -I -B -X utf8 scripts/wechat_failure_compare.py` |
| [混合配置导入](WORKSPACE-INSTALLED-PROFILE.md) | `python -I -B -X utf8 scripts/workspace_installed_profile_compare.py --roundtrip --json` |
| [文件通道清单](WORKSPACE-FILES-LIST.md) | `python -I -B -X utf8 scripts/workspace_files_list_compare.py --roundtrip --json` |
| [主机容量与功能](WORKSPACE-HOST-STATUS.md) | `python -I -B -X utf8 scripts/workspace_host_status_compare.py --roundtrip --json` |
| [私聊失去对齐](WECHAT-ALIGNMENT.md) | `python -I -B -X utf8 scripts/wechat_alignment_compare.py` |
| [十分钟确认](WECHAT-CONFIRMATION-CLOCK.md) | `python -I -B -X utf8 scripts/wechat_confirmation_clock.py` |
| [群聊限流](WECHAT-CONFIRMATION-CLOCK.md) | `python -I -B -X utf8 scripts/wechat_group_clock.py` |
| [私聊无文字提醒](WECHAT-CONFIRMATION-CLOCK.md) | `python -I -B -X utf8 scripts/wechat_notice_clock.py` |
| [已拆除目标](WORKSPACE-RETIRED-SUMMARY.md) | `python -I -B -X utf8 scripts/workspace_retired_summary_compare.py --roundtrip --json` |
| [微信会话中断](WECHAT-SESSION-INTERRUPT.md) | `python -I -B -X utf8 scripts/wechat_session_interrupt.py` |
| [校验及 ZIP 回执](PC-FIXED-RECEIPTS.md) | `python -I -B -X utf8 scripts/pc_fixed_receipt_compare.py` |
| [站点清单补发](WORKSPACE-REPUBLISH.md) | `python -I -B -X utf8 scripts/workspace_compute_limits_compare.py --roundtrip --json` |
| [微信消息、群确认与附件取回](ASSISTANT-MESSAGES.md) | `python scripts/assistant_messages.py` |
| [批量同步、去重和冲突备份](ASSISTANT-SYNC.md) | `python scripts/assistant_sync.py` |
| [按名称选择助手并核对重启后的答复](ASSISTANT-ALIAS.md) | `python scripts/assistant_alias.py` |
| [查任务、停机再恢复、取回同名文件](ASSISTANT-VM.md) | `python scripts/assistant_vm.py` |
| [先上传，整理站端文件，再指定顺序打包](ASSISTANT-PUT.md) | `python scripts/assistant_put.py` |
| [同站查询目录，从两个任务分别取回同名文件](ASSISTANT-FOLDER.md) | `python scripts/assistant_folder.py` |
| [一次取回多个解包文件，跨目录迁移后逐件领取](ASSISTANT-MULTI-GET.md) | `python scripts/assistant_multi_get.py` |
| [二号站批量转图并分别领取](ASSISTANT-IMAGE-BATCH.md) | `python scripts/assistant_image_batch.py` |
| [成果已取回，助手答复前迁移整机](ASSISTANT-HANDOFF.md) | `python scripts/assistant_handoff.py` |
| [先等待，再显式取回二号站成果](ASSISTANT-DEFERRED.md) | `python scripts/assistant_deferred.py` |
| [助手答复后，在微信桥检查文件前后迁移](ASSISTANT-COMPLETED.md) | `python scripts/assistant_completed.py` |
| [隔离区调额、通信区重连和算力站回复](WORKSPACE-RESOURCES.md) | `python scripts/workspace_resources.py` |
| [双站客机端口登记、关闭和查询](ASSISTANT-VM-PORTS.md) | `python scripts/assistant_vm_ports.py` |
| [工作区文件传输失败后手动补取](ASSISTANT-OUTPUTS.md) | `python scripts/assistant_outputs.py` |
| [两次换端口后恢复私聊文件交付](ASSISTANT-PORTS.md) | `python scripts/assistant_ports.py` |
| [受控程序单项与后台批次，逆序收取并答复原私聊](ASSISTANT-SCRIPTS.md) | `python scripts/assistant_scripts.py` |
| [正文已确认后的附件迁移与领取](ASSISTANT-TAIL.md) | `python scripts/assistant_tail.py` |
| [微信桥让出、重载与原私聊校验答复](BRIDGE-WATCH.md) | `python scripts/bridge_watch.py` |
| [核验本轮项目文件，原私聊收到摘要和字节数](ASSISTANT-EXEC.md) | `python scripts/assistant_exec.py` |
| [共用内存、调额和取消](STATION-VM-CAPACITY.md) | `python scripts/assistant_vm_capacity.py` |
| [冷启动后提示结果未知](ASSISTANT-LOST-JOBS.md) | `python scripts/assistant_lost_jobs.py` |
| [私聊只配会话，未开文件通道](WECHAT-MISSING-CHANNEL.md) | `python scripts/wechat_missing_channel.py` |
| [旧群消息处理中断](WECHAT-GROUP-NOTICE.md) | `python scripts/wechat_group_restart.py` |
| [群提及已滚出屏幕](WECHAT-GROUP-MENTION.md) | `python scripts/wechat_group_mention.py` |
| [文件服务单独失败](WORKSPACE-FILE-SERVICE.md) | `python scripts/workspace_file_service_replay.py` |
| [群提醒投递失败](WECHAT-GROUP-DELIVERY.md) | `python scripts/wechat_group_delivery.py` |
| [表格统计的日期与布尔列](TABLE-CALENDAR.md) | `python scripts/assistant_table_calendar.py` |
| [助手回显与回复边界](WECHAT-ECHO.md) | `python scripts/wechat_echo_compare.py` |
| [四类表格任务的完成提示](FIXED-TABLE-RECEIPTS.md) | `python scripts/assistant_table_receipts.py` |
| [私聊附件和磁盘提醒迁移](WECHAT-PRIVATE-NOTICES.md) | `python scripts/wechat_private_notices.py` |
| [人工暂停期间的出件扫描](WECHAT-PAUSED-OUTPUTS.md) | `python scripts/wechat_paused_outputs.py` |
| [两位助手核对列统计、交付 CSV 和 Excel](ASSISTANT-TABLES.md) | `python scripts/assistant_tables.py` |
| [收件清理后按原任务交付](ASSISTANT-INTAKE.md) | `python scripts/assistant_intake.py` |
| [私聊首段已确认，迁移其余正文与 ZIP 领取提示](ASSISTANT-PARTIAL.md) | `python scripts/assistant_partial.py` |
| [两个助手等待答复时迁移工作目录](NATIVE-TARGETS.md) | `python scripts/native_targets.py` |
| [表格失败与改名交付](RETURNED-MENTIONS.md) | `python scripts/assistant_receipts.py` |
| [从分配工作区到二号站打包](STATION-PREFERENCES.md) | `python scripts/assistant_desktop.py` |
| [两份附件合表，选用固定版 DuckDB](ASSISTANT-JOIN.md) | `python scripts/assistant_join.py` |
| [大文件摘要与撤权恢复](ASSISTANT-LIMITS.md) | `python scripts/assistant_limits.py` |
| [明细表跨区交付与迁移](ASSISTANT-DIRECTORY.md) | `python scripts/assistant_directory.py` |
| [分段答复和待发条数](ASSISTANT-PENDING.md) | `python scripts/assistant_pending.py` |
| [站点巡检与传输回读](ASSISTANT-POLL.md) | `python scripts/assistant_poll.py` |
| [拒收通知和私聊自检](ASSISTANT-REFUSAL.md) | `python scripts/assistant_refusal.py` |
| [缺收件人的旧通知](ASSISTANT-RECIPIENT.md) | `python scripts/assistant_recipient.py` |
| [双助手多站任务和后台领取](ASSISTANT-PC.md) | `python scripts/assistant_pc.py` |
| [微信桥断连提示、空名单与重连后校验新附件](BRIDGE-CONNECTION.md) | `python scripts/connection.py` |
| [上传、受理和下载时分别重启工作区，按原编号领取](REATTACH.md) | `python scripts/reattach.py` |
| [恢复聊天记录，核对磁盘收件、独立站端和重启领取](RUNTIME.md) | `python scripts/runtime.py` |
| [原文存档、失败重试、跨进程恢复和到期清理](ARCHIVES.md) | `python scripts/archives.py` |
| [微信窗口五点校准和恢复](CALIBRATION.md) | `python scripts/calibration.py` |
| [助手启动、终端重选及等待](ORCA-START.md) | `python scripts/startup.py` |
| 从空白环境[创建、配对、恢复和拆除](BOOTSTRAP.md) | `python scripts/bootstrap.py` |
| [附件收取、重名处理和打包领取](INBOUND.md)，含三次进程重启 | `python scripts/inbound.py` |
| [隔离区分块取回 ZIP，恢复后核对领取人和内容](STATION-CHUNKS.md#成果下载) | `python scripts/results.py` |
| [恢复微信待发文件，核对同名替换与重复投递](STAGED-FILES.md) | `python scripts/staged_files.py` |
| [两次迁移后确认同一份算力站成果](STAGED-FILES.md) | `python scripts/offer_files.py` |
| [复查通信区创建重试、巡检补配与撤权](PAIR-RETRY.md) | `python scripts/pair_retry.py` |
| [客机文件经隔离区往返原会话](VM-FILES.md) | `python scripts/vm_files.py` |
| [迁移后延迟生成的文件归属](TURNS.md) | `python scripts/turns.py` |
| [上传中断后补齐缺块并取回结果](STATION-CHUNKS.md#从上传中断继续打包) | `python scripts/upload_resume.py` |
| [三路上传、两路下载与接收进程重启](STATION-CHUNKS.md#分块中断与续传) | `python scripts/resume.py` |
| [大文件分块传输](STATION-CHUNKS.md)，从私聊发到算力站并核对摘要 | `python scripts/chunks.py` |
| [隔离区助手](ASSISTANT.md)、模型切换、算力结果复用和重启恢复 | `python scripts/assistant.py` |
| [微信通信主循环](BRIDGE-LOOP.md)、工作区接收、算力站自检和重启后确认 | `python scripts/cycle.py` |
| [微信投递与中断恢复](DELIVERY.md)、限速、失败原文与分段重启 | `python scripts/delivery.py` |
| [纯文字私聊答复中途迁移](BRIDGE-FILES.md#私聊长回复迁移)，只保留未发的文字段 | `go test ./cmd/station -run TestNativeRemainingText` |
| [带附件私聊答复中途迁移](ASSISTANT-PARTIAL.md)，核对余下文字段、文件顺序和撤权处理 | `go test ./cmd/station -run '^TestNativePartial'` |
| [配对入口选择、重试与离线恢复](PAIRING-LOOP.md) | `go test ./workspace ./cmd/station -run '^TestPairingLoop'` |
| [协议帧编码、分段读取和请求应答](COMPUTE-PROTO.md) | `go test ./proto -run '^TestFrameReference'` |
| [工作区出件](OUTPUTS.md)、重启、答复提及与多人归属 | `python scripts/outputs.py` |
| [多会话调度](DISPATCH.md)、自检、暂停和重启后继续确认 | `python scripts/dispatch.py` |
| 逐项复测[管理面板](PANEL.md)的 47 个请求示例 | `python scripts/panel_examples.py` |
| 调整[区域](LOCALE.md)、[端口](OPENPORTS.md)和[站点](STATIONS.md)，[更新后恢复待办](MAINTENANCE.md) | `python scripts/maintenance.py` |
| 完整的离线消息与文件往返 | `python scripts/zones.py` |
| 从空白主机逐行输入并保存测试状态 | `go run ./cmd/station -offline-zones-empty-store "$HOME/Claude-Study-State/empty"`，详见[存储](STORE.md) |
| 手工逐行输入 JSON 事件 | `go run ./cmd/station -offline-zones` |
| 在独立测试目录明文保存合成会话，重启时恢复 | `go run ./cmd/station -offline-zones-store "$HOME/Claude-Study-State/demo"`，请勿使用真实消息或提交目录 |
| 单测电脑端的文件传输与打包 | `python scripts/demo.py` |
| 站端设置请求回放 | `go run ./cmd/station -offline-ui` |
| 测试、格式与静态检查 | `python scripts/check.py --quick` |
| 额外构建 Windows x64 与 Linux 两种架构 | `python scripts/check.py` |
| 在 `dist/` 下生成可重复打包的源码 ZIP 与 SHA-256 | `python scripts/package_source.py` |

## 如何理解验证结果

- 目前对照的 20 个 `pc` 一级命令、34 项固定任务均已在本机原版客户端验收中至少成功一次。18 条电脑端设置路径在离线回放中均收到过成功响应。详细条件见[逐项对照](COVERAGE.md)。
- **20 个 `pc` 一级命令**均有[三区助手入口](ASSISTANT-PC.md#原版对照范围)。`pc script` 限固定字符串校验。[`pc exec`](ASSISTANT-EXEC.md) 仅在 `-offline-zones-vm` 使用临时子进程，文件核验限本轮同步的 `in` 项目。
- `pc exec` 通过[参数解析](ASSISTANT-EXEC-ARGS.md)后仍需核对权限和固定操作清单，不支持任意命令、Shell 或真实服务。
- [算力协议帧](COMPUTE-PROTO.md)的 298 项对照全部一致，另列 19 项类型边界。[配对与巡检](PAIRING-LOOP.md)的 2,820 项观测中，2,802 项一致，18 项保留更严格的本地拒绝规则。两组均使用合成输入，未验证真实账号、服务日志或跨机握手。
- [分区覆盖表](ZONE-COVERAGE.md#按原模块盘点)按原模块统计。工作区控制面有 15 / 46 个模块、微信通信区有 19 / 36 个模块的主要离线规则已对照，合计 34 / 82 个，其余 48 个仅部分覆盖。源码级等价和整套生产部署尚未验证。
- 本仓库以 `main` 为维护分支。新增逻辑请附带可重复执行的合成测试。原始部署、反汇编文件、安装包、工具和模型、聊天数据与凭据保留在仓库之外。
