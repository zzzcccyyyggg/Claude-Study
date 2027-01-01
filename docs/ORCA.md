# Orca 离线消息队列

[项目首页](../README.md) · [队列代码](../orca/bridge.go) · [故障与回执](../orca/delivery.go) · [恢复检查](../orca/snapshot.go) · [测试](../orca/bridge_test.go)

在仓库根目录运行 `go test -count=1 ./orca -skip "^Test(CLIProcess|WorktreeProcessCopy)"` 可检验离线队列与回执处理，跳过 CLI 子进程测试。调用方负责检查工作区关系、联系人权限和具体任务。

## 微信助手交接

原版 [submit](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/backend.py#L186) 按智能体转换待发送文字，成功后把实际输入存入 `before.text`。[collect](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/backend.py#L234) 用这段文字定位屏幕回显。比如队列里写着「核对 @合成/表格.txt」，Codex 收到的是「核对 合成/表格.txt」。用队列原文搜索屏幕可能会把用户的问题当成新答复。

[当前实现](../orca/backend.go)在确认发送后单独保存实际输入。队列原文继续用于去重与重试。Codex 采用[原版路径与末尾点名规则](../recovered/original-deployment/usr/local/lib/workspace-mgr/wxbridge/wxbridge_lib/attach.py#L37)，Claude 保留原文。重试须带原回执编号。收到普通等待超时时继续等待，连接异常时先读取同一终端的合成画面。遇到确认提示后继续轮询的间隔为 10 秒。空闲画面暂时没有新内容时每 3 秒重读一次，连续收取满 30 秒后允许空答复。

[恢复已发送请求](../orca/saved_turn.go)时，只接受与队列原文或已绑定引擎转换结果一致的 `before.text`。已记录的原文回显仍然有效。v34 及更早的历史沿用旧规则，v35 的新提交和新快照使用已确认文字。别名必须与请求、会话及引擎匹配。恢复后从等待阶段继续，无需重新提交。

[微信跨语言对照](WECHAT-PARITY.md)用固定回执和模拟时钟比较 37 组助手交接与 14 组带原编号的重启恢复。另有 [Go 回显测试](../orca/submitted_text_test.go)与[旧版回放和新版快照测试](../cmd/station/zones_submitted_text_test.go)。这些测试未连接实际终端、微信账号或外部服务。

## 受控助手 CLI 生命周期

`orca.NewCLIProcess` 只接受管理员指定目录中的原生 `orca` 或 `orca.exe`，会在绑定时记录文件身份和 SHA-256。每次调用重新核对同一文件，使用固定参数计划、空环境和有限标准输出。请求取消或超时不会把外部诊断文字带回队列。

Unix 下每次调用建立独立进程组，超时会终止整个进程组，避免 CLI 启动的分页器或语言运行时在队列已经失败后继续运行。Windows 保留 `exec.CommandContext` 的原生终止路径。发送操作的回执仍由调用方按 handle、重试编号和工作区校验，网络或进程失败不会自动重复发送正文。

### 中断正在运行的终端

原版 `/停` 使用 `terminal send` 向当前自有终端发送一个固定的 ESC 字节。`CLIProcess.Interrupt` 只接受经过调用方校验的工作区、助手和终端句柄，生成固定参数并检查 `result.send.accepted`。它不接受任意按键数据，也不把“接受按键”解释成助手已经空闲。站端保留原请求和回执，后续仍需用 `terminal wait` 与屏幕观察确认最终状态。没有真实 CLI 绑定时，离线状态机继续只模拟中断结果。

## 一次本地往返

```go
func roundTrip() (string, error) {
    b := orca.New()
    r, err := b.SubmitOnce("m-1", "demo", "ext-codex-g1", "codex", "核对文件")
    if err != nil {
        return "", err
    }
    if r.Duplicate || !b.Begin(r.ID) {
        return "", orca.ErrNotReady
    }
    if err := b.Complete(r.ID, "文件已核对"); err != nil {
        return "", err
    }
    reply, ok := b.Peek()
    if !ok || reply.RequestID != r.ID || !b.Ack(reply.ID) {
        return "", orca.ErrConflict
    }
    return reply.Text, nil
}
```

工作区、会话标识和智能体共同确定一条队列。群内不同成员使用同一个群会话标识，成员显示名只用于排版。两个群或者两个私聊使用不同标识。每条队列最多五项，包括正在处理的任务。

- `SubmitOnce` 按工作区、会话和消息 ID 查重。相同 ID 对应相同任务时返回最初的回执并标记重复。用原 ID 更换正文或智能体会返回冲突。普通 `Submit` 不按正文猜测重复。
- `Position` 从 1 开始。原始回执保留入队时的位置，`Pending` 显示现在的位置。相同会话按接收顺序执行，其他会话可独立推进。
- `Ready` 用于查询，`Begin` 在锁内领取队首。有并发操作或外部副作用时先成功领取，再由调用方处理。包内不会解释消息正文。
- `Complete` 同时登记待发回复和结束请求。回复从原请求继承会话，调用者无法通过回复正文改投其他会话。使用 `Peek` 查看队首，消费成功后用回复 ID 调用 `Ack`。只有愿意一次接管全部回复时才用 `Drain`。

## 中断、恢复和故障

|情况|本地处理|
|---|---|
|尚未提交|保留队列顺序。使用 `Interrupt` 按 ID 取消单条，或 `Stop` 清掉指定会话还在排队的条目。已送达的条目仍可收回回复。|
|发送中，重启时没有重试编号|交付结果不明，放入错误提示并结束该条，避免再次执行。|
|发送中，已记录重试编号|保留原编号等待回执。只能使用相同编号确认，`Begin` 不会再次领取。|
|已送达|继续等回复。轮询超时调用 `Waiting`，不会触发新的提交。同一种确认提示只提醒一次。等待达到 3 分钟后首次提醒，此后在 10 分钟的各个整点提醒，最多六次。|
|目标正忙、启动中、等待确认或暂时不可达|调用 `Fail` 后按 10、30、60、120、300 秒退避。没有实际定时器或后台重发线程。已送达请求不会退回未提交状态。|
|接收方明确拒绝、会话消失|生成同会话的失败回复，防止队首长期阻塞。|

`Snapshot` 返回包含合成事件的 JSON，最大 64 MiB。把原字节交给 `Restore`，恢复后用 `Pending`、`Progress` 和 `Peek` 继续处理。快照保存会话、队列、暂停状态、重试编号、待发回复和最近 500 条带消息 ID 的结束记录。恢复时检查会话归属、队列顺序、格式和重复 ID。快照有明文消息，适用于本地受信任的调用方。只要未保存最新状态，就无法保证跨进程的提交结果。

## 排版与文件观察

[Split 和 Pacer](../orca/reply.go) 独立于队列。原始回复保持完整。私聊调用 `Split(text, agent, "")`，群聊第三个参数传发话人显示名。每条连同前缀最多 1500 个 Unicode 码点，最多三段。发生截断时返回 true，前两段展示开头，第三段说明长度。从第 7 版起，通信区调用方在保存全文后使用 [SplitArchived](ARCHIVES.md) 追加可查询的逻辑名称。`Pacer.Reserve` 在间隔不足 1.5 秒或过去一分钟已有 15 条时返回 false。

[FileScanner](../orca/files.go) 每个会话使用独立实例。连续两次观察文件名、大小和修改时间一致，且相隔至少 3 秒后，按修改时间从早到晚每轮给出至多五项。完成后以 `Record` 登记调用方提供的字节。同名文件只改时间且内容未变时不会重复计入。文件记录保留最近 500 项。文件记录和限速时间只在各自的实例中保存，不包含在消息快照里。
