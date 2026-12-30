# 微信桥的桌面状态与启动等待

在已选中通讯区的离线会话中，发送 `{"op":"bridge-describe"}` 可以查看最近一次主循环写出的状态。它返回桌面提示 `text`、退出码 `exit_code`、是否采用近期记录 `fresh` 和原始记录 `status`。读取不会推进时钟，也不会刷新记录。要看此刻按当前配属生成的快照，请用 [`bridge-status-file`](BRIDGE-STATUS-FILE.md)。

例如，主循环在第 1000 秒写出 `{"state":"paused","updatedAt":1000}`，第 1090 秒查询仍会显示人工模式。再过一秒，若期间没有新记录，提示会变为已停 1 分钟，最后状态是人工模式。**最近写过状态只说明主循环报过状态**。掉线、未连接工作区或诊断中也可能有新记录。

## 如何解读提示

- `wxbridge.StatusSample.Describe(now)` 读取调用方提供的合成样本。管理员已关闭时直接显示开关位置，`Fresh` 为假。状态文件自身写着 `off` 时，仍按文件时间判断。
- `updatedAt` 必须是 Unix 整秒。没有可用记录时显示首次启动指引，超过 90 秒显示最后状态和经过的整分钟数。为兼容原读取器，未来时间戳仍可通过检查，布尔值按 0 或 1 读取。字符串和带小数点的数值均无效。
- `not-ready` 直接解释[工作区连接原因](BRIDGE-CONNECTION.md)。窗口、登录或校准等其他问题优先显示，已知的连接原因另起一行。`timing` 所有值均为整数时显示[上一条回执用时](TIMING.md)，缺失的 `ack` 按零秒显示。只有 `contactsBad: true` 会追加名单异常提示。
- 仅桌面接口在 `wrong-chat` 时可用合成的 `title.json` 和已验证的私聊名单复现标题对比。空行略过，全空时提示未识别出文字。站端 `bridge-describe` 不填充标题或姓名，不能把本地诊断文本作为聊天回复。

## 等待与校准收尾

`wxbridge.FreshStatus(raw, now, since)` 可额外要求记录时间不早于 `since`。`WaitStarted(samples, now, since, limit)` 从起点开始每秒检查一次，样本用尽后沿用最后一条。返回 `Started`、等待秒数 `Elapsed` 和检查次数 `Checks`。传入 30 时只检查第 0 至 29 秒。非正数不检查，超过 30 的值按 30 处理。

`StatusSample.FinishCalibration(now, samples)` 模拟[校准](WECHAT-LAYOUT.md)完成后的提示。组件开启时，若缺少近期记录或最近状态是 `diag`，它会记录一次启动请求并检查随后提供的样本。若第 30 秒才写出状态，等待已超时，但最后一次读取仍可以看到它。`running`、`starting`、`needs-calibration` 会共用一条等待新位置生效的提示。

`StartMessage()` 返回原桌面启动提示，保留末尾换行。`Describe` 与校准提示的 `Text` 省略最后的换行。提示内的路径沿用原部署，仅作显示。这些函数不启动进程，不访问真实微信、磁盘或系统时钟，也不实际等待。

## 验证

```sh
go test -count=3 -shuffle=on -run '^TestBridgeStatus' ./wxbridge
```

另用原版函数和合成样本对照 1,144 项，桌面状态 331 项、时间戳判断 336 项、启动等待 341 项、校准收尾 135 项、启动提示 1 项，均一致。对照范围不含真实看守进程、桌面截图或登录。公开实现额外限制单个 JSON 对象在 64 KiB 和 1,024 个键以内，拒绝重复键，整数限有符号 64 位。未知状态只显示长度不超过 40 的小写字母、数字和连字符组合，其他异常标签显示为“未知”。这些限制另由 Go 测试覆盖。
