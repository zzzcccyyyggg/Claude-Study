# 视频信息的离线探测

[站端功能表](COVERAGE.md) · [媒体任务入口](../vmagent/desktop_media.go) · [固定任务参数](../station/media.go)

`视频信息`现在有一个只读的离线后备路径。站端没有 `MediaInfo.exe` 时，程序会对 MP4 或 MOV 读取 ISO Base Media File Format 的 `ftyp`、`moov`、`mvhd`、`trak`、`hdlr`、`tkhd` 和 `stsd` 盒，对 WebM 或 MKV 读取受限 EBML 的 `Info`、`Tracks`、`TrackEntry` 和 `Video` 元素，返回首个视频轨的时长、显示尺寸和编码名称。

## 返回字段

| 字段 | 来源 | 说明 |
| --- | --- | --- |
| `duration_ms` | `mvhd` 的时标和时长 | 换算为毫秒，必须大于零 |
| `width`、`height` | 视频轨 `tkhd` | 读取 16.16 定点值，范围为 1 至 65535 |
| `codec` | 视频轨 `stsd` 样本项 | `avc1` 等常见标识归一为 `AVC`、`HEVC`、`VP9`、`AV1` 或 `MPEG-4 Visual` |

MP4/MOV 文件必须有 `ftyp` 和 `moov`，盒长度不能溢出。WebM/MKV 文件必须有 EBML 头、Segment、Info 和 Tracks，元素长度不能溢出。两类容器都至少包含一个有效的视频轨。探测后会再次检查源文件的大小、修改时间和 inode，文件在读取期间变化会拒绝结果。离线解析只读取不超过 64 MiB 的快照，较大的文件仍需要固定的 `MediaInfo.exe`。

影片可以同时含有音频或其他非视频轨。此类轨道的 `tkhd` 通常不带显示尺寸，后备探测会跳过它们，只要求首个视频轨的尺寸和编码有效。

这个后备路径只提供信息任务。视频转码、抽帧、截取、缩略图、拼接、字幕和音频提取仍使用固定媒体工具，解码器与编码器没有被 Go 代码替代。其他容器和未覆盖的编码仍按缺少依赖处理。

## 安全边界

- 不执行文件中的脚本、路径或元数据。
- 不读取网络地址、旁车文件或绝对路径。
- 未识别的盒、截断数据、零时长、无视频轨和异常尺寸都会返回媒体格式错误。

## 复测

```sh
go test -count=1 ./vmagent -run '^TestOffline'
```

测试使用内存中构造的 MP4 盒和 EBML 元素，覆盖时长、尺寸、`avc1`/`VP9` 编码、含音频轨的影片、扩展名拒绝、任务回执和损坏输入。它不代表已经覆盖所有编码器、Matroska 变体或真实摄像机文件。
