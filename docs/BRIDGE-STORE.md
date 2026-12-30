# 微信桥的本地状态文件

[Go 接口](../wxbridge/store_bridge.go) · [回归测试](../wxbridge/store_bridge_test.go) · [通讯区目录迁移](BRIDGE-FILES.md) · [会话恢复](STORE.md)

`wxbridge.OpenBridgeStore(dir)` 在指定的专用测试目录读写桥状态。它接受新目录、空目录或此前用同一接口创建的目录。首次打开会写入标记并持有单写锁。用 `Close` 释放锁，重开后可继续使用原文件。没有默认家目录，也不会读取账号配置或 `WXBRIDGE_HOME`。

## 哪些状态能恢复

| 场景 | 接口和结果 |
| --- | --- |
| 目标队列 | `Save("queue/codex.json", rows)` 创建上级目录，写入同目录临时文件，同步并原子替换，返回完整路径。多联系人可用 `peers/2/queue/codex.json`。 |
| 未写入或内容损坏 | `LoadOr(key, fallback)` 在文件缺失、UTF-8 或 JSON 无效时返回默认值。有效的 `null`、`false`、`0` 和空数组均保留。数字读作 `json.Number`。 |
| 全文留存 | `WriteText` 排他创建 UTF-8 文件，返回文件名。`WriteBytes` 排他创建二进制文件，返回完整路径。文件已存在时均拒绝覆盖。用 `ReadBytes` 按原键读回。 |
| 人工暂停 | `Touch("pause")` 只在缺失时创建空文件。重复调用保留文件内容和修改时间。用 `Exists` 检查，`Remove` 删除，重复删除无错。 |
| 按时间命名 | `StoreStamp(now)` 采用传入时间的时区，格式如 `20261116-093012`。支持 Unix 零秒，不读取宿主时钟。 |

JSON 使用 UTF-8、一级一空格缩进，结尾无换行。对象键顺序和部分数字表示可能与原文不同。写入同一个队列时，进程内操作串行化。异常中断后只清理当前标记对应的临时文件，保留上次已替换的正文。一次保存只覆盖一个文件。

## 迁移和权限

桥文件、[持久会话](STORE.md)和[普通导入目录](BRIDGE-FILES.md)各有自己的入口。原来的 `OpenStore` 继续严格检查 `session.json`，会话损坏时阻止重放。`OpenBridgeStore` 的默认值规则只适用于普通桥 JSON。

[暂存队列测试](../wxbridge/store_bridge_test.go)把合成的 `sendq.json` 与 `xfer/out` 文件保存后重开，只将指定记录放入 `BridgeTree`，用 `ValidateNativeStages` 检查暂存路径和文件对应关系。换属主、少附件都会失败。`held` 等本地留存文件不随迁移导出。实际投递仍须校验收件人、权限和文件内容。

路径逐级检查。拒绝目录跳转、链接、Windows 重解析点、共享硬链接和大小写别名。Unix 要求当前用户持有目录及文件，权限分别为 `0700`、`0600`。Windows 使用文件句柄锁和重解析点检查。文件上限 256 MiB，目录树上限 4096 项，包含标记及预留的中断写入位置。路径、权限、容量和其他 I/O 错误会显式返回，避免当作空队列继续处理。

## 验收范围

在仓库根目录执行以下命令，所有读写都使用临时合成数据。

```sh
go test -count=1 -run '^Test(BridgeStore|Store|NativeStage)' ./wxbridge
```

原版存储函数离线差分共 346 项，341 项一致，其中 6 项重复写入均被拒绝，另有 78 项核对指定时间和时区下的文件名。5 项主动收紧，分别为未知文件、非法队列别名、将 JSON 写入留存文件、将普通文本写入 JSON 队列和目录占用文件位置。Go 测试另行检查中断写入后的恢复。未模拟磁盘硬件故障、真实账号目录或操作系统时区自动发现。
