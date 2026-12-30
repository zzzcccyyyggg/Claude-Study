# 微信答复与附件的敏感内容检查

[诊断入口](DIAGNOSTICS.md) · [附件检查顺序](FILE-GUARD.md) · [分类实现](../orca/redact.go) · [附件与批次](../wxbridge/redact.go) · [专项测试](../wxbridge/redact_test.go)

通信区对答复全文做检查。命中时整条暂缓，诊断结果只给出类别、计数和固定原因码。不会在返回值里复制命中的片段、附件名、字节、下标或原文。请只使用合成数据，命令行输入本身仍会经过调用者的终端或管道。

## 试用诊断

在仓库根目录运行 `go run ./cmd/station -offline-zones`，输入下面一行。附件数据是示例文字的 Base64 编码。

```jsonl
{"op":"diagnose","diagnostic":{"redact":{"texts":["普通文字","口令是普通样本 密码是普通样本"],"files":[{"name":"示例.txt","data":"5a+G56CBPeaZrumAmuagt+acrA=="}]}}}
```

返回结果的 `redact` 部分如下。第二条文字中有两处同类赋值，计为一项。附件另计一项。

```json
{
  "texts": [
    {"findings": [], "held": false},
    {"findings": ["assignment-zh"], "held": true, "reason": "secret"}
  ],
  "files": [
    {"findings": ["assignment-zh"], "held": true, "reason": "secret"}
  ],
  "counts": {"assignment-zh": 2},
  "held": 2
}
```

- `texts` 和 `files` 各自按输入顺序对应。每项的 `findings` 按原规则的顺序去重。一个样本可命中多类，顶层 `held` 仍然只计一次。
- `counts` 统计每个原版类别命中的样本数。原版分类没有命中时，既有保护仍可能要求暂缓，因此应检查每项的 `held`。例如，带引号的 JSON 键仍受本项目原有赋值规则保护。
- 一次可提供 1 至 128 项。诊断函数限制单条文字不超过 256 KiB，文字、文件名与解码后附件总计不超过 24 MiB。外层输入通道的大小限制仍然适用。诊断只读，不发消息、不暂存附件、不消耗领取次数。
- 附件先检查名称、格式、大小和扩展名。名称被拒时不会继续分析正文。文本附件按 UTF-8 或 GB18030 解码。固定原因码包括 `name`、`empty`、`type`、`too-big`、`name-ext-mismatch` 和 `secret`。诊断通过后，实际交付仍需另行满足文件授权、确认和配额要求。

## 分类与限制

| 原版类别 | 检查内容 |
| --- | --- |
| `private-key` | 私钥块的起始标记 |
| `token-sk`、`token-github`、`token-slack`、`token-aws`、`token-gitlab`、`token-google`、`token-jwt` | 七类令牌的前缀、字符范围和长度 |
| `orca-pairing` | 设备配对链接 |
| `assignment` | 两条英文赋值规则，共用一个类别 |
| `assignment-zh` | 中文口令和密钥赋值 |
| `url-credential` | 链接中带有用户和口令的形式 |

`RedactFindings` 复现原版分类。`RedactSensitive` 同时保留现有的文本附件和助手屏幕检查。`RedactAttachment` 额外遵守出件文件规则。它们只按特征判断，不校验凭证有效性，也不扫描 PDF、图片、压缩包或 Office 文件内的正文。存在误报和漏报的可能。

## 验证

运行 `go test -count=1 -run '^(TestBridgeRedact|TestOutboundAssignment|TestFileGuardDeep)' ./wxbridge`。

持久会话对输入先做敏感内容检查，命中会直接拒绝整个请求。请在不写盘的 `-offline-zones` 使用合成诊断样本。助手原文、清洗后的答复、普通直接答复和新出件的文本附件也检查这些规则。历史记录含新增命中项时，恢复可被拒绝，原目录保持不变。

独立验收提取留存的 `findings`、`is_safe` 和 `check_outbound` 等函数，用合成标记对照 Go 单项接口、批次统计与三区的 `diagnose` 事件。测试检查了不写历史和不启动站点的约束。

1,344 条文字和 141 个附件的分类全部一致。比较最终决定时，1,340 项完全一致，另有 131 条文字和 14 个附件被现有保护额外暂缓。原版拦截的 675 项全部被保留。未连接真实通信服务，未验证真实凭证或实际发送。
