# Orca 助手的工作树选择

[联调示例](../scripts/orca_worktree.py) · [启动参数](../cmd/station/zones_worktree.go) · [选择器规则](../orca/worktree.go) · [子进程与权限](ORCA-PROCESS.md)

## 运行本地示例

在 Windows 或 Linux 的仓库根目录运行以下命令。需要 Python 3.10 及以上版本，Go 1.26 及以上版本，`go` 可从 `PATH` 找到。

```sh
python scripts/orca_worktree.py
```

脚本离线构建站端和[测试程序](../scripts/testdata/orca/main.go)，每种配置使用独立的临时目录。测试程序只保存合成标识和回合状态，所有工作树路径都作为字符串处理。它不会访问这些目录、创建系统账号、打开真实终端或连接微信及模型服务。

**启动参数只应指向可信的本地测试程序。** 使用真正的 Orca 客户端可能创建或关闭终端、读屏和发送输入。示例没有验证真实 Orca 的路径解析、账号权限或宿主机隔离。工作树选择器无法授予工作区访问权，也不能把已有权限转给其他配属。

## 启动时选择工作树

本页介绍为整个启动配属设置同一工作树的用法。需要按助手分别设置时，请使用[目标表配置](ORCA-TARGETS.md)。两种入口中，`-target-config` 与 `-worktree` 互斥。用目标表启动时，查询工作目录需带现有线程的 `id`，例如 `ext-codex`。

以下是站端入口的参数格式。首个位置参数是可信测试程序的绝对路径。方括号内的选项可省略，每个选项最多出现一次。

```text
station -zones-orca <测试程序绝对路径> [-target-home /home/demoacct] [-worktree <选择器>]
```

在预置的 `ws02` 通信区和 `ws01` 工作区中，显式 `-worktree` 优先。省略它时使用目标工作区的家目录。省略两个选项时按工作区编号确定默认目录。

| 启动选项 | 查询返回的 `worktree` | `source` |
|---|---|---|
| 无 | `path:/home/ws01` | `workspace` |
| `-target-home /home/ws01` | `path:/home/ws01` | `workspace` |
| `-target-home /home/demoacct` | `path:/home/demoacct` | `target-home` |
| `-worktree path:/demo/资料/Build_1.2+check` | `path:/demo/资料/Build_1.2+check` | `worktree` |
| `-worktree "name:Demo Tree"` | `name:Demo Tree` | `worktree` |
| `-worktree branch:feature/演示-2` | `branch:feature/演示-2` | `worktree` |
| `-target-home /home/demoacct -worktree "name:中文 示例"` | `name:中文 示例` | `worktree` |

- `-target-home` 必须是 `/home/用户名`。用户名限 2 至 16 个字符，以小写英文字母开头，后续可用小写英文字母、数字、下划线和连字符。系统账号和保留名受[工作区规则](../workspace/manager.go)限制。显式传入空值或错误形式会在启动阶段失败。
- `path:/` 后接 1 至 200 个字符。`name:` 和 `branch:` 后接 1 至 80 个字符，长度按 Unicode 码点计算。三者允许字母、数字、下划线、点、`@`、加号和连字符。`path:`、`branch:` 还允许斜线，`name:` 还允许普通空格。含空格时要将整个选择器作为一个参数传递。
- 这里校验选择器的文字格式。合法输入也不保证目录或分支真实存在。`path:` 使用正斜线，站端保留原文，不按运行站端的操作系统转换路径。

## 面板创建的工作区

例如隔离区编号为 `ws01`，工作账号为 `dev_lab`，通信账号为 `link_lab`。管理器会给通信区写入 `target-home` 控制内容 `/home/dev_lab`。模拟终端按同一份工作账号生成选择器 `path:/home/dev_lab`。切换到另一配属后重新取值。导出再导入、备份还原或进程重启后，恢复已提交的回合不重复发送正文。

[读取规则](../orca/worktree.go)支持用控制文件的原始内容做独立对照。文件缺失或内容无效时按工作区编号回退。站端启动选项由操作员明确填写，遇到无效选项则拒绝启动。导入主机时仍核对控制文件与已分配账号是否一致。选择器不会写入聊天队列。

## 查询和核对终端

在当前通信区已获授权、桥处于自动模式时，向站端逐行写入以下 JSON。查询不会创建终端。

```json
{"op":"assistant-status","mode":"target"}
```

使用 `-target-home /home/demoacct` 时的示例响应如下。

```json
{"action":"assistant-status","mode":"target","workspace":"ws01","worktree":"path:/home/demoacct","source":"target-home"}
```

显式选择器只从启动参数进入本次会话。消息、助手观察、状态查询中额外传入设置字段会被拒绝。普通聊天正文里出现 `-worktree` 仅作为文字传递。要更换选择器，需要重新启动站端。

每组会话包含三轮私聊。第一轮确认创建参数，第二轮复用相同句柄。随后显式发送 `/模型 TRIAL-1 HIGH`，站端先列出终端并核对原句柄再关闭，第三轮用原选择器和新模型设置创建终端。示例核对测试程序实际收到的 `--worktree` 和 `--command`，并确认原终端关闭。所有命令文字仅由测试程序解析和记录。

自管终端按工作区列出，创建时才传入工作树选择器。测试端对 `path:` 返回去掉前缀的路径，对 `name:` 和 `branch:` 统一返回合成路径 `/home/ws01/fixture-checkout`。站端会核对会话归属、标题和已绑定的句柄。显式路径需要与列表中的路径一致。名称或分支在首次观察到有效的非空物理路径后，后续核对必须保持一致。

本例共验证 7 个有效会话、287 次交互、154 次由站端发起的测试 CLI 调用。另有 7 次独立列表核对和 14 组无效启动参数，均不计入有效会话次数。脚本返回交互数和有效会话数，退出时清理临时目录。
