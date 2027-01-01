# 微信离线会话提交中止

[复测脚本](../scripts/wechat_session_interrupt.py)使用合成消息，在站端持久会话的两个位置中止持锁的测试子进程。每次恢复都重新打开同一个临时目录。只执行 Go 测试程序，不需要微信、账号、桌面、外部助手或站点连接。

## 复测

仓库根目录运行第一条。第二条会额外交叉编译 Linux amd64 测试程序。

```powershell
python -I -B -X utf8 scripts/wechat_session_interrupt.py
python -I -B -X utf8 scripts/wechat_session_interrupt.py --check-linux
```

可用 `--go` 指定本地 Go。脚本关闭 Go 模块下载，使用临时 [Go overlay](../scripts/wechat_session_interrupt.py#L19) 在测试构建中插入改名前的同步点，并载入 [testdata 中的测试](../cmd/station/testdata/session_interrupt_test.go)。普通构建和直接运行 `go test ./cmd/station` 都不会包含这些测试或同步点。源文件中找不到唯一的预期插入位置时，脚本会拒绝构建。

Windows 本地两项均通过，另以 `-count=5` 连跑各五次，十次均通过。未加载 overlay 的原有存储、接收恢复和提交失败测试另有 11 项通过。以下为第二条命令的结果，`linux_amd64_compiled` 仅表示成功交叉编译。两项测试还通过了[无网 Linux 客机独立运行](../scripts/station_guest_tests.py)，在 UID 1000 下执行。

```json
{"verified": 2, "phases": ["ack", "incoming"], "linux_amd64_compiled": true}
```

## 中止点与恢复结果

| 流程 | 中止前已核验的磁盘状态 | 重新打开后的结果 |
| --- | --- | --- |
| [群消息入队，最终会话改名前](../cmd/station/testdata/session_interrupt_test.go#L273) | 正式 `session.json` 仍是原快照和「项目组」成员「张三」的接收标记。专属临时文件已完整写入、同步并关闭，能独立回放出一条该成员的待办。 | [恢复时清理临时文件](../wxbridge/store_fs.go#L272)，只消费正式接收标记。没有遗留待办，主控只收到一条带群名的 `restarted` 提示。确认前后重复交入相同消息编号均被拒绝，提示只能确认一次。 |
| [私聊确认已提交，答复调用方前](../cmd/station/testdata/session_interrupt_test.go#L313) | 预先排入一条私聊答复和一条群答复。首条 `ack` 已是正式会话末条事件，临时文件已消失。输出器已经接到对应编号的成功回执，尚未写给调用方。 | 旧确认被拒绝，正式会话原字节不变。下一条仍交给「项目组」，保留原请求编号和「张三：第二份结果」。旧确认无法消费群答复，群答复只能确认一次。 |

[父进程](../cmd/station/testdata/session_interrupt_test.go#L177)只用当前测试程序启动子进程。双方通过独立临时目录、随机挑战值、阶段和子进程编号完成两次握手。父进程还会核实第二个写入者收到 `ErrStoreBusy`，检查提交内容、校验和及可回放状态。全部通过后才中止手中持有的子进程，不按进程名或外部编号查找目标。握手失败时关闭管道并等待退出。中止后再次核对文件原字节和管道中没有多余输出，随后用正常站端入口逐次重开，验证锁已释放。

## 证据与限制

- 原版 [接收恢复](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/bridge.py#L673)会移除未完成记号，对有效记号提示可能未转达。[出件完成](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/dispatch.py#L115)按编号移除并保存队列。这里的两项实验验证复原站端的离线会话，未运行原版 Python，也不计入原版函数对照样例数。
- 站端在[处理消息前](../cmd/station/zones.go#L979)先[提交接收标记](../cmd/station/zones_inflight.go#L24)，[持久化变更](../cmd/station/zones_store.go#L243)后才[写出结果](../cmd/station/zones_store.go#L212)。实验覆盖的是持锁进程在[改名之前](../wxbridge/store.go#L190)和提交完成后的两个确定位置。已有[构造接收中断](../cmd/station/zones_inflight_test.go#L75)、[残留临时文件](../wxbridge/store_test.go#L309)和[归档部分写入](WECHAT-ARCHIVE-COLLISION.md)仍单列验证。
- 操作系统和文件系统保持运行。[Unix 目录同步](../wxbridge/store_unix.go#L28)与 [Windows 文件同步](../wxbridge/store_windows.go#L41)的实现不同。这两项不覆盖硬件断电、内核崩溃、改名系统调用内部中断或真实微信回执，也不能据此保证外部消息恰好送达一次。

## 接入建议

本地检查可直接运行首条命令，或调用 `exercise(go="go", check_linux=False)`，它会拒绝漏跑、跳过或重复的测试。无网 Linux 客机可在构建机的临时目录调用 `write_overlay(work)`，把返回路径作为 `go test -c -overlay` 的参数，保留临时目录直至编译结束。将编好的测试程序载入客机，以普通用户和独立可写的临时目录执行以下命令，并核验两个名称各通过一次且均有 `verified` 输出。

```sh
/lab/station.test -test.v -test.count=1 -test.run='^TestSessionInterrupt(IncomingBeforeRename|CommittedAck)$' -test.timeout=120s
```
