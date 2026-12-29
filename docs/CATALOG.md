# 来源目录与工作区引用

[SourceCatalog](../workspace/catalog.go) 只管理模拟名称、编号、组成员、版本、可用性、用量和时间。`manual`、`file`、`subscription` 是目录分类。所有数据由调用方显式提供，演示不会读取文件内容、下载订阅、探测地址、安装组件、更改系统设置或建立连接。请求里不能放真实地址、链接、账号、密钥、配置或订阅原文。

## 一次离线预览

零值目录立即可用，时间用 Unix 秒表示。`Apply` 的最后一个参数是当前工作区记录，调用方可传 `manager.List()`。面板只读列表用 `GET /api/mihomo`，修改用 `POST /api/mihomo/动作`。面板提交修改前，先发送 `dryRun: true`，再把预览返回的 64 位十六进制 `check` 带回相同的请求并移除 `dryRun`。下面的示例直接调用 Go 方法。

```go
var c workspace.SourceCatalog
rows := []workspace.Record{{ID: "ws01", State: "running"}}
now := int64(1_700_000_000)
preview, err := c.Apply("add", []byte(`{"kind":"manual","name":"示例甲","dryRun":true}`), now, rows)
if err != nil { return err }
body, err := json.Marshal(map[string]any{
    "kind": "manual", "name": "示例甲", "check": preview.(map[string]any)["check"],
})
if err != nil { return err }
if _, err = c.Apply("add", body, now, rows); err != nil { return err }
if err = c.SetReference("ws01", "follow", nil, now); err != nil { return err }
_, err = c.Apply("default", []byte(`{"source":"s1","name":"示例甲"}`), now, rows)
if err != nil { return err }
fmt.Println(c.Reference("ws01", now).Effective.Name)
```

## 输入和状态变化

| 动作 | 合成输入及行为 |
| --- | --- |
| `list` | 空输入或 `{}`。按编号返回来源、默认项、工作区引用、未纳管列表及供比较的 `installCheck`。组件字段固定为未安装，不读取本机。 |
| `add` | `manual` 根据名称创建一项，可设 `version` 和 `available`。另两类提供完整 `nodes`，可带 `groups`。来源编号从 `s1` 递增，删除后不复用。 |
| `update` | 给出 `id`，可改名或整体替换节点和组。手动项改名会同步默认、固定和其他来源的 `via` 引用。对已撤权来源，只有显式更新整份元数据才能解除撤权。 |
| `refresh` | 仅处理 `subscription` 分类，提供 `id` 及新节点和组，或 `error` 模拟失败。失败保留旧节点，更新 `lastTry` 和 `lastError`。按原流程，失败即使在预览时也会登记，`revoked` 立即使引用无效。成功刷新不会解除撤权，也不会覆盖已到期的截止时间。 |
| `default` | `source` 和 `name` 选择节点或组，`clear: true` 清空选择。预览区分跟随、固定、停用和未纳管工作区。 |
| `remove` | `id` 指定来源。有引用时只列出 `refs` 与 `affected`。显式提供 `block: true` 可移除来源，清空对应默认项，停用相关固定引用，让依赖它的来源报告 `via`。 |
| `test` | `source`、`name` 加模拟延时 `delay`，单位毫秒。范围 0 至 12000 且有可用成员才返回成功。没有输入观测时不会推测成功。 |
| `reconcile` | 空输入查看 `due`。间隔为零则跳过，每次只接受最早到期项的模拟刷新结果。不会触发系统巡检。 |
| `verify`、`ready` | 用 `id`、当前有效引用及 `verified: true` 或 `ready: true` 校验显式提供的观测。管理命令由工作区编号填入 `id`。结果仅表示模拟状态。 |

下面是一份可供 `add` 使用的元数据，`interval` 单位为小时，默认 24，范围 0 至 168。

```json
{"kind":"subscription","name":"演示二","interval":12,
 "nodes":[{"name":"甲","version":1},{"name":"乙","available":false}],
 "groups":[{"name":"示例组","members":["甲","乙"]}],
 "info":{"upload":1,"download":2,"total":30,"expire":1800000000}}
```

单个目录最多 32 个来源。每个来源最多 2000 个节点、256 个组，单个选项展开后最多 512 个不同节点。为限定离线输入，名称只接收字母、数字、空格、括号、下划线和短横线等有限字符，并拒绝敏感标记。重名、未知成员和成环的整份快照会被拒绝。`check` 根据模拟预览和相关状态确定，便于离线回放，不能与部署环境的校验值互换。

`SetReference` 支持 `follow`、`pinned`、`blocked`。`pinned` 需要 `CatalogRef{Source: "s1", Name: "示例甲"}`。释放工作区时用空模式解除引用。`CheckRef` 和 `Reference` 均只读。移除的名称重新出现后，原固定引用保持停用，默认引用需重新选择，依赖来源需显式更新 `via`。`Revision` 供调用方判断状态是否发生写入。

运行 `go test ./workspace -run TestCatalog -count=1` 核对引用更新、撤权、到期、预览失效和异常输入。另用原部署纯函数对照了 247 组合成输入，覆盖引用是否生效、原因、使用者、受影响工作区、刷新间隔及变更名单。测试未涉及真实服务。
