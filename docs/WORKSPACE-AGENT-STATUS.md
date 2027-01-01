# 从工作区副本检查智能体安装状态

遇到安装记录正常、升级后命令却不可用的情况，可对**本地合成副本**运行 `workspace-ctl --offline-root ABS -- status ws01`。`ABS` 为副本根目录的绝对路径。查询不会执行智能体、安装脚本或版本检查命令。

## 读懂结果

`data.scope` 仍为 `offline-record-only`。没有配置样本时，[原有 14 个记录字段](WORKSPACE-RECORD-STATUS.md)和范围标记保持原样。副本中另有可读的 `usr/local/lib/workspace-mgr/setup/agents.conf` 时，`data` 增加两项。

- `agents` 仅列出配置有效的智能体。`ok` 表示命令文件通过静态检查，`broken` 表示命令或安装痕迹存在但未通过检查，`absent` 表示没有安装痕迹。`version` 未确认时为 `null`。`checkedAt` 是副本记录的检查时间，单位为 Unix 秒。`latest` 是当时缓存的版本，不能说明今天可用的版本。
- `agentsBroken` 只列出 `broken` 的 ID。它和上一次安装时记录的 `setupMissing` 分开，后者不会因这次检查改变。

有配置但无有效条目，或工作区家目录不可读取时，两项均为 `[]`。通信区、`setupVersion < 1` 的工作区和已拆除的 `destroyed` 记录也返回两个空数组。停机、失败及拆除中的工作区仍按文件判断。

## 最小复测

准备独立临时目录，以下路径全部相对该目录。可以用已编译的 `workspace-ctl` 对该目录运行上面的命令。无需安装任何智能体。

1. 将以下一行保存为 `var/lib/workspace-ctl/state.json`。

   ```json
   {"version":1,"workspaces":{"ws01":{"state":"stopped","port":6768,"user":"fixture7","setupVersion":1,"createdAt":"2026-11-11T08:00:00Z","updatedAt":"2026-11-11T08:00:00Z"}}}
   ```

2. 在 `usr/local/lib/workspace-mgr/setup/agents.conf` 写入三行合成配置。

   ```text
   grok|grok|1|grok|ignored
   codex|@a/codex|1|example|ignored
   claude|claude|1|cl|ignored
   ```

3. 在 `home/fixture7/.npm-global/bin/` 中创建普通文件 `example` 和 `cl`，各写入一个字节。在 Unix 合成树中将它们标为可执行。把 `{"version":"1.2.3"}` 写入 `home/fixture7/.npm-global/lib/node_modules/@a/codex/package.json`。把 `{"checkedAt":123,"latest":{"grok":"5.4.3","claude":"3.2.1"}}` 写入 `home/fixture7/.config/workspace/agent-versions.json`。
4. 查询 `status ws01`。预期新增字段如下。

   ```json
   {
     "agents": [
       {"id":"codex","state":"ok","version":"1.2.3","checkedAt":123},
       {"id":"claude","state":"broken","version":null,"checkedAt":123,"latest":"3.2.1"},
       {"id":"grok","state":"absent","version":null,"checkedAt":123,"latest":"5.4.3"}
     ],
     "agentsBroken": ["claude"]
   }
   ```

5. 把 `cl` 扩充至 4096 字节并保留原文件权限，重新查询。`claude` 变为 `ok`，`agentsBroken` 变为 `[]`。移走配置样本后查询，两个可选字段消失。清单和索引始终无需改写。

可从仓库根目录运行 `go test -count=1 ./workspace -run '^Test(InspectAgentTree|OfflineRootRecordStatus)'`。这些测试只构建临时样本，Unix 专项会在 Windows 跳过。

## 与留存原文对照

运行 `python -B scripts/workspace_agent_status_compare.py --json`。[对照脚本](../scripts/workspace_agent_status_compare.py) 禁用 Go 下载，在临时目录编译本仓库的 `workspace-ctl`。每次查询都启动独立进程，并对比完整 JSON 及查询前后的文件内容、路径和修改时间。

| 查询范围 | 本组合成样本的结果 |
| --- | --- |
| 22 次原文对照 | 逐项核对 76 条智能体记录，含 40 条 `ok`、13 条 `broken`、23 条 `absent`。损坏名单对应 13 个 ID。41 条带有效 `version`，56 条带 `checkedAt`，34 条带 `latest`。 |
| 3 次离线边界查询 | 配置缺失、UTF-8 无效、超过 64 KiB 时验证两个可选字段均省略。这一约定只适用于离线副本。 |

记录数按每次查询累加，包含重开、修复和不同生命周期下的重复观察。脚本核对归档摘要后，仅选取配置和判断所需的 AST 节点，包括 `entries`、`checked`、`inspect`、`agents_of` 和 `status_of`。原文仅接收合成数据，文件操作全部由内存中的目录和字节实现，用户名取自测试记录，UID 与执行位由样本设定。未导入整份原版模块，也未运行任何智能体。该对照覆盖筛选、大小、版本、缓存及损坏判定。真实文件系统的链接和 Unix 权限处理由独立 Go 用例覆盖。

## 原版依据与离线边界

| 留存源码 | 可从普通副本复核的规则 |
| --- | --- |
| [lifecycle.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/lifecycle.py) 643–645、679、695–700 行 | 一次检查生成两个数组，记录中的安装结果另行保留。 |
| [config.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/config.py) 5、67、73、319 行与 [agents.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/agents.py) 38–55、68–85、343–362 行 | 使用首个格式正确的五列定义。输出顺序为 codex、claude、grok、deepseek、antigravity。留存的 [agents.conf](../recovered/original-deployment/usr/local/lib/workspace-mgr/setup/agents.conf) 只有其中四项启用。显式配置 deepseek 只增加查询信息，维护操作仍限原来的四项。 |
| [agents.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/agents.py) 115–190、216–230、276–331 行 | npm 命令需至少 1 字节，claude 需要 4096 字节，原生命令 antigravity 在 `.local/bin` 下需至少 1 MiB。检查升级中断留下的同级 `.<包名>-<8位字母数字>` 目录，包括带作用域的包。 |
| [agents.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/agents.py) 194–213、234–273、298–330 行 | 包版本文件上限 64 KiB，版本缓存上限 16 KiB。损坏包也可显示有效版本。`0 < checkedAt < 2^40` 才显示检查时间与可用的 `latest`。原生命令的大小和整秒修改时间须匹配缓存才能显示已安装版本。 |

副本中的路径始终由固定相对路径和清单核准的用户名组成。只用 `home/<user>`，忽略清单自带的 `home`。Unix 用副本家目录的 UID 与文件元数据核对，npm 命令末级允许最多四跳受限相对链接，目标必须留在 `.npm-global/lib/node_modules`。Windows 不验证 Unix 属主或执行位，沿用普通文件的合成判定，拒绝重解析点。各平台均拒绝目录链接和硬链接文件。配置额外限制为有效 UTF-8、最多 64 KiB，缺失或不可信时省略两个可选字段。

查询不读取真实系统账号、不请求服务、不写锁、不改变配对或安装记录。标准导出不保证包含这些附加样本，带索引的副本仍由站端负责校验。以上检查只能说明副本里的文件状态，不能证明程序能启动或服务在线。
