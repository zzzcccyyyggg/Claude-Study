# 工作区访问预览与文件登记

面板的「详情 → 访问预览」只展示当前测试记录。`preview: true` 表示不会建立连接。端口来自工作区编号、分配和迁移记录。没有创建远程桌面、读写本机账户或生成可执行脚本。

| 入口 | 模型实际检查 | 本地结果 |
|---|---|---|
| GET `W/tunnel` | 编号合法且记录存在 | 工作区当前端口 |
| GET `W/rdp-tunnel`、`W/novnc-tunnel` | 额外要求准备版本至少为 1 | 对应编号的桌面端口 |
| GET `/api/client-script` | 默认 `ps1`，可选 `?kind=cmd`、`?kind=pl`、`?kind=command` | 文件名、种类和当前端口组 |
| GET `/api/server-address` | 不读取宿主配置 | 仅返回地址已隐藏的预览标记 |
| POST `W/rdp-password` | 记录未拆除，按准备情况推断可用性 | `available` 和 `inferred`，不含口令 |

`W` 的写法见[面板请求表](PANEL.md)。前五个查询不调用管理命令。客户端预览不提供附件。桌面准备完成和桌面服务正在运行是两种不同的状态，预览中的端口也不能证明服务在线。命令层 `rdp-password` 还允许单独提供 `observed`，取值限 `available`、`missing`、`not-ours`、`unreadable` 和 `format`。后三种异常和缺失均得到步骤错误，查询本身不进入会话历史。

## 查看两类文件登记

运行 `go run ./cmd/station -offline-zones`，依次输入以下内容。预置的 `ws02` 已有文件互传授权。

```jsonl
{"op":"admin","admin":{"argv":["set-sshkey","ws01"],"payload":{"fixture":1}}}
{"op":"admin","admin":{"argv":["set-sshkey","ws01"],"payload":{"fixture":2}}}
{"op":"admin","admin":{"argv":["clear-sshkey","ws01"],"payload":{"fixture":1}}}
{"op":"admin","admin":{"argv":["clear-sshkey","ws01"]}}
{"op":"admin","admin":{"argv":["files-info","ws01"]}}
```

登记总数依次为 2、3、2、1。最后的 `files.keys` 保留 `xfer-ws02`。手动登记只接收 1 至 99 的整数编号，重复登记将该项移到末尾。每个分区总计最多 5 项，通信区的互传授权也占名额。重登已有项不另占名额。按编号或一次清空时只影响手动部分。拆除后新分配的相同编号不会继承旧授权。

依据留存的 `files.py`、`homefile.py`、`cli.py` 及面板路由，按静态分支独立构造预期，未执行真实的登记、口令读取或连接。详见[状态实现](../workspace/access_state.go)、[本机接口与恢复测试](../cmd/station/zones_access_test.go)和[文件通道](FILES.md)。
