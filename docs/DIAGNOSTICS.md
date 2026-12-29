# 用合成记录检查通信区

[联调入口](ZONES.md) · [窗口与发送核对](CHAT.md) · [诊断函数](../wxbridge/diagnostics.go) · [内存规则](../wxbridge/memory.go)

运行 `go run ./cmd/station -offline-zones`。每行是一份独立检查，允许一次提交多个检查项。`diagnose` 只读，不读取系统进程、桌面或通知总线，输出不包含通知原文和进程命令行，也不把检查事件写入会话记录。

```jsonl
{"op":"diagnose","diagnostic":{"steps":"459","width":800,"lines":["搜索","切换账号"],"self":"助手","mention":"@助手\u2005核对"}}
{"op":"diagnose","diagnostic":{"notifications":[{"at_ms":105,"body":"样本一"},{"at_ms":290,"body":"[2条]","replaces":18}],"samples":["样本一","样本二"]}}
{"op":"diagnose","diagnostic":{"memory":{"uid":1,"processes":[{"uid":1,"cmdline":"./wechat","rollup":"Pss: 2048 kB"}],"current":{"path":"0::/demo.slice/bridge","current":"1258291200","max":"max","stat":"anon 1073741824\nfile 2097152"},"samples":[]}}}
```

## 各项含义

- `steps` 只解析原菜单编号。`459` 会恢复为校准、版式探测和接收核对，`12` 直接选择内存。编号按菜单顺序去重，输入有误时不会改成默认全选。返回计划中的其他步骤可能尚未实现。
- 同时出现搜索和登录字样时，窗口宽度达到 600 像素优先判为主界面。只有搜索字样的小窗口归为未知。仅比较输入的识别行。兼容字符转换仍有局限。
- `copyForm` 检查紧贴名字的 @ 及名字后连续空白的码点。`shape` 最多检查首个 @ 之后 16 个字符。字母和汉字标记 L，数字 N，空白 S 和其他字符 P 带码点。检测到某个名字不会改变通信名单。
- 通知轮次与前台、后台测试分开传入。相对时间使用非递减毫秒数，等待上限 180 秒。达到 6 条后，模拟每 500 毫秒一次的检查，再保留 3 秒观察合并通知。计数器每条加一，`replaces` 非零时使用替换编号。`complete` 对照显式给出的测试文本，`merged` 核对合并提示。计时使用固定步长，未验证真实桌面调度。没有订阅或保存真实通知。
- `memory` 按相同用户过滤进程，依据首个匹配的组件将 PSS 相加后换算为 MiB。`path` 传入合成的 cgroup 行，`current`、`max`、`stat` 中的内存数值单位是字节。`samples` 省略时不返回数值峰值，传数组时合并当前采样。按原诊断算法在匿名内存峰值基础上加 400 MiB，再向上取整到 256 MiB 的倍数。匿名内存为零或缺失时改用各分组 PSS 之和。示例结果为 1536 MiB。该值仅是对照输出，不更改任何限额。

运行 `go test -count=1 ./wxbridge ./cmd/station -run 'TestDiagnostic|TestZoneDiagnostics|TestVerifiedReply'` 可检查菜单、窗口、群提及、通知截止时间、内存计算和重启后的投递状态。请仅使用合成材料。明文输入仍会经过调用者自己的终端或管道。
