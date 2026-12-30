# 迁移两个助手各自的工作目录

[运行脚本](../scripts/native_targets.py) · [通信区目录](BRIDGE-FILES.md) · [整机目录](HOST-FILES.md) · [目标选择](BRIDGE-CONNECTION.md) · [算力站任务](ASSISTANT-PC.md)

在仓库根目录运行 `python scripts/native_targets.py`。需要 Go 1.26+ 和 Python 3.10+。正常完成时有 98 次交互、8 个外层会话。所有文件和联系人都由脚本生成。

## 一次迁移如何验证

1. 同一私聊先后给 Claude 发送一个待校验文件，给 Codex 发送两份待打包文件。两个助手都已接单，还没有提交算力站作业。
2. 分别导出通信区目录和不带历史的整机目录，检查两个 `sent` 队首。随后删除临时的源会话，只用导出文件恢复。
3. 将同一份通信区目录另行导入一次。两个实例中的请求号、终端句柄可能相同。交叉使用另一个实例的 `origin` 或不给 `origin` 都不能启动任务。
4. 在两种恢复路径下各自使用本次导入取得的回执，执行文件校验和 ZIP 打包。重启后收取结果，验证任务数为二，助手没有重发。私聊用 `/取` 领取 ZIP，逐文件核对名称和字节。再次重启，确认没有待收答复或待发通知。

## 哪些设置会保留

下面是脚本中的合成配置。`contact` 由导出时的名单补入。

```json
{
  "quote": "inline",
  "outAuto": false,
  "worktree": "name:公共资料",
  "targets": {
    "claude": {"environment": "ws01", "mode": "own", "worktree": "branch:核对"},
    "codex": {"environment": "ws01", "agent": "codex", "mode": "own", "worktree": "name:打包"}
  }
}
```

| 会话 | 此例使用的工作树 | 目录来源 |
|---|---|---|
| 私聊槽位 1 的 Claude | `branch:核对` | 显式目标 |
| 私聊槽位 1 的 Codex | `name:打包` | 显式目标 |
| 其他私聊和群聊 | `name:公共资料` | 全局设置 |

名单换序不改变[已分配的槽位](PEER-SLOTS.md)。如果槽位 1 的表中只有 Codex，原名单偏好 Claude，此时 `route.json` 的有效默认值为 `codex`。若两个助手都可用，优先采用名单偏好。保存的默认值仍然有效时可以恢复上次选择。显式目标缺少工作树且无全局设置时，保留缺项，不能在其他目录代为启动。

- `.wxbridge/config.json` 写入已生效的 `worktree`、`targets` 和有效的 `defaultTarget`。后来的配置尚未重载时不会覆盖它们。允许同一工作区的[自定义目标](ASSISTANT-ALIAS.md)。`own` 可恢复已提交回执。`attach` 只迁移配置和未绑定的队列，不能导入已有终端的句柄。拒绝跨工作区与自定义启动命令。目录选择器仅用于离线匹配。
- 导出时，额外的目录绑定保存在 `snapshot.json` 的 `tasks` 内。整机迁移时对应 `study/bridges/<通信区编号>.json`。原队列字段不变。缺少索引的原生目录按当前名单和目标重新校验，无法追溯之前是否改过目录。文件摘要只用来检查一致性。
- 恢复后，修改正在等待结果的终端目录会返回 `bad-targets`。恢复原配置，先收完该请求再切换。切换不会授予已撤销的访问权。
- 断开连接时不生成普通目录。完整备份可以按事件历史恢复，旧版中仅靠历史保存的自定义目标仍可读。普通目录不会迁移探测计时器、外部助手进程、操作系统账户或真实微信登录状态。

[实现](../cmd/station/zones_native_connection.go) · [配置与兼容性测试](../cmd/station/zones_native_connection_test.go) · [已验证范围](ZONE-COVERAGE.md)
