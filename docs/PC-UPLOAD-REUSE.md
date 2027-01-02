# 普通文件上传后换名复用

对同一份大文件，第一次 `pc put` 完成后，即使关闭并重开使用同一专用目录的站端，再上传到**另一个名字**也可以在站内完成。PC 仍会计算本地文件摘要并登记。命中时站端校验并发布独立副本，返回 `done=true` 和 `from`，PC 的 JSON 回执带 `same=true` 和来源。原位置内容已经相同则只返回 `same=true`。复制出的新文件按实际大小计入目录用量。

## 原版依据

以下行号来自留存的 Windows 站端 IDA 汇编文本。函数地址只用于复核同一版本的静态记录。

| 位置 | 可确认的行为 |
| --- | --- |
| `station._ptr_Station.receivePut.asm` 第 62、78–102、157 行 | 区分内联和普通大文件。超过 256 KiB 的普通上传先尝试复制，未命中再准备分块。 |
| `station._ptr_Station.copySame.asm` 第 8–16、34、127、203、221–231、258、292、303–358 行 | 上限 1 GiB，候选过程共用 8 秒。读取索引，排除目标本身，按路径排序，核对类型、大小、修改时间、配额和可用空间。复制成功后更新记录与用量。 |
| `Station.loadHashes` 的 `0x14059a7e6`，`Station.rememberHash` 的 `0x14059a942`、`0x14059ab20` 和 `0x14059aca0` | 读写 `hashes.json`，按路径记多份来源。超过 5,000 条时优先淘汰较旧的记录，采用临时文件发布。站端 `putComplete.asm` 第 54 行也调用记入函数。 |
| `Station.copyVerified` 的 `0x1405a4a6d`、`0x1405a4ac3`、`0x1405a4c2e` 和 `0x1405a4d08`–`0x1405a4d80` | 限时分段复制，成功后清理该目标的在途文件和记录。 |
| [归档 pc 的 put_one](../recovered/original-deployment/usr/local/bin/pc#L1990) 第 2006–2015 行 | 分开处理原位置相同、站内复制、普通完成和分块上传。前两种都计入没有再传的文件数。 |

## 离线版边界

- [索引](../vmagent/folder_hashes.go) 使用专用根内的 `.pc/offline-hashes.json`。格式是本地版本，和原版数据文件没有互读约定。只保留能参与异名复制的大小范围。空文件和恰好 256 KiB 的文件仍走内联。下载校验的提示只在内存中使用。
- [候选校验](../vmagent/folder_reuse.go) 不遍历用户目录寻找副本。每份来源都重新读完并核对整文件摘要，发布前复核源和目标。索引缺失、过大、损坏或无法写入均不影响已完成的上传。所有候选均失效或超出预算时，继续走[原有断点流程](VM-UPLOAD-RESUME.md)。主动取消仍然终止，保留原有断点。只有站内发布成功才清理该目标的普通续传对。
- 普通目录移动和删除成功后同步更新已有提示。[三区入口](../cmd/station/zones_station.go) 额外要求来源与目标属于同一个明确的输入批次。不同回合、不同工作区及无共同归属的独立提交均重新上传。该限制来自本地批次归属规则。旧的 `TestLocalSlotChunkDedupAndGrant` 把连续两次独立提交当作可共享，现同时检查同一批次和独立批次。
- 同一个 `FileArea` 串行处理登记、发布和索引更新。关闭文件服务等待该服务在途的操作结束。独立进程同时写同一目录不在承诺范围内。只有实际保留并重开同一目录时才有跨重启复用，三区的临时站盘被销毁后仍需重新上传。沿用现有离线配额和文件系统写入结果，未模拟供应方的磁盘预留和系统暂停机制。

## 复测

在源码根目录使用本地 Go 工具链。测试仅用临时目录、合成内容和进程内管道。

```sh
go test ./vmagent ./cmd/pc ./cmd/station -count=1 -v -run '^Test(FolderReuse.*|TransferPipeReuseAcrossRestart|LocalSlotReuse.*|LocalSlotChunkDedupAndGrant)$'
go test ./vmagent ./gate ./cmd/pc ./cmd/station -count=1 -run '^Test(Folder|LocalFolder|Transfer|AssistantPut|LocalSlot|PCArchive|QueueAtomic|FixedQueue|RevokedFolder|IsolatedFile|VMFile|GuestFile|DiskProject|ProjectSync|PartialDownload|Upload|AssistantFolder|StationPollActualUpload|FileRecount)'
```

[PC 贯通测试](../cmd/pc/transfer_reuse_test.go) 每一步都重开 PC、网关会话和站端目录。初始版本在后两次异名上传中各重复写入 262,161 字节并提交一次。修复后的实测如下。

| 操作 | 登记 | 数据通道 | 传入站端的文件字节 | 分块提交 |
| --- | ---: | ---: | ---: | ---: |
| 首次上传 | 1 | 1 | 262,161 | 1 |
| 重开后改名 | 1 | 0 | 0 | 0 |
| 同名重试 | 1 | 0 | 0 | 0 |
| 移动原目录并删除副本，再次重开后换名 | 1 | 0 | 0 | 0 |

表中按站端收到的 `write.data` 长度统计，未包含控制帧、压缩开销及站内复制的磁盘读写。1 GiB 上界用条件测试覆盖，未生成 1 GiB 实体文件。另有[断点与失效来源](../vmagent/folder_reuse_test.go)、[索引恢复和并发关闭](../vmagent/folder_hashes_test.go)及[跨批次与工作区](../cmd/station/zones_station_reuse_test.go)回归。

## 进程间复测

在[三次独立启动](PC-TRANSFER-LAB.md#三次独立启动)的无网 Linux 实验中，第一次启动上传 1 MiB 和 1 字节两份文件，随后关闭并移交站端专用目录。第二轮由 Go 客户端、第三轮由归档 `pc` 客户端各换名提交 1 MiB 原件。每次只收到一个 `put` 控制请求，回执含 `done=true` 和来源路径。没有传输授权、数据块或上传提交帧。站端生成的文件与原件摘要相同、文件标识不同。两次复制后用量分别为 2,097,153 字节和 2,097,152 字节。删除新副本不影响原件。复测命令如下。

```powershell
python -I -B -X utf8 scripts/offline_lab.py --runtime "D:\lab\linux" --only transfer
```

运行时路径按[准备说明](OFFLINE-LAB.md)替换。这一步验证的是本项目的三个独立服务与两种客户端互通，原供应方的站端二进制未参与运行。
