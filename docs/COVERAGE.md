# 命令、固定任务与设置页对照

[返回首页](../README.md) · [架构与实现](ARCHITECTURE.md) · [验证记录](VALIDATION.md)

此表按样本 **5.3.30-compute55 的 pc 客户端** 和 **1.6.7 的 Windows 站端** 整理。每项保留原名，可直接搜索源码。计数来自 133 条 Linux 回归命令、44 条四进程命令和 43 条可选工具命令。

“成功”指原版客户端得到退出码 0 的次数。“非零”包含主动测试的拒绝、取消、参数错误和依赖缺失。一个命令可产生多条协议请求，同一项可重复运行。数字只反映这批用例。

## 20 个一级命令

| 入口 | 成功 | 非零 | 测试内容和边界 |
| --- | ---: | ---: | --- |
| `pc port` | 10 | 1 | 登记与控制帧，无监听及数据转发 |
| `pc toolchain` | 7 | 3 | 离线记录与版本校验，未下载安装 |
| `pc exec` | 15 | 2 | 固定测试子进程和日志，不执行通用命令 |
| `pc sync` | 12 | 1 | 分块、重复上传、冲突备份与项目变更 |
| `pc status` | 13 | 3 | 原版输出、管理端解析、离线状态合并 |
| `pc vm` | 22 | 11 | 预连接、启停状态、跨进程文件流、回环地址收件箱 |
| `pc ls` | 4 | 0 | 目录及单文件、空文件的 size 省略 |
| `pc du` | 1 | 0 | 文件、目录和容量累计 |
| `pc rm` | 2 | 2 | 根目录保护、递归与缺失路径 |
| `pc mv` | 1 | 1 | 重名拒绝与移动 |
| `pc put` | 11 | 1 | 内联、目录、同内容复用、断线续传 |
| `pc get` | 11 | 0 | 目录、单文件、断点与完整下载 |
| `pc tasks` | 1 | 0 | 读取原版帮助 |
| `pc run` | 40 | 16 | 下表按任务细分 |
| `pc script` | 3 | 3 | 批次与输出样例，无通用程序运行时 |
| `pc jobs` | 8 | 0 | 固定和 VM 任务列表 |
| `pc wait` | 4 | 4 | 轮询、退出结果与日志 |
| `pc cancel` | 3 | 0 | 取消、已结束状态 |
| `pc 站` | 1 | 0 | 原版三站列表、未配对及暂停状态 |
| `pc 用` | 2 | 1 | 原版选择与未完成任务保护 |

## 34 项固定任务

通过 [任务参数](../station/tasks.go) 与 [站端队列](../vmagent/fixed_jobs.go) 进入处理器。Windows 函数名为调用关系对照，便于回查样本。图片批量由客户端逐个提交。

| 任务 | 对照入口 | 成功 | 非零 | 验证范围 |
| --- | --- | ---: | ---: | --- |
| 自检 | `selfTest` | 1 | 0 | 仅临时目录读写 |
| 工具自检 | `toolSelfTest` | 1 | 1 | 校验本地成员与工具包，未执行数据库查询 |
| 表格概览 | `submitCSV` | 1 | 0 | UTF-8 CSV 行数与列名 |
| 表格统计 | `submitCSVStats` | 1 | 0 | 数值和文本，类型与估算算法与 DuckDB 有差异 |
| 表格查询 | `submitTableQuery` | 2 | 1 | CSV 与 JSON 的有限 SELECT、分组和等值连接，不支持 Parquet |
| 表格转Excel | `submitExcel` | 1 | 0 | 单表，所有单元格写成文本 |
| 视频信息 | `submitVideo` | 1 | 1 | 容器、时长、编码与尺寸 |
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
| 音频切分 | `submitAudioSplit` | 3 | 2 | PCM WAV 或 Windows 解码后按毫秒切分成 WAV 包 |
| 图片改尺寸 | `submitImage` | 1 | 0 | PNG、JPEG，长边不放大 |
| 图片转格式 | `submitImage` | 1 | 0 | PNG、JPEG、白底与拍摄方向 |
| 图片裁剪 | `submitImage` | 1 | 1 | 按拍摄方向纠正后裁剪 |
| 图片批量 | `submitImage` | 1 | 0 | 原版客户端分拆为独立任务 |
| 文档转Word | `submitWord` | 1 | 0 | Markdown、表格和图片说明，核对 DOCX 正文 |
| 文档转PDF | `submitMarkdownPDF` | 1 | 0 | Markdown 转 PDF，核对中文正文 |
| PDF合并 | `submitPDF` | 1 | 1 | 按顺序合并，检查尺寸和文字 |
| PDF拆分 | `submitPDF` | 1 | 1 | 倒序与重复页均保留，越界拒绝 |
| PDF转图片 | `submitPDFImages` | 2 | 2 | 按选页顺序打包 PNG，最多 20 页 |
| 字幕直显 | `submitBurnSubtitles` | 1 | 0 | 固定字体和样式，字体选择未完整对照 |
| 语音转文字 | `submitModel` | 0 | 0 | 音轨与时长检查、WAV 准备，未接 Whisper |
| OCR文字识别 | `submitModel` | 0 | 0 | 输入、调用和文本校验已实现，缺简中识别数据 |
| 图片放大 | `submitModel` | 0 | 0 | ESPCN 三倍放大，合成权重测试，缺原版 ONNX 模型实测 |
| ZIP打包 | `submitArchive` | 1 | 0 | 保留公共父目录下相对路径 |
| ZIP解包 | `submitArchive` | 1 | 1 | 单卷普通 ZIP、成员和展开量检查 |
| 文件校验 | `submitArchive` | 5 | 1 | SHA-256 计算、可选比对 |

### 还有哪些步骤需要实测

- [图片放大](../vmagent/model_espcn.go) 已测试卷积、分块和子像素重排。待使用与记录摘要一致的 `super-resolution-10.onnx` 和已知输入，逐像素对照边界与取整。
- [OCR 与语音](../vmagent/model_tasks.go) 需要 `chi_sim.traineddata`、`whisper-cli.exe` 和 `ggml-small-q5_1.bin` 等固定资源。语音还需要实现识别调用与结果提交。当前缺少依赖时必须返回错误，不能发布空白成果。
- 表格查询和图像编码使用有限的本地实现。工具自检核对 DuckDB 包与成员，未验证真实 DuckDB 查询兼容性。

## 18 条设置页路径

静态调用路径来自站端页面。成功次数按独立的 40 条设置请求统计，13 条路径有成功响应。状态机在内存中回放，无 HTTP 监听。

| 路径 | 成功响应 | 复原范围 |
| --- | ---: | --- |
| `/api/connection` | 2 | 断开与重连请求，等待新会话确认 |
| `/api/install-update` | 0 | 待复原 |
| `/api/pair` | 0 | 待复原 |
| `/api/settings` | 4 | 整份原子保存、暂停、继续、档位与资源交集 |
| `/api/state` | 2 | GET 状态与资源的内存回放 |
| `/api/update/check` | 0 | 待复原 |
| `/api/vm/clear` | 1 | 仅清空测试盘状态，旧令牌失效 |
| `/api/vm/config` | 4 | GET 与 POST 内存回放、待重启值及补丁校验 |
| `/api/vm/import-package` | 0 | 待复原 |
| `/api/vm/prepare-desktop` | 1 | 测试桌面层准备与重启挂接 |
| `/api/vm/reset-system` | 1 | 保留临时工具记录、变更代际、模拟开机 |
| `/api/vm/restart` | 1 | 重启确认、应用待生效内存 |
| `/api/vm/start` | 5 | 手动启动、错误重试、取消迟到回复 |
| `/api/vm/stop` | 4 | 关机、忙碌与二次确认 |
| `/api/vm/tools` | 4 | 从测试 VM 读取分页工具记录 |
| `/api/vm/tools/remove` | 1 | 仅删除临时安装记录 |
| `/api/vm/verify` | 1 | 只核对内存测试资源的长度与摘要 |
| `/api/vm/viewer` | 0 | 待复原 |

## 其他待验证项

- VM 文件上限按边界值测试。尚未实际传输 8 GiB 文件，也未验证断电后恢复或跨会话续传。
- 原版的配对认证、隔离区授权、系统服务安装、真实 VM 启停和桌面图像未接入。端口只做登记和控制消息。
- 文件与任务只在测试目录内运行。虚拟机的工作进程支持有限测试操作，脚本接口只处理受限示例。
