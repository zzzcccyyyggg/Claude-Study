# 等待二号站打包后再显式取件

[助手工具](ASSISTANT-PC.md) · [站点选择](ASSISTANT-STATIONS.md) · [已取回成果的交接](ASSISTANT-HANDOFF.md)

在仓库根目录运行 `python -B scripts/assistant_deferred.py`。需要 Python 3.10 及以上、Go 1.26 及以上和本地依赖。[脚本](../scripts/assistant_deferred.py)共 **75 次交互、4 个外层会话**，含 72 次会话操作和 3 次目录操作。脚本使用临时目录、合成私聊和两个小附件，实际启动本机站端进程。无需登录微信或连接外部电脑。

## 先收路径，再取字节

原版客户端的固定任务用 `pc wait` 查询状态和结果摘要，下载文件另用 `pc get`。本地离线助手为后台任务的等待事件增加了可选字段 `pc.defer_get`。它只写在助手工具事件里，微信消息正文和 `pc` 命令行都不需要添加这个字段。

脚本用两份独立会话比较相同附件的两种取件方式。

| 打包和取件步骤 | 请求与结果 |
|---|---|
| 提交 | 多站模式下保持一号为默认站，用 `pc --站 2 run ZIP打包 … --bg` 交给二号站。返回的 `job` 是站端任务编号。 |
| 等待，省略 `defer_get` | 沿用自动取件。小 ZIP 的 `requests` 先有一次或多次 `wait`，最后有一次 `get`。 |
| 等待，设置 `defer_get=true` | `requests` 只有 `wait`。本例返回 `action=completed`、`state=done`，`result` 和 `path` 都是二号站上的成果路径。工作区还没有 ZIP 字节。 |
| 显式取件 | 对二号站发起 `get`。本例收到 `action=pc-get`、文件名、大小、SHA-256 和新的 `result` 答复。此时工作区已核验 ZIP，可以交给助手收尾。 |

下面两条是分步取件的合成事件。请把示意值替换为当前助手回合的回执字段，第二条的来源路径直接取第一条返回的 `path`。如当前回合有导入标记，两条请求还需携带本次的 `pc.origin`。

```jsonl
{"op":"assistant-pc","id":"请求编号","pc":{"thread":"ext-codex","handle":"终端句柄","argv":["pc","wait","任务编号"],"defer_get":true}}
{"op":"assistant-pc","id":"请求编号","pc":{"thread":"ext-codex","handle":"终端句柄","argv":["pc","--站","2","get","成果/packed-任务编号.zip","data/transfer/out/"]}}
```

## 交接与领取

1. 等待成功后，查询 `{"op":"assistant-status","mode":"collect"}`。原助手仍为 `next=wait`，`pending_get` 给出二号站路径，`has_result=false`、`can_compute=false`。此时无法直接用 `use_result` 交付。脚本用独立的临时副本核验普通目录导出被拒绝，让原进程继续保管站端文件。
2. 显式取件要选择受理任务的二号站并给出目标。按默认一号站取件、来源不符、漏写目标、写入入件目录或文件权限被撤销都会失败。取件成功后，同一回合不能再取第二次。
3. 脚本导出不含 `study/session.bin` 的普通主机目录，核对文件长度、摘要和两个 ZIP 成员，导入新管理进程后清理原会话与中转目录。新进程用本次的 `origin` 收取已有答复，不再启动算力站。
4. 另一位已登记联系人不能领取或代为确认。原私聊通过 `/取` 收到的 ZIP 与交接目录逐字节一致。重启后不能再次确认原回执或重复领取文件。

本例验证普通后台 ZIP 打包。站端路径本身不能重新创建文件，原站仍可用时应先完成 `get`，再迁移这份结果。

## 等待回执与适用范围

成功的等待回执含 `exit_code`、`stdout`、`path` 和 `result`。后两个字段都是站端路径。`stdout` 合并连续相同的状态，显示完成时的路径与大小。查询任务可带列名和预览。取得文件后才会生成可用于 `use_result` 的文件摘要。

此选项用于私聊回合中按固定任务生成单个文件的后台作业。目标需明确指向 `data/transfer/out/` 或其中一个同扩展名的新文件。改名后，离线索引的 `source` 保留原站端文件名。已有出件不会被覆盖。解包目录使用[按成员取件](ASSISTANT-FOLDER.md)，[批量图片](ASSISTANT-IMAGE-BATCH.md)仍由各自等待回执收集。

保留 `pending_get` 的历史只能说明原站已报告路径。冷启动没有原站的临时文件区，拒绝下载。迁移前应当先取件。已取件的历史可用记录中的内容恢复，无需联系站端。旧会话里的等待仍按原有自动取件方式重放。

## 与留存客户端对照

在单站小文件测试中，用本机生成的成果路径、任务回执和字节驱动留存客户端函数。六个场景包括 ZIP 保留原名和改名、表格转 Excel、图片改尺寸、转格式和裁剪。共核对 102 项，覆盖等待输出末三行、退出码、取件输出、文件内容和迁移。比较取件显示时去掉了合成工作目录前缀。此结果不涵盖原版所有输出行、所有任务或跨设备恢复。

公开测试分别覆盖[站端读写](../cmd/station/zones_deferred_worker_test.go)、[历史与交付](../cmd/station/zones_deferred_handoff_test.go)、[任务摘要](../cmd/station/zones_deferred_summary_test.go)。
