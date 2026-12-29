# 用离线 PNG 生成聊天观察事件

[recognize.py](../scripts/recognize.py) 按命令行顺序读取本地 PNG，调用可选的 RapidOCR CPU 模型。每幅图输出一行 `op=observe`，可通过标准输入交给 [station](../cmd/station/zones_panel.go)。脚本不抓屏、不访问剪贴板、不控制聊天窗口，也不会下载模型。输出包含原尺寸的 RGB 图像和识别文字，请只用获准处理的本地材料。整窗模式还会包含左侧列表等区域的像素。

## 调用

下列命令假设已有隔离的 Python 包目录、Go 工具链和两张合成样例图。请在仓库根目录运行。首幅图建立历史记录，第二幅图应保留至少一条旧消息并增加新内容。不同输入序列接入同一会话时应使用不同的 `--id-prefix`，防止编号重复。

```powershell
$packages = (Resolve-Path 'C:\local-ocr\packages').Path
python -I -S -B -X utf8 scripts/recognize.py --packages $packages --id-prefix window before.png after.png | go run ./cmd/station -offline-zones
```

仅提供裁好的消息区时，增加 `--title` 并填写所选会话的精确标题。群聊还要使用 `--group`，标题带人数。对于有独立虚拟环境的调用者，可以使用该环境里的 Python，省略 `-S` 与 `--packages`。

```powershell
python -I -S -B -X utf8 scripts/recognize.py --packages $packages --title 主控 --id-prefix panel old.png new.png | go run ./cmd/station -offline-zones
python -I -S -B -X utf8 scripts/recognize.py --packages $packages --group --title '项目组(3)' --id-prefix team old-team.png new-team.png | go run ./cmd/station -offline-zones
```

输出 JSONL 只含事件编号、操作名和面板。面板包含 `png`、`group`、`lines`，以及 `header` 或 `title` 中的一项。脚本不会填写 `evidence`、`copied`、`notified` 或自动生成确认消息。[气泡识别](BUBBLES.md)与[消息处理](WXBRIDGE.md)由 Go 侧完成。普通新消息只有 OCR 依据时应出现 `reason=pending`，群聊待核对内容发往模拟的首位私聊联系人。首屏、重复画面和仅有右侧消息的变化不会自动产生新任务。站端对管理指令另有解析规则，测试仅应使用可信图片。

## 准备可选依赖

脚本只接受 `rapidocr-onnxruntime==1.4.4`。模型已随其通用 wheel 提供，仓库和源码包均不含权重、二进制依赖或样例截图。本次在 Windows x64、CPython 3.12.10 下验证，使用以下包。部署样本使用 Python 3.10 和 Linux 原生 wheel。不同平台需要各自适配的二进制包。

|组件|测试版本|
|---|---|
|rapidocr-onnxruntime|1.4.4|
|onnxruntime|1.20.1|
|opencv-python-headless|4.10.0.84|
|numpy|1.26.4|
|Pillow|11.3.0|
|pyclipper、shapely|1.4.0、2.1.2|
|PyYAML、six、tqdm|6.0.3、1.17.0、4.70.1|

如已备齐上述十个与平台匹配的本地 wheel，可在仓库外准备一个空目录。以下示例只从指定目录安装，使用无图形界面的 OpenCV 提供 `cv2`。包目录具有执行 Python 模块的能力，必须来自可信来源。

```powershell
$wheels = (Resolve-Path 'C:\local-ocr\wheels').Path
$packages = 'C:\local-ocr\packages'
$wheel = Join-Path $wheels 'rapidocr_onnxruntime-1.4.4-py3-none-any.whl'
if ((Get-FileHash -Algorithm SHA256 -LiteralPath $wheel).Hash -ne '971d7d5f223a7a808662229df1ef69893809d8457d834e6373d3854bc1782cbf') { throw 'RapidOCR wheel SHA-256 mismatch' }
python -I -B -m pip --isolated --disable-pip-version-check --no-cache-dir install --target $packages --no-index --find-links $wheels --only-binary=:all: --no-deps --no-compile rapidocr-onnxruntime==1.4.4 onnxruntime==1.20.1 opencv-python-headless==4.10.0.84 numpy==1.26.4 Pillow==11.3.0 pyclipper==1.4.0 shapely==2.1.2 PyYAML==6.0.3 six==1.17.0 tqdm==4.70.1
```

## 坐标与模型行为

- 整窗输入为 1000×800。标题区从 (70, 31) 至 (590, 71)，消息区从 (324, 84) 至 (970, 654)，右下边界排除。分区识别后给文字框加回左上角偏移。标题区左侧可能识别到搜索框，交给 Go 布局层过滤。
- 使用 `--title` 时整张图就是消息区，文字框基于 (0, 0)。每个 OCR 多边形取水平和垂直最小、最大坐标，转为整数，置信度保留三位小数，再按上边界和左边界排序。
- 原版调用参数为 `RapidOCR(det_limit_side_len=1280, det_limit_type="max")`，推理传入 `use_cls=False`。1.4.4 的检测器实际按长边选择预处理上限。长边小于 960 时为 960，960 至 1499 时为 1500，达到 1500 时为 2000。脚本保留这个行为，不强行把图片缩到 1280。
- 文件限单帧 PNG、32 MiB、单边 8192 像素、总计 800 万像素。每个区域最多 512 行及 128 KiB 文字。脚本重新编码 RGB 图像并去掉原元数据。含换行的 JSONL 记录不超过 512 KiB。过大的图请先裁出所需消息区并显式提供标题。报错时停止，先前成功输出的记录仍然有效。

## 核对结果

合成中文测试包含整窗私聊、裁好的私聊和裁好的群聊，共 6 幅图、8 个识别区域。18 行识别结果的坐标、文字及分数与同一模型调用原版坐标处理函数所得结果一致。三组均验证了首屏建档、新内容进入待确认、重复画面无额外交付。群聊中 `@助手 明天几点开会` 被识别为 `@助手明天几点开会`，提及后的空格丢失，复核消息仍能正确分离姓名和正文。

结果只说明这些合成输入下的行为。识别质量仍受字体、分辨率和图像内容影响。实际桌面截图、真实会话身份及其他系统的推理结果均未验证。
