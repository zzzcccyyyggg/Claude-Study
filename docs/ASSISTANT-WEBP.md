# 把两张 WebP 转成 PNG，交回原私聊

原私聊发来一张有损色阶图和一张带透明度的无损图。微信通信区检查附件，隔离区助手把两张图交给二号算力站。站端分别生成两份 PNG。联系人可以先领取第二张，重启后再领第一张。

## 复测第 36 组

在仓库根目录使用 Python 3.10+ 和 Go 1.26+ 运行。脚本使用合成消息、内置的两张小图和临时目录。解码依赖已[随仓库提供](../third_party/ximage/README.md)，运行时无需下载工具或登录微信。

```sh
python scripts/assistant_webp.py
go test ./station ./vmagent ./cmd/station ./wxbridge -run '^(TestImageFormats|TestWebPGuard|TestReplyArchiveLinkedFiles|TestBridgeTreeDirectoryLinks|TestStoreSymlinks)' -count=1
```

[联调脚本](../scripts/assistant_webp.py)对应[完整联调](../README.md#运行联调)第 36 组，共 **68 次交互、4 个外层会话**。每次重启都从同一份离线会话记录恢复。

| 会话 | 交互次数 | 核对内容 |
| --- | ---: | --- |
| 提交 | 25 | 微信拒绝 BMP、改名为 WebP 的 BMP 和扩展名错误的 WebP。收到两张有效 WebP 后，错线程或引用未收到的附件均不能启动算力站。有效请求只启动二号站，返回两个独立任务号 |
| 提示领取 | 10 | 冷启动后，助手用已保存的成果收尾。两次领取提示按输入顺序出现，第二次使用单独的通知，不重复提交任务 |
| 先领透明图 | 10 | 原私聊先领第二张，保留待确认的回执。另一私聊不能代领，同一张图不能领两次 |
| 再领色阶图 | 23 | 重启后拒绝再次领取透明图。原私聊领到第一张，逐件确认两张不同的回执。错误会话不能代确认，重复确认失败，`/文件` 显示两份均已发出 |

本例的[助手事件](ASSISTANT-PC.md)使用下列 `pc.argv`。两个来源都必须绑定到这个回合的实际入件，直接在聊天里输入命令不会启动任务。

```json
["pc","--站","2","run","图片批量","转格式","png","data/transfer/in/色阶.webp","data/transfer/in/透明.webp"]
```

每个任务返回 `image-<任务号>.png`。原私聊按提示发送 `/取` 加文件名。[第 35 组](ASSISTANT-IMAGE-BATCH.md)另验 PNG 转 JPEG、迁移通信区及逐件领取。

## 哪些图片可以处理

| 入口或操作 | 支持范围 |
| --- | --- |
| [微信通信区入件](../wxbridge/fileguard.go) | 接收 JPEG、PNG、WebP 和 GIF，拒绝 BMP。图片每份最多 10 MiB。静态 WebP 先做[容器检查](../wxbridge/picture_webp.go)，再[实际解码](../wxbridge/picture.go)验证压缩数据 |
| [算力站图片任务](../vmagent/fixed_image.go) | 改尺寸、裁剪和转格式接受 JPEG、PNG、BMP、静态 WebP。扩展名与内容须匹配。站端输入每份最多 64 MiB、16,777,216 像素。更小的目标尺寸不会放宽输入限制 |
| 改尺寸、裁剪 | JPEG 默认输出 `.jpg`，其余三种默认输出 `.png`。改尺寸按长边等比缩小，小图不放大。JPEG 若保留拍摄方向标记，按摆正后的坐标裁剪 |
| 转格式 | 目标只接受 `jpg`、`jpeg`、`png`，忽略大小写。两种 JPEG 写法都输出 `.jpg`，透明部分合成在白底上。输出 PNG 可保留透明度 |

本轮对 BMP 的实测直接从临时站端队列和本地网关进入。微信收件规则不随站端格式扩展而改变。GIF 不在上述三个任务的输入清单中，动图逐帧转换未验证。OCR 和图片放大仍限 JPEG、PNG。

## 如何核对结果

脚本先比对实际领取文件和各自任务回执的长度、SHA-256，再核对 PNG 文件头、数据块校验值、颜色通道和尺寸，解压并还原每一行像素。这样既能发现交付时调换文件，也能发现解码丢失透明度或颜色偏移。

| 合成输入 | 领取的 PNG | 本次 Linux 实测 |
| --- | --- | --- |
| `色阶.webp`，有损 VP8 | 4 × 3，RGB | 检查 12 个像素，与参考解码值相比，单通道最大误差为 1 |
| `透明.webp`，无损 VP8L | 3 × 2，RGBA | 检查 6 个像素，四个通道均与参考值一致，透明度包括 0、64、128、255 |

有损图的参考值取自压缩后再解码的样本。站端按 [RFC 9649 第 2.5 节](https://www.rfc-editor.org/rfc/rfc9649.html#section-2.5)的建议，将 VP8 的 Y′CbCr 按 BT.601 转为 RGB。[颜色转换实现](../vmagent/webp_color.go)还会对色度采样点做插值。不同解码器的插值和舍入方式可能带来差异，表中的误差只适用于这两份样本。

无网卡的 Linux 客机以普通用户运行上面的两条验证路径，15 个顶层 Go 测试全部通过，子用例未另计。[参数测试](../station/tasks_image_test.go)、[队列测试](../vmagent/fixed_image_formats_test.go)和[网关与私聊测试](../cmd/station/zones_pc_image_formats_test.go)覆盖 24/32 位 BMP 的两种扫描方向、带透明通道的 VP8X、白底合成、越界和损坏输入。[通信区测试](../wxbridge/webp_guard_test.go)还验证了截断码流不能作为有效静态图片进入工作区。

原版 Windows 算力站把图片任务交给 FFmpeg。本地处理器使用 Go 解码与编码、双线性缩放。上述测试未验证与原版的逐字节一致性，也未覆盖所有 BMP 编码变体或真实微信投递。
