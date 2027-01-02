# 普通文件上传中断、续传和回执

[最近一次传输](GATE-TRANSFER-ACCOUNTING.md) · [计数实现](../gate/folder_accounting.go) · [文件服务](../vmagent/folder_transfer.go) · [续传记录](VM-UPLOAD-RESUME.md)

`pc status` 里的「最近一次大文件」显示传输量和传输速率。中途断线也可能有读数。确认交付要看整文件校验和最终回执。若提交后断开，重跑同一条上传命令时，站端可以通过已发布文件的大小和摘要认出它。

## 数据读到哪一步

普通 `put` 进入 `xfer.pc` 后，网关将长度、JSON 帧和压缩或原始正文写给本地站端解码器。每条通道用一个 64 KiB 缓冲区和同步内存管道。计数使用每次写操作实际接受的字节数，短写同时返回错误时仍保留已交付的部分。返回的 `ok`、`progress` 和内部 `fixture.folder` 消息不计入上行流量。最后一条通道退出前结清所有写入。总数为零时保留上次读数。

| 合成中断点 | 网关从 PC 读入 | 解码器收到 | 上行记录 |
| --- | ---: | ---: | --- |
| 刚读完长度就失去站端 | 4 | 0 | 保留旧值，旧版误记 4 |
| 站端收到帧头和 11 字节正文后断开 | 142 | 119 | 119，旧版误记 142 |
| 接收端只读 11 字节便退出 | 8,192 | 11 | 11 |
| 上下文取消或站端关闭，缓冲区尚有数据 | 65,536 | 21 | 21 |

前两例在读写之间暂停一次 `net.Pipe` 读取，待站端会话结束再放行。后两例直接核对管道的写入量。离线时公开状态隐藏站端读数，测试另查网关内保存的记录。

## 用同一个临时目录重开五次

测试文件由 8 MiB 首块和 393,253 字节尾块组成。每次重新建立控制会话，重开文件服务并重新登记。表中「写入」按服务实际接受的逻辑分片累计，另逐字节比对临时文件或发布文件。重写已落盘的残块会再次计入本次写入量。表格列出一次实测，压缩长度取决于编码器。

| 阶段 | 上行字节 | 本次写入 | 阶段结束时的持久状态 |
| --- | ---: | ---: | --- |
| 压缩帧只送出 11 字节正文 | 140 | 0 | 暂存文件为空，没有完成块 |
| 首块完整，尾块还差最后 37 字节时断开站端 | 403,818 | 8,781,824 | 暂存 8,781,824 字节，只登记块 0 |
| 按 `have=[[0,0]]` 重传尾块，丢失块回执 | 636 | 393,253 | 两块完整，尚未发布 |
| 按 `have=[[0,1]]` 只发 `commit`，丢失最终回执 | 28 | 0 | 已校验并发布 8,781,861 字节，暂存和记录已移除 |
| 再次登记同名同内容文件 | 无数据通道 | 0 | `same=true`，用量仍为 8,781,861 字节 |

另有两次上传都传输了 262,281 字节，分块回执均成功。整文件摘要匹配的那次收到最终 `ok`。另一次站端报 `checksum`，PC 收到带原错误说明的 `xfer` 错误，目标文件不存在，用量为零。

## 原版依据与复原边界

- [原版 PC 明文](../recovered/original-deployment/usr/local/bin/pc#L607) 第 607–624 行按传输量和毫秒计算速率。第 2006–2025、2033–2045、2052–2071 行分别处理免传、已有块、压缩发送、分块确认及提交后失去回执。
- 留存的 `gate._ptr_Gate.attach.txt` 第 512–552 行按传输方向累计 `splice` 的结果。Linux amd64 的 `wscompute/gate.splice.func2` 在 `0x568e44`、`0x568e6c` 使用 65,536 字节缓冲区，在 `0x568f0c` 调用写入，`0x568f17` 累加返回的写入长度，`0x568f20` 才检查错误。
- Windows 静态记录 `station._ptr_Station.servePutStream.txt` 第 363、398、415、445 行可见读压缩块、核对摘要、写块、回执的顺序。第 214、245 行显示提交和回执。`station._ptr_xferRun.writeChunk.txt` 第 57–82 行在写入步骤成功后标记完成并保存记录。`station._ptr_Station.commitPut.txt` 第 129、298 行可见整文件校验和完成处理。
- 离线实现以网关内的接收解码器作为原始帧的交付点。随后文件服务按 384 KiB 内部分片写入，完整块通过校验后才保存续传记录。这一分片粒度属于复原适配器。静态证据不能确定实际电脑断电时保留的物理扇区或传输缓冲量。未改动助手本地成功统计、项目同步、控制协议或站点选择。

## 离线复测

[中断与短写](../gate/folder_upload_accounting_test.go) · [真实文件服务的恢复和回执](../gate/folder_upload_recovery_test.go)

```sh
go test ./gate -run '^TestFolderAccountingUpload' -count=1 -v
go test ./gate -run '^TestFolderAccounting' -count=20
go test ./gate ./station ./vmagent -run '^Test(Folder|LocalFolder|PCLargePut|PCShortPut|RevocationBetweenFolderFrames|RevokedFolderOperationCannotPublish|UploadPlan|UploadSlots|ProjectUploadVerifiedBytes)' -count=1
```

只需本地 Go 工具链、内存通道和测试临时目录。没有运行供应方原程序，没有接入实机或进行跨机断电试验。
