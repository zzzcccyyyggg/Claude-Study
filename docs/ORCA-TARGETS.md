# 按联系人和助手选择工作树

[多目录联调脚本](../scripts/orca_targets.py) · [目标解析](../orca/target_config.go) · [启动和查询](../cmd/station/zones_targets.go) · [单目录规则](ORCA-WORKTREE.md) · [子进程边界](ORCA-PROCESS.md)

## 运行示例

在 Windows 或 Linux 的仓库根目录执行以下命令。需要 Python 3.10 及以上版本和 Go 1.26 及以上版本，`go` 应在 `PATH` 中。

```sh
python scripts/orca_targets.py
```

脚本离线构建站端和[测试程序](../scripts/testdata/orca/main.go)，在临时目录创建配置、合成会话和附件。测试程序只记录选择器及终端状态，不会访问选择器指向的目录。答复由本地程序按固定规则生成，ZIP 由本地算力站实际打包。示例不会连接真实微信、Orca 或模型服务。

**只向 `-zones-orca` 提供可信的本地测试程序。** 站端会实际启动指定的子进程。更换为真实客户端可能创建或关闭终端、读取屏幕、发送输入。选择目录不能授予工作区权限，也不能代替对用户身份和目录访问权的核验。

## 启动时提供配置

以下是参数格式。`-target-config` 与单目录选项 `-worktree` 互斥。可同时指定 `-target-home`。

```text
station -zones-orca <测试程序绝对路径> [-target-home /home/demoacct] -target-config <配置文件绝对路径>
```

配置文件使用 UTF-8 JSON。提供规范的本地绝对路径，使用普通文件，大小为 1 到 65536 字节。文件和父目录都应避开符号链接。站端在启动时读取一次，聊天正文、事件字段和助手回执均无法重写本次启动的目录选择。示例使用以下合成配置。

```json
{
  "worktree": "branch:global/演示",
  "targets": {
    "claude": {"environment": "ws01", "worktree": "name:Claude 资料"},
    "codex": {"environment": "ws01"}
  }
}
```

在预置的 `ws02` 通信区与 `ws01` 工作区中，显式 `targets` 仅配置首个私聊槽位。该槽位的各助手优先使用自身的 `worktree`，缺省时继承顶层 `worktree`。其他私聊槽位和群聊各自创建终端，按全局工作树、目标家目录、工作区编号的顺序选目录。调整名单顺序会保留已有槽位。

| 当前目标 | 线程编号 | 查询返回的 `worktree` | `source` |
|---|---|---|---|
| 首位私聊 Claude | `ext-claude` | `name:Claude 资料` | `target` |
| 首位私聊 Codex | `ext-codex` | `branch:global/演示` | `worktree` |
| 首个群的 Codex | `ext-codex-g1` | `branch:global/演示` | `worktree` |
| 后续加入的第二位私聊 Claude | `ext-claude-2` | `branch:global/演示` | `worktree` |

启用配置文件后，按当前名单中实际存在的线程编号查询。下面的一行事件会返回 `action=assistant-status`、`mode=target`、`workspace=ws01` 和表中的三个相关字段，不会创建终端。省略编号、查询已移除的联系人或群聊时返回 `error`。

```json
{"op":"assistant-status","mode":"target","id":"ext-claude"}
```

## 目录缺失与权限边界

- **显式私聊项缺目录。** 从示例中同时去掉两处 `worktree`，保留 `targets`。首位私聊查询和助手派发均返回 `error`，即使提供了 `-target-home` 也不会调用测试端。通信区仍可先入队并给出早期回执，这条回执不能证明终端已收到请求。示例使用 `/停` 清理未发出的私聊请求。
- **群聊仍有默认目录。** 在上面的缺目录场景中，群聊传入 `-target-home /home/demoacct` 时得到 `path:/home/demoacct` 和 `target-home`。省略该参数时得到 `path:/home/ws01` 和 `workspace`。省略整个 `targets` 表时，自动选择的私聊也按默认目录规则处理。
- **仅支持同一已授权环境和默认标题。** 显式项目使用 `environment=ws01`，支持 `claude` 和 `codex`，采用 `own` 模式。不能指定 `attach`、任意命令、其他工作区或自定义标题。提供的配置不会增加联系人，也不会使已撤销的目标恢复访问。

## 如何核对结果

脚本有 3 个有效站端会话，共 165 次事件交互和 69 次独立测试 CLI 调用。另有 12 组错误配置在启动阶段被拒绝，覆盖缺失及相对路径、损坏或超大 JSON、重复键、选项冲突、非法选择器和越界目标。

1. 私聊 Codex 连续两轮复用同一终端。第二轮附件由测试端请求打包，重复交接被拒绝。原私聊领取 ZIP 后逐字节核对解包内容，群聊冒领和重复领取均失败。
2. 在同一会话中，群聊和私聊 Claude 取得独立终端。`/模型 TRIAL-1 HIGH` 只关闭首位私聊 Claude 的旧终端。新终端保留原选择器，Codex 私聊和群聊继续使用原句柄。随后加入第二位私聊，换序后核对目录、模型和投递对象，移除后核对查询与发送均被拒绝。
3. 其余两个会话分别检查显式私聊缺少目录时的处理，以及群聊用家目录和工作区编号完成回复。每组结束时核对配置原文及临时目录清理结果。
