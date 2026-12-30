# 微信里按名称选择助手

从仓库根目录运行 `python scripts/assistant_alias.py`。示例使用临时目录和合成消息。一个私聊里的两个助手分别接收附件，同一台算力站负责文件校验和打包。重启后核对结果去向、ZIP 成员和文件内容。预期 75 次交互，两个外层会话。

## 微信里看到什么

| 操作 | 预期结果 |
|---|---|
| `/列表` | 列出 Writer 和 Analyst，标出当前选择 |
| 给 Writer 发文件和说明 | Claude 处理说明，附件路径保留开头的 `@`。助手要求算力站校验 SHA-256 |
| `/新 analyst` | 选中 Analyst，保留配置中的拼写。也可用 `@Analyst 正文` 指定目标 |
| `/模型 Luna ultra` | Analyst 使用 Codex 的强度规则。相同参数用于 Writer 时会被拒绝 |
| 再发两份文件 | Analyst 查阅固定任务清单并发起 ZIP 打包。转发给 Codex 的附件路径去掉 `@` |
| 关闭后重新启动 | 回复分别带有 `[Writer]` 和 `[Analyst]`。原私聊主动领取附件。已接收的两个请求恢复时不重发 |

示例还验证 `/切换` 被识别为未知命令。正在处理或排队的目标不能中途切换模型。

## 配置和消息归属

以下配置供[离线连接观察](BRIDGE-CONNECTION.md)的 `tick.connection.config` 使用。更改运行中的配置时要在连接观察上提供 `restart: true`，使桥重新读取设置。

```json
{
  "worktree": "name:全局",
  "defaultTarget": "Writer",
  "outAuto": false,
  "targets": {
    "Writer": {"environment": "ws01", "agent": "claude", "worktree": "branch:写作"},
    "Analyst": {"environment": "ws01", "agent": "codex"}
  }
}
```

- `Writer` 和 `Analyst` 是队列名称。通信区的 `agent` 字段沿用这些名称。实际助手由 `choice.agent` 标明。两条线程分别为 `ext-Writer` 和 `ext-Analyst`，各自保存终端句柄和请求编号。
- 显式表仅用于私聊槽位 1。先看名单指定的助手是否与目标同名，再选有效的 `defaultTarget`、`claude` 或声明顺序中的第一项。默认选择不变且上次选择仍有效时，重新连接沿用上次选择。其他私聊和群聊继续使用按槽位编号生成的目标。
- 在显式表中省略 `agent`，原版按 Claude 处理提交时的附件路径，名称为 `codex` 也一样。希望使用 Codex 时请写明 `"agent": "codex"`。自动发现的内置目标已有各自的助手类型。
- `own` 可使用单项目录或继承全局目录。工作目录、实际助手或终端归属发生变化时，未收完的请求受原绑定保护。恢复正确配置后可继续领取。
- [原生目录](NATIVE-TARGETS.md)在主槽位使用 `queue/Writer.json` 等文件名。恢复已提交请求时核验队列、线程、工作树和实际助手。已导入的回执仍需匹配本次导入的 `origin`。

## 已有终端

`mode` 为 `attach` 时，`terminal` 指定标题中的文字，省略时取目标名称。比较不区分大小写。只允许当前工作区内已由相同联系人、相同会话持有的离线测试终端，须唯一匹配。找不到、标题歧义或属于其他会话时返回 `no-terminal`，不会创建新终端。显式工作树参与匹配，省略时不继承全局目录。可以迁移未绑定的配置。已有终端句柄不能通过导入获得访问权。

## 对照范围

[连接测试](BRIDGE-CONNECTION.md)核对 41 组、729 次事件。目标表与目录迁移另测 77 项，包括 26 组有效配置、27 组原版拒绝、20 组离线限制及 4 组已绑定请求检查。46 条转发正文与留存客户端的处理结果一致，包含 6 条缺省助手类型的消息。

目标名以英文字母开头，最多 32 个字母、数字和连字符。离线入口拒绝大小写冲突、编号槽位冲突、设备保留名、跨工作区配置、自定义启动程序和非标准标题。外部 CLI 仍只使用[标准目标](ORCA-TARGETS.md)。这些检查没有登录真实微信或打开真实终端。

[黑盒示例](../scripts/assistant_alias.py) · [配置解析](../orca/chat_targets.go) · [会话校验](../cmd/station/zones_chat_target.go) · [终端回归](../cmd/station/zones_chat_target_test.go) · [冷导入回归](../cmd/station/zones_native_alias_test.go)
