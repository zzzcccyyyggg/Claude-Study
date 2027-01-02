# 命令、固定任务与设置页对照

[返回首页](../README.md) · [站端待办](../TODO.md) · [`pc` 命令行](PC-CLI.md) · [架构与实现](ARCHITECTURE.md) · [分区覆盖](ZONE-COVERAGE.md) · [验证记录](VALIDATION.md)

此表按样本 **5.3.30-compute55 的 pc 客户端** 和 **1.6.7 的 Windows 站端** 整理。每项保留原名，可直接搜索源码。计数来自 133 条 Linux 回归命令、44 条四进程命令和 49 条可选工具命令。

“成功”指原版客户端得到退出码 0 的次数。“非零”包含主动测试的拒绝、取消、参数错误和依赖缺失。一个命令可产生多条协议请求，同一项可重复运行。数字只反映这批用例。

## 从隔离区到算力站

下列检查与原版客户端命令次数分开统计。

| 检查 | 结果与边界 |
| --- | --- |
| [会话通道配对与巡检](PAIRING-LOOP.md) | 2,820 项中有 2,802 项一致，另 18 项按更严格的本地规则拒绝。这里核对通信区与隔离区的配属，电脑登记另见[站点管理](STATIONS.md)。 |
| [隔离区与网关的本地消息帧](COMPUTE-PROTO.md) | 298 项一致，含 27 项编码、125 项增量解码、134 项流读取、12 项单次请求。另有 19 项单列编号范围、零值和未知字段等类型差异。该组只比对消息帧。另见[Linux 本地套接字分组实测](GATE-SOCKET.md)，跨机传输仍待验证。 |
| [原隔离区查询复原网关](COMPUTE-PROTO.md#原隔离区查询复原网关) | 七轮在线对照的已用空间均为 2、2、3、1、1、2、0 MiB。另六次在站端启动前或退出后检查，均无可用套接字。 |
| [重开后的文件复用](PC-UPLOAD-REUSE.md) | 复原与归档客户端依次换名上传。每次只发一个 `put` 请求，在站内复制并独立计量，另测陈旧索引、批次与工作区隔离。 |
| [项目同步的最终提交](PC-SYNC-COMMIT.md) | 核对编号一致的成功帧、备份目录和旧回执。两轮各四次提交，均为三个空对象和一个仅含备份目录的对象。 |
| [按路径提交](PC-SYNC-FILES.md)和[两端三轮对照](PC-SYNC-OBSERVE.md) | 客机已生成的无关文件保留。两端各三轮传输 24、7、0 字节，最后从备份读回 25 字节的原编辑内容。 |
| [项目重复请求](PC-SYNC-RETRY.md) | 同编号重复开始保留已收内容，另一笔仍报忙。无活动事务可中止，重复提交依旧拒绝。 |
| [编辑已配属的电脑](PANEL-STATION-EDIT.md) | 单站运行、排队和取消中的任务数分开显示。两个页面不能拿同一次读取的配置先后覆盖同一台站。 |
| [同一个网关上的任务列表](PC-TRANSFER-LAB.md#同一个网关上的任务列表) | Go 客户端 6 次调用，原版客户端 2 次查询。两次列表分别有 2、3 项，任务顺序和提示文字一致。 |
| [二号站 ZIP 与分段答复](ASSISTANT-PARTIAL.md) | [联调第 51 组](../README.md#运行联调)用 84 次交互、5 个外层会话验证私聊第一段确认后的迁移。发送间隔结束后，迁移剩余两段正文和领取提示。由原联系人领取已取回的 ZIP，无需再运行打包任务。 |

[表格处理与交付](ASSISTANT-TABLES.md)同时核对统计、查询预览和原私聊收到的 CSV、Excel。

[收件到期后的派单](ASSISTANT-INTAKE.md)用两次普通目录迁移验证二号站仍能获取原任务的两份材料，交付 ZIP 后按解压内容核对。

[三段答复带 ZIP 的冷迁移](ASSISTANT-RESUME-REPLY.md)为第 80 组。在首段待发和每一段已确认后重新导入队列，核对原私聊领取的内容。

在仓库根目录运行 `go test ./proto -run '^TestFrameReference'` 可单独检查算力协议帧。用 `python scripts/assistant_partial.py` 可复测分段答复。送达结果不确定或仍有待重试、失败记录时，需保留[含历史的完整备份](HOST-FILES.md)。

## 20 个一级命令

**20 个一级命令**均有[三区助手入口](ASSISTANT-PC.md#原版对照范围)。下表沿用此前原版客户端的验收次数。新增的[项目核验](ASSISTANT-EXEC.md)与[参数对照](ASSISTANT-EXEC-ARGS.md)单独统计，不计入下表的成功或非零次数。

| 入口 | 成功 | 非零 | 测试内容和边界 |
| --- | ---: | ---: | --- |
| `pc port` | 10 | 1 | [助手登记、查询和关闭](ASSISTANT-VM-PORTS.md)，无监听及数据转发 |
| `pc toolchain` | 7 | 3 | [助手联调](ASSISTANT-TOOLCHAIN.md)分开校验客户端 13 项与客机 10 项，核对离线记录，未下载安装 |
| `pc exec` | 15 | 2 | 固定测试子进程和日志。助手仅在 `-offline-zones-vm` 核验本轮 `in` 项目文件及测试任务状态，无任意命令、Shell 或真实服务 |
| `pc sync` | 12 | 1 | 分块、重复上传、冲突备份与项目变更。另用[两套客户端交替同步](PC-SYNC.md#两套客户端交替同步)核对六次状态检查和大文件路径。[助手联调](ASSISTANT-SYNC.md)另测微信附件同步与旧稿领取 |
| `pc status` | 13 | 3 | 原版输出、管理端解析、离线状态合并 |
| `pc vm` | 22 | 11 | 预连接、启停状态、跨进程文件流、回环地址收件箱。[助手](ASSISTANT-VM.md)可放、取和关机 |
| `pc ls` | 4 | 0 | 目录及单文件、空文件的 size 省略 |
| `pc du` | 1 | 0 | 文件、目录和容量累计 |
| `pc rm` | 2 | 2 | 根目录保护、递归与缺失路径 |
| `pc mv` | 1 | 1 | 重名拒绝与移动 |
| `pc put` | 11 | 1 | 内联、目录、同内容复用、断线续传 |
| `pc get` | 14 | 0 | 目录、单文件、断点与完整下载 |
| `pc tasks` | 1 | 0 | [助手清单](ASSISTANT-VM.md)按原版顺序列出 34 项，用法按参数形式核对 |
| `pc run` | 43 | 16 | 下表按任务细分 |
| `pc script` | 3 | 3 | [助手核对单项与批次](ASSISTANT-SCRIPTS.md)，逆序收取，按提交顺序答复。无通用程序运行时 |
| `pc jobs` | 8 | 0 | [固定任务步骤与 VM 队列](PC-JOBS-DETAILS.md)、[虚拟机退出提示](VM-NATIVE-JOB-MESSAGES.md) |
| `pc wait` | 4 | 4 | 轮询、退出结果与日志 |
| `pc cancel` | 3 | 0 | 取消、已结束状态 |
| `pc 站` | 1 | 0 | 原版三站列表、未配对及暂停状态 |
| `pc 用` | 2 | 1 | 原版选择与未完成任务保护 |

通过[助手选站](ASSISTANT-STATIONS.md)测试 `pc 站`、`pc 用` 和 `pc status`。通过[助手与算力站交接](ASSISTANT-PC.md)可单独测试本轮入件的 `pc run`、`pc jobs`、`pc wait` 和 `pc cancel`。[同站文件联调](ASSISTANT-FOLDER.md)进一步覆盖 `pc ls`、`pc du` 和解包后单文件 `pc get`。[分步上传与整理](ASSISTANT-PUT.md)覆盖 `pc put`、`pc mv` 和 `pc rm`。该入口的参数解析与下表的站端任务执行分开核验。

## 34 项固定任务

通过 [任务参数](../station/tasks.go) 与 [站端队列](../vmagent/fixed_jobs.go) 进入处理器。Windows 函数名为调用关系对照，便于回查样本。34 个客户端任务名中有 33 种站端请求。[图片批量](ASSISTANT-IMAGE-BATCH.md)由客户端逐张提交。下表保留原版客户端验收次数，助手联调和 [BMP、WebP 等图片格式的队列测试](../vmagent/fixed_image_formats_test.go)单独统计。

| 任务 | 对照入口 | 成功 | 非零 | 验证范围 |
| --- | --- | ---: | ---: | --- |
| 自检 | `selfTest` | 1 | 0 | 仅临时目录读写 |
| 工具自检 | `toolSelfTest` | 1 | 1 | 校验本地成员与工具包，未执行数据库查询 |
| 表格概览 | `submitCSV` | 1 | 0 | UTF-8 CSV 行数与列名 |
| 表格统计 | `submitCSVStats` | 1 | 0 | 内置统计或选用固定版 DuckDB，核对类型、空值、极值和平均值 |
| 表格查询 | `submitTableQuery` | 2 | 1 | [CSV 与 JSON 的 SELECT、分组和等值连接](ASSISTANT-JOIN.md)，选用固定工具后站端可读 Parquet |
| 表格转Excel | `submitExcel` | 1 | 0 | [单表](TABLE-TASKS.md)，按列类型及字面格式写数值或内联文本，跳过空值 |
| 视频信息 | `submitVideo` | 1 | 1 | 容器、时长、编码与尺寸。无 `MediaInfo.exe` 时，MP4/MOV 走受限 ISO BMFF 后备，WebM/MKV 走受限 EBML 后备，见[离线视频信息](VIDEO-INFO.md) |
| 视频抽帧 | `submitFrame` | 1 | 1 | PNG 与原版 get 回读 |
| 视频截取 | `submitClip` | 1 | 0 | 按毫秒指定起点与时长 |
| 视频转码 | `submitConvert` | 1 | 0 | H.264 与可选 AAC |
| 视频预览 | `submitPreview` | 1 | 0 | 长边限 854、15 fps、单声道 |
| 视频缩略图 | `submitThumbs` | 1 | 0 | 按时间采样的九宫格，未复刻关键帧快速路径 |
| 提取音频 | `submitAudio` | 1 | 1 | 第一条音轨转 AAC |
| 视频拼接 | `submitJoin` | 1 | 0 | 补黑边、30 fps、缺音轨时补静音 |
| 按剪辑单渲染 | `submitEdit` | 1 | 0 | 按表格分段并拼接 |
| 加字幕 | `submitSubtitle` | 1 | 1 | SRT 可选轨语言 |
| 响度统一 | `submitLoudness` | 2 | 1 | 编码后复测响度和峰值 |
| 音频切分 | `submitAudioSplit` | 3 | 2 | PCM WAV 或 Windows 解码后按毫秒切分成 WAV 包。无 Windows 解码器时，离线后备接受经典或 `WAVE_FORMAT_EXTENSIBLE` PCM 子格式，限定 8–192 kHz、16 位、单声道或双声道，输出双声道并保留源采样率 |
| 图片改尺寸 | `submitImage` | 1 | 0 | JPEG、PNG、静态 WebP、BMP，等比缩小不放大 |
| 图片转格式 | `submitImage` | 1 | 0 | 四种输入均可输出 PNG 或 JPEG。JPEG 合成白底。[WebP 转 PNG](ASSISTANT-WEBP.md)另验透明度和颜色 |
| 图片裁剪 | `submitImage` | 1 | 1 | 按拍摄方向纠正后裁剪，JPEG 默认输出 JPG，其他三种输出 PNG |
| 图片批量 | `submitImage` | 1 | 0 | 原版客户端逐张提交。助手也能在前台收齐结果或在后台逐个等待 |
| 文档转Word | `submitWord` | 1 | 0 | Markdown、表格和图片说明，核对 DOCX 正文 |
| 文档转PDF | `submitMarkdownPDF` | 1 | 0 | Markdown 转 PDF，核对中文正文 |
| PDF合并 | `submitPDF` | 1 | 1 | 按顺序合并，检查尺寸和文字 |
| PDF拆分 | `submitPDF` | 1 | 1 | 倒序与重复页均保留，越界拒绝 |
| PDF转图片 | `submitPDFImages` | 2 | 2 | 按选页顺序打包 PNG，最多 20 页 |
| 字幕直显 | `submitBurnSubtitles` | 1 | 0 | 固定字体和样式，字体选择未完整对照 |
| 语音转文字 | `submitModel` | 1 | 0 | 同版本独立构建的 Whisper CLI，英文合成语音回读 |
| OCR文字识别 | `submitModel` | 1 | 0 | 合成中文与数字，逐字核对 |
| 图片放大 | `submitModel` | 1 | 0 | 灰度图三倍放大，与独立 CPU 推理逐像素比对 |
| ZIP打包 | `submitArchive` | 1 | 0 | 保留公共父目录下相对路径 |
| ZIP解包 | `submitArchive` | 1 | 1 | 单卷普通 ZIP、成员和展开量检查 |
| 文件校验 | `submitArchive` | 5 | 1 | SHA-256 计算、可选比对 |

### 模型测试和边界

- [图片放大](../vmagent/model_espcn.go) 用 224 × 224 的灰度输入生成 672 × 672 输出。对照 ONNX Runtime CPU 推理，451,584 个像素里有 7 个相差一级灰度。只验证了这一组输入。
- [OCR](../vmagent/model_tasks.go) 回读合成图中文字和编号。[语音识别](../vmagent/model_speech.go) 使用匹配摘要的模型和另一个构建的同版官方 CLI，测试英文合成语音。未拿到原版单文件程序。
- 表格查询仍限受支持的 SELECT 子集。测过原清单固定摘要的 DuckDB 统计和查询，未验证任意语法、超大数据和全部类型。图像编码仍有差异。
- 音频切分的离线 WAV 后备按整数毫秒换算源采样率帧数，支持经典和 `WAVE_FORMAT_EXTENSIBLE` PCM 子格式，输出统一为双声道 PCM16。其他音频编码仍需 Windows 解码器或外部工具，未在后备路径中实现。

## 18 条设置页路径

[18 条设置页逐项对照](STATION-UI-PARITY.md)列出原页面行号、函数证据、离线测试和实机限制。成功次数按 57 次交互统计，包括 2 个测试回调。18 条路径都有成功响应，安装回执使用 macOS 模拟模式。18 项原路径核对用内存状态机。本地面板另按工作区与站号接通[设置、状态和连接](STATION-PREFERENCES.md)，支持在独立站端进程调整队列并发上限。

| 路径 | 成功响应 | 复原范围 |
| --- | ---: | --- |
| `/api/connection` | 2 | 断开与重连请求，等待新会话确认 |
| `/api/install-update` | 1 | macOS 模式在内存中确认更新，未安装程序 |
| `/api/pair` | 2 | 合成包预览、申请、确认与旧回执拒绝 |
| `/api/settings` | 4 | 整份原子保存、暂停、继续、档位与资源交集 |
| `/api/state` | 6 | GET 状态与资源的内存回放 |
| `/api/update/check` | 1 | 本次会话生成的样例签名与版本比较 |
| `/api/vm/clear` | 1 | 仅清空测试盘状态，旧令牌失效 |
| `/api/vm/config` | 4 | GET 与 POST 内存回放、待重启值及补丁校验 |
| `/api/vm/import-package` | 1 | 测试归档导入、成员校验与复核 |
| `/api/vm/prepare-desktop` | 1 | 测试桌面层准备与重启挂接 |
| `/api/vm/reset-system` | 1 | 保留临时工具记录、变更代际、模拟开机 |
| `/api/vm/restart` | 1 | 重启确认、应用待生效内存 |
| `/api/vm/start` | 6 | 手动启动、错误重试、取消迟到回复 |
| `/api/vm/stop` | 5 | 关机、忙碌与二次确认 |
| `/api/vm/tools` | 4 | 从测试 VM 读取分页工具记录 |
| `/api/vm/tools/remove` | 1 | 仅删除临时安装记录 |
| `/api/vm/verify` | 2 | 只核对内存测试资源的长度与摘要 |
| `/api/vm/viewer` | 1 | 开机检查、单窗口占用与空白页回执 |

## 其他待验证项

- [8 GiB 本机实盘](PC-TRANSFER.md)已走通共享目录与 VM 文件处理器。另有[断网客机双客户端](PC-TRANSFER-LAB.md)接续下载对照。尚需在两台独立机器之间核对传输、断电恢复和任务去重。
- 线上配对认证、宿主机隔离、系统服务安装、真实 VM 启停和桌面图像未接入。端口只做登记和控制消息。
- 文件与任务只在测试目录内运行。虚拟机的工作进程支持有限测试操作，脚本接口只处理受限示例。
