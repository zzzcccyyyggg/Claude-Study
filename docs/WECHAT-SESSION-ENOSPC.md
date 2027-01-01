# 微信离线会话在 Linux 空间耗尽时的恢复

[单独复测脚本](../scripts/wechat_session_enospc.py)用 Linux 客机检查复原版 `station -offline-zones-store`。每条 JSON 请求启动一次新进程，读取同一个合成场景的会话目录。使用正常编译的程序，未替换文件系统调用、注入错误或改动业务代码。

## 复测

在源码根目录执行，Go 应可直接从本机调用。`--runtime` 指向已备好的 Windows QEMU、内核和 `base.cpio.gz` 所在目录，也可由 `REPRO_QEMU` 指定。没有运行环境时完整复测返回 2。`--compile-only` 只检查客机脚本语法并交叉编译 Linux/amd64 程序，输出 `guest_ran=false`。

```powershell
python -I -B -X utf8 scripts/wechat_session_enospc.py --compile-only
python -I -B -X utf8 scripts/wechat_session_enospc.py --runtime "本地运行时目录"
```

[客机入口](../scripts/qemu_lab.py)使用 512 MiB 内存、TCG、`-nic none` 和内存初始文件系统，不挂载宿主盘或共享目录。宿主仅构建程序和临时镜像。客机启动时核对入口、进程父子关系、回环网卡和站端程序摘要。专用 `tmpfs` 限 1 MiB、128 个 inode，在客机内固定挂到 `/tmp/wx-enospc`。随即清空附属组并切到 UID/GID 1000，检查有效能力为零。每次占位前确认独立挂载、容量和可用 inode。只对固定占位文件做一次有上限的写入，保留 0 或 4096 字节。独立写入探针验证再多 1 字节会得到内核错误 `ENOSPC`（28），然后移除探针。站端报错还必须指向本会话标记指定的 `.pending-*` 临时文件。每次失败核对会话和历史两层校验、旧文件字节、未遗留临时文件及可用空间。

## 五个写入位置

客机实测 33 次独立进程，五处均观察到真实空间不足。本轮[统一验收](OFFLINE-LAB.md)中，正常群消息会话为 5,831 字节，空间不足时提交的接收标记会话为 516 字节，再次写回失败后仍是原来的 516 字节。时间和校验字段会影响长度，脚本检查是否越过一页、提交顺序和字节是否相同。成功结果含 `guest_ran=true`、`enospc_count=5`、`requests=33`、`qemu_exit=0` 和 `guest_exit=0`。

| 位置 | 耗尽时的状态 | 释放空间后重开 |
|---|---|---|
| 私聊接收标记 | [处理前保存](../cmd/station/zones.go#L987)失败，命令返回一行 `error`，退出码 0，旧记录未改 | 同一消息可接收一次，第二次按重复拒绝 |
| 私聊答复入队 | [提交历史](../cmd/station/zones_store.go#L255)失败，旧请求和“已开始处理”提示仍在，未产生答复 | 用原请求编号重试，得到一份私聊答复 |
| 队首确认 | 两份已完成答复仍在，原队首编号、收件人和正文不变 | 原编号可确认一次，重复确认被拒，下一份仍给项目组的张三 |
| 群消息最终提交 | 仅余一页时 [20 字预览](../wxbridge/inflight.go#L45)及其标记已经提交，完整事件写入失败 | 保留原历史及唯一标记，同文正常对照可完整转交 |
| 重开时恢复写回 | 同一标记在[恢复保存](../cmd/station/zones_store.go#L169)时再次遇到空间耗尽，磁盘字节不变 | 连续重开只有一个发给主控的 `restarted` 提示，无待处理群请求。同一消息在确认前后均按重复拒绝 |

后四处均要求退出码 1 且标准输出为空，避免把未完成的提交当作成功答复。[原子替换](../wxbridge/store.go#L173)会先写临时文件，再同步和改名。实验仅验证写入空间不足和释放后的恢复，未测硬件断电、块设备缓存落盘、改名或同步阶段的 I/O 故障。未运行原版 Python 或真实微信，不能由此推断外部消息只送达一次。进程中断另见[会话提交中止](WECHAT-SESSION-INTERRUPT.md)。

也可通过 `python -I -B -X utf8 scripts/offline_lab.py --runtime "本地运行时目录" --only wechat-enospc` 单独复测。检查 `passed=true`、`requests=33` 和 `enospc_count=5`。单独运行的 `complete=false` 表示没有执行其余 12 组实验。
