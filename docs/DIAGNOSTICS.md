# 用合成记录检查通信区

[联调入口](ZONES.md) · [窗口与发送核对](CHAT.md) · [诊断函数](../wxbridge/diagnostics.go) · [内存规则](../wxbridge/memory.go)

在仓库根目录运行 `go run ./cmd/station -offline-zones`，每行输入一份独立检查。只使用合成材料，明文输入仍会经过调用者的终端或管道。`diagnose` 只读，不读取系统进程、桌面或通知总线，输出不包含通知原文和进程命令行，也不把检查事件写入会话记录。

## 群聊、通知和敏感内容

`diagnostic` 可以同时包含多个检查项。**`notify` 和旧字段 `notifications` 只能选一个**。即使旧数组为空，同时提交两者也会拒绝整次请求。

|可选字段|怎样填|怎样看结果|
|---|---|---|
|[`group` 群聊诊断](BRIDGE-GROUPDIAG.md)|填群名 `group`，再从读取 `read`、提及 `at`、资料卡 `card`、模拟发送 `send` 中至少选一项|按步骤返回观察结果，`rows` 和 `verdicts` 汇总判断。画面变化和手机端确认分开记录，诊断不授予群成员权限|
|[`notify` 通知服务](BRIDGE-NOTIFY.md)|用 `events` 模拟接收、关闭和服务查询。对照文字放在与 `notify` 同级的 `samples` 数组中|查看结束原因 `state`、编号 `ids` 和释放状态 `released`。若只需统计一轮通知，仍可传旧的 `notifications` 数组|
|[`redact` 敏感内容检查](BRIDGE-REDACT.md)|用 `texts` 传合成文字，或用 `files` 传文件名和 Base64 数据|每项的 `findings` 列出原版类别，`held` 表示是否暂缓。额外保护也可能暂缓未命中原版类别的内容。诊断通过不会直接放行附件|

```jsonl
{"op":"diagnose","diagnostic":{"group":{"group":"测试群","send":{"who":"甲","confirm":"y","changed":true,"real":"普通"}}}}
{"op":"diagnose","diagnostic":{"samples":["样本甲"],"notify":{"seconds":5,"events":[{"at_ms":10,"body":"样本甲","replaces":17},{"at_ms":20,"method":"CloseNotification","id":17},{"at_ms":30,"body":"[2条]"}]}}}
{"op":"diagnose","diagnostic":{"redact":{"texts":["普通文字","口令是普通样本"]}}}
```

第一行模拟画面已变化，手机端只看到普通文字。第二行关闭编号 17 后仍保留两条统计，`ids` 为 `[17,2]`。第三行的第二条文字命中 `assignment-zh`，结果只显示分类和处置，不回显正文。

**持久会话有额外的输入检查。** 启用 [`-offline-zones-store`](STORE.md) 时，系统先检查整份请求，再处理只读诊断。命中保护规则的合成样本也可能直接返回“此输入不能写入持久会话”，不会生成对应的分类报告。需要逐项查看此类样本的分类时，使用上面的内存会话。两种模式都不追加诊断事件。

## 其他检查示例

```jsonl
{"op":"diagnose","diagnostic":{"steps":"459","width":800,"lines":["搜索","切换账号"],"self":"助手","mention":"@助手\u2005核对"}}
{"op":"diagnose","diagnostic":{"notifications":[{"at_ms":105,"body":"样本一"},{"at_ms":290,"body":"[2条]","replaces":18}],"samples":["样本一","样本二"]}}
{"op":"diagnose","diagnostic":{"memory":{"uid":1,"processes":[{"uid":1,"cmdline":"./wechat","rollup":"Pss: 2048 kB"}],"current":{"path":"0::/demo.slice/bridge","current":"1258291200","max":"max","stat":"anon 1073741824\nfile 2097152"},"samples":[]}}}
```

- `steps` 只解析原菜单编号。`459` 会恢复为校准、版式探测和接收核对，`12` 直接选择内存。编号按菜单顺序去重，输入有误时不会改成默认全选。返回计划中的其他步骤可能尚未实现。
- 同时出现搜索和登录字样时，窗口宽度达到 600 像素优先判为主界面。只有搜索字样的小窗口归为未知。仅比较输入的识别行。兼容字符转换仍有局限。
- `copyForm` 检查紧贴名字的 @ 及名字后连续空白的码点。`shape` 最多检查首个 @ 之后 16 个字符。字母和汉字标记 L，数字 N，空白 S 和其他字符 P 带码点。检测到某个名字不会改变通信名单。
- 通知轮次与前台、后台测试分开传入。相对时间使用非递减毫秒数，等待上限 180 秒。达到 6 条后，模拟每 500 毫秒一次的检查，再保留 3 秒观察合并通知。计数器每条加一，`replaces` 非零时使用替换编号。`complete` 对照显式给出的测试文本，`merged` 核对合并提示。计时使用固定步长，未验证真实桌面调度。没有订阅或保存真实通知。
- `memory` 按相同用户过滤进程，依据首个匹配的组件将 PSS 相加后换算为 MiB。`path` 传入合成的 cgroup 行，`current`、`max`、`stat` 中的内存数值单位是字节。`samples` 省略时不返回数值峰值，传数组时合并当前采样。按原诊断算法在匿名内存峰值基础上加 400 MiB，再向上取整到 256 MiB 的倍数。匿名内存为零或缺失时改用各分组 PSS 之和。示例结果为 1536 MiB。该值仅是对照输出，不更改任何限额。

## 复测

```sh
go test -count=1 ./wxbridge ./cmd/station -run 'TestDiagnostic|TestZoneDiagnostics|TestVerifiedReply|TestGroupDiag|TestBridgeNotify|TestBridgeRedact|TestNativeTailDiagnosticPrivacy'
```
