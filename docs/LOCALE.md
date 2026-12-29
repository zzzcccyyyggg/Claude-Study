# 工作区语言、时区与桌面显示

[工作区控制面](WORKSPACE.md) · [区域设置](../workspace/locale.go) · [桌面预览](../workspace/locale_desktop.go) · [测试](../workspace/locale_test.go)

每次分配的工作区独立保存三项显示设置。默认时区为 `America/Los_Angeles`，语言为 `C.UTF-8`，分辨率为 `1600x900`。这些值来自离线模型。程序不读取所在机器的设置、账号或凭据，不启动桌面或后台服务。

## 设置与清除

在已准备并停止的合成工作区上，面板可通过 `POST /api/workspaces/ws01/identity` 提交以下 JSON。离线管理入口使用 `set-identity ws01` 和相同的输入对象。两种入口只处理显示字段。

```json
{"timezone":"Asia/Shanghai","locale":"zh_CN.UTF-8","screen":"1920x1080"}
```

|字段|接受的值|
|---|---|
|`timezone`|一至三段、每段不超过 40 个 ASCII 字母、数字或 `_+-`，用斜杠分隔。排除时区数据库的元数据名称。请求指定的时区必须在合成清单中。|
|`locale`|一至八个 ASCII 字母，可带下划线和两个大写地区字母，之后可接点号与一至十六个字母、数字或连字符。语言清单比较只对编码部分忽略大小写和连字符，例如 `zh_CN.utf8` 可匹配 `zh_CN.UTF-8`。|
|`screen`|宽 800 至 3840，高 600 至 2160，中间是小写 `x`，不接受前导零。|

`ValidateLocaleJSON` 校验 512 字节以内的单个 UTF-8 JSON 对象，拒绝重复键、未知字段、空字符串和空值。它只检查输入格式，实际可用性由 `m.SetLocaleJSON(id, raw)` 判断。省略字段会保留现值，空对象也会将 `configured` 标记为真。只有 `stopped` 或 `failed` 状态可修改。成功后工作区保持原来的生命周期状态。

`m.LocaleStatus(id)` 返回编号和 `identity` 摘要。调用 `m.ClearLocale(id)`、面板 `POST /api/workspaces/ws01/identity/clear` 或管理入口 `clear-identity ws01` 会移除已生成的环境文本，恢复默认值并将 `configured` 设为假。

## 模拟库存与故障

可向设置或清除方法传入一份 `workspace.LocaleObservation`。未提供的时区清单默认包含 UTC、Etc/UTC、洛杉矶、纽约、上海、东京和伦敦。默认语言清单包括 C、C.utf8、POSIX 和 en_US、en_GB、zh_CN、ja_JP 的 UTF-8 形式。这是便于重复测试的样本清单。传入自定义 `Timezones` 和 `Locales` 可以替换对应清单，空切片代表没有可用条目。

* 只有请求明确指定的时区和语言才重新检查。`C.UTF-8` 始终可用。只改分辨率不触发语言探测。
* `ProbeFailed` 模拟读取语言清单失败。`WriteFailed` 和 `CommitFailed` 分别模拟环境文本和工作区记录保存失败。三类故障返回 `ErrLocaleIO`。修改和清除采用同一提交规则，失败时仍能读到之前的完整配置。
* 不可用或格式不合要求的值返回 `ErrInvalid`，不允许操作的状态返回 `ErrState`，找不到编号返回 `ErrNotFound`。

## 显示预览

`m.DesktopLocale(id, observation)` 提供内存预览。设置后环境文本依次包含模拟标记、`TZ`、`LANG`、可选的 `LANGUAGE` 和 `WS_SCREEN`。语言名以大写 C 开头时省略 `LANGUAGE`，其他语言按地区和主语言生成，例如 `zh_CN:zh`。站端区域摘要只包含时区和语言。桌面使用 24 位色深和固定尺寸。`DesktopScreen` 在读取缺失或损坏的显示记录时回退到默认尺寸。

`DesktopObservation.Packages` 使用[软件包检查](PACKAGES.md)的合成三列记录，报告基础字体、中日韩字体和浏览器字体的缺项。未提供包记录时所有字体都列为缺失。这里不推断具体字形能否显示。

当补充翻译为普通文件、软件包存在通用中文翻译且尚无简体中文翻译时，`UseTranslation` 为真。`RenderDesktopLanguage` 在最多 4096 字节的预览中把 `NOVNCLOCALE` 替换为固定注释。它要求前五行内含独立的 `DisplayMarker`，拒绝残留的其他已知占位符，并补齐末尾换行。预览不会写入系统目录，也不会挂载或执行任何内容。
