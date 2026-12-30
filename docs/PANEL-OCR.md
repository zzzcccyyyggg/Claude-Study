# 在浏览器中离线识别合成 PNG

本机 RapidOCR 按已校准的标题区和消息区识别文字。只需要一张合成聊天窗口 PNG，无需预先制作文字 JSON。识别和提交观察分开执行，便于先检查错字、联系人和群聊标记。

校准页面会绑定当前通信区及其分配代次。若另一标签页拆除通信区后复用了同一编号，原页面的读取、识别、保存及提交操作将收到 `409 STALE_ALLOCATION`。刷新并重新确认目标后再操作。首次配属兼容仅发送 `X-Local-Comm` 的旧调用，编号复用后写入和识别需携带当前布局返回的 `X-Local-Allocation`。

## 准备本地依赖

需要仓库源码、Go 工具链或编译好的 `station`、可信 Python 解释器及一个独立的本地包目录。已验证 Windows x64、CPython 3.12.10。仓库不含模型、Python 或第三方依赖，面板不会自动下载。使用 [OCR 依赖表](OCR.md) 中与当前 Python 版本和平台匹配的十个 wheel。已准备好包目录可直接跳到启动步骤。

下面的 PowerShell 示例只从已备齐的本地 wheel 目录安装到**新目录**。请把示例路径替换成本机路径。模型随 RapidOCR 的 wheel 提供。包目录内的代码会由解释器加载，请先核对来源。

```powershell
$python = (Resolve-Path -LiteralPath 'C:\local-ocr\python.exe').Path
$wheels = (Resolve-Path -LiteralPath 'C:\local-ocr\wheels').Path
$packages = 'C:\local-ocr\packages'
if (Test-Path -LiteralPath $packages) { throw '请指定空闲目录' }
$wheel = Join-Path $wheels 'rapidocr_onnxruntime-1.4.4-py3-none-any.whl'
if ((Get-FileHash -Algorithm SHA256 -LiteralPath $wheel).Hash -ne '971d7d5f223a7a808662229df1ef69893809d8457d834e6373d3854bc1782cbf') { throw 'RapidOCR 文件校验失败' }
& $python -I -B -m pip --isolated --disable-pip-version-check install --target $packages --no-index --find-links $wheels --only-binary=:all: --no-deps --no-cache-dir --no-compile rapidocr-onnxruntime==1.4.4 onnxruntime==1.20.1 opencv-python-headless==4.10.0.84 numpy==1.26.4 Pillow==11.3.0 pyclipper==1.4.0 shapely==2.1.2 PyYAML==6.0.3 six==1.17.0 tqdm==4.70.1
```

## 启动与退出

请从**源码根目录**启动。程序会从当前目录查找 `scripts/panel_ocr.py` 和 `scripts/recognize.py`，使用编译好的 `station` 时也需要这两个文件。将解释器与包目录改为本机绝对路径。两者都不接受 UNC 路径。普通面板可直接使用内置示例和手工导入，无需准备 OCR 环境。

```powershell
$python = (Resolve-Path -LiteralPath 'C:\local-ocr\python.exe').Path
$packages = (Resolve-Path -LiteralPath 'C:\local-ocr\packages').Path
$store = 'C:\local-lab\panel-demo'
$env:GOPROXY = 'off'
$env:GOTOOLCHAIN = 'local'
go run ./cmd/station -offline-panel-ocr store $store $python $packages
```

上例首次启动已配对的演示工作区 `ws01` 和通讯区 `ws02`，之后恢复同一份本机记录。若使用编译好的程序，把 `go run ./cmd/station` 换成该程序的路径。下表给出完整的参数顺序，按需选用一行。空白主机请选择单独的记录目录。

| 启动方式 | 可执行文件后的参数 |
| --- | --- |
| 临时演示 | `-offline-panel-ocr demo $python $packages` |
| 临时空白主机 | `-offline-panel-ocr $python $packages` |
| 保存或恢复演示主机 | `-offline-panel-ocr store $store $python $packages` |
| 保存或恢复空白主机 | `-offline-panel-ocr empty-store $store $python $packages` |

启动时会核对 RapidOCR 版本、配置文件和三个模型的 SHA-256，并用 CPU 加载模型。打开终端打印的本机地址。空白主机需先创建工作区和通讯区，配对会话通道，设置私聊联系人并启用微信桥自动模式。

按 Ctrl+C 并等待进程退出。临时模式随进程清空。页首显示 **本机保存** 时，可再次使用同一目录和同一主机类型启动。普通面板与命令行也能依次打开同一份记录，操作方法见[本机保存与恢复](PANEL-STORE.md)。如果使用了[通讯区文件导入](BRIDGE-FILES.md)，请把 `$store` 设为导入生成的新会话目录，使用 `store` 方式。中转目录仅用于迁移。

## 从选择图片到提交观察

1. 在运行中的通讯区点 **五点校准**，再点 **选择 PNG**。只选择合成测试窗口，避免真实聊天、账号和凭据。请选择完整窗口，使用静态 PNG，单边最多 8192 像素，合计最多 800 万像素。导入文件与浏览器重新编码后的 PNG 各限 2 MiB。
2. 首次使用按 [五点校准](CALIBRATION.md) 选取标题、消息区左上角和右下角、输入框、搜索框，再点 **保存校准**。同一通讯区后续同尺寸、同布局的图片可直接使用已存坐标。位置或尺寸变化时请重新确认。内置示例自带文字，选择自己的合成 PNG 后才可使用识别按钮。
3. 合成群聊图请勾选 **按群聊识别**。点 **本机识别**，核对下方标题、正文和 **核对文字及坐标** 中的原始识别框。改变群聊选项会清除本次识别结果，保存不同布局后需要重新识别。也可以选择 **导入文字 JSON** 使用已有合成数据，该文件里的 `group` 决定手动导入的会话类型。
4. 勾选 **已核对合成图和文字内容** 后点 **提交观察**。首屏建立基线。再选一张保留部分旧气泡且新增一条消息的合成图，重复识别和提交。普通新增文字只有 OCR 依据时会进入待核对流程，重复画面不会再次交付。管理指令可能改变模拟状态，请先核对内容。

## 常见问题

| 现象或错误 | 处理方式 |
| --- | --- |
| 本机 OCR 初始化失败、`OCR_UNAVAILABLE` | 检查当前目录是否有 `scripts/panel_ocr.py` 和 `scripts/recognize.py`，解释器与 wheel 架构是否一致，包目录是否直接包含 `rapidocr_onnxruntime`。 |
| 看不到识别按钮 | 确认启动参数是 `-offline-panel-ocr`，并打开该进程打印的地址。普通面板的存储目录可在停止原进程后改用对应的 OCR 参数打开。 |
| 按钮不可用、`OCR_LAYOUT` | 选择合成 PNG，核对通讯区、会话通道和自动模式，重新保存与图像尺寸匹配的五点布局。 |
| `OCR_NO_TITLE` | 检查标题点是否位于右侧聊天标题中央。识别范围为上下各 20 像素、左右各 260 像素，裁剪到窗口内。 |
| `OCR_INPUT`、`OCR_IMAGE` | 检查单帧 PNG 和尺寸限制。请勿附加路径、模型参数或坐标字段。 |
| `OCR_FAILED` | 重试较小或更清晰的合成图，也可手工导入已核对的文字 JSON。 |
| `STORE_INPUT`、`STORE_FULL`、`STORE_FAILED` | 检查合成输入、剩余会话容量和存储目录。详见[目录、容量和异常退出](PANEL-STORE.md#目录容量和异常退出)。 |

## 数据范围

- 选图仅在浏览器中预览，保存布局只发送坐标。点击识别后，浏览器向本机 `POST /lab/recognize` 发送去掉附加元数据及标注的整张 PNG 和群聊选择。程序按当前通讯区编号和已保存布局取区。浏览器不能指定程序、模型路径或识别区域。
- [内部识别进程](../scripts/panel_ocr.py) 在启动时加载一次模型，通过标准输入输出处理每条 UTF-8 JSON 请求。正常响应只含 `header`、`lines`、`group`。坐标相对于原始整图的左上角。识别出错返回固定错误码，进程不记录图片或正文。
- 点击提交观察才会将这张图和文字框交给通讯区处理。识别结果不会自动生成复制、通知、附件或送达证据。整个流程无需访问真实微信、系统桌面、剪贴板或外部模型服务。
- **本机保存** 模式会保存已提交的整窗 PNG、文字和相关证据。仅选择图片或点击 **本机识别** 不会把预览写入会话历史。重启后可读取已存坐标和历史基线，待识别图片需重新选择。每份会话最多 512 条事件，截图仍占 4 MiB 的普通历史额度，连续提交大图可能较早达到容量上限。请使用纯合成图，敏感输入检查无法覆盖图片里的所有内容。
