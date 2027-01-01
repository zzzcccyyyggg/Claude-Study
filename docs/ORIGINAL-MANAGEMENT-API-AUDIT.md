# 原版管理面板 API 审计

这份清单对照已保存的原始部署与本地管理面板。服务端直接登记的 **40 条路由** 全部能在[面板示例表](PANEL.md)中找到同一方法和路径。共有 12 条 GET、28 条 POST。另 7 个 `/api/mihomo` 示例单独统计。该数字表示入口覆盖，不能据此判断后台任务、系统服务或权限效果已与原机一致。

## 证据

| 文件 | SHA-256 |
| --- | --- |
| 原始 `opt/workspace-mgr/api/server.js` | `5b370f1a44ede97d0e1a4d3a29480c7780b12d40686e1d92e981daa8284eeff8` |
| 原始 `web/assets/index-BdvXlkuA.js` | `57ce377f9e5c0bb957a0d4d68f0a369c2bf50545ab1614d02ab840d40d3e9ff7` |
| 40 条方法与路径的排序摘要 | `02085ad4f12ab8912506a8394134f6d76e85b1db63a76ffa7cf8bdd309202dc5` |
| 当前 `workspace/panel.go` | `0e268d4207facde41b8d0211c23008e23c58c6914715f70d4bbad711b197ef91` |

原文件登记了 40 个 Fastify 路由。路径带 `:id` 的项目在实际请求中还要经过
工作区编号、角色、状态和权限检查。当前源码通过 `workspace.PlanPanel` 生成
无副作用的命令计划，再由 `cmd/station` 的合成面板消费，当前没有启动原版的
Fastify HTTP 监听器。

## 如何复查

```powershell
python -I -B -X utf8 scripts/panel_examples.py --manifest-only --json
python -I -B -X utf8 scripts/panel_examples.py --json
python -I -B -X utf8 scripts/panel_evidence_test.py
```

第一条从示例表取出方法和路径，把 `W` 展开成 `/api/workspaces/:id`，剔除单列的 7 个扩展示例。每行由大写方法、一个空格、路由和一个换行符组成，排序后核对 SHA-256。交换行序不影响结果，改动方法、路径、漏项或重项将失败。第二条还会编译本地 `station`，在独立的离线进程里回放全部 47 个示例，核对各自的状态码和步骤数。第三条验证清单偏差、样本内容变化及字段缺失等拒绝条件。

如果已有本机保存的 `opt/workspace-mgr` 目录，另可将该目录传给 `--deployment`。以下示例里的变量应指向含 `api` 和 `web` 子目录的现有副本。

```powershell
python -I -B -X utf8 scripts/panel_examples.py --deployment "$SavedManager" --json
```

[静态检查](../scripts/panel_evidence.py)仅按固定文件名核对两个普通文件的长度和摘要，再读取 API 中直接登记的路由以及 5 段服务端和 18 段前端的字段位置。它不会加载或执行原 JavaScript。只有本地样本匹配并且入口逐项相同时，`saved_bundles_checked` 才是 `true`。不提供原包时该项为 `false`，仓库自测仍可运行。原始打包文件不在源码包内。

静态位置检查用于确认引用的字段仍在对应片段内。界面行为另由[状态详情](PANEL-WORKSPACE-DETAIL.md)、[区域设置](LOCALE.md#在面板里操作)、[微信名单](PANEL-CONTACTS.md)和[站端展示](PANEL-COMPUTE-STATUS.md)中的测试验证。

## 路由对照

| 原版入口 | 当前离线边界 | 说明 |
| --- | --- | --- |
| `GET /api/host` | 本地合成容量 | `host-status` 计划与离线主机摘要，不读取生产主机 |
| `GET,POST /api/host/clean` | [主机空间清单](PANEL-HOST-STORAGE.md) | GET 过滤并显示模拟清单。POST 仍只允许预定的合成候选，真实执行待 H2/O1 核验 |
| `GET /api/orca-runtime`、`POST /api/orca-runtime/update` | 已有 `PlanPanel` | 仅有本地计划和合成回放 |
| `GET /api/workspaces` | 本地 HTTP 列表 | 记录状态、身份配置摘要、心跳和算力站缓存 |
| `POST /api/workspaces` | 本地 HTTP 表单 | 新建工作区或通讯区时可选时区、语言和分辨率，不创建真实账号 |
| `GET /api/workspaces/:id` | 本地 HTTP 详情 | [保存记录和显示状态](PANEL-WORKSPACE-DETAIL.md)独立，详情轮询不提升操作权限 |
| `GET /api/workspaces/:id/link` | 已有 `PlanPanel` | 生成状态和链接查询计划，绝不返回真实凭据 |
| `GET /api/workspaces/:id/compute` | 本地 HTTP 观测 | [逐站生效档位与一号站运行任务](PANEL-COMPUTE-STATUS.md)，缺少观测时不补造队列和用量 |
| `GET /api/workspaces/:id/tunnel` | `cmd/station` 合成入口 | 通过 `workspace.Manager.PreviewClient` 返回脱敏端口预览，不生成连接命令或地址 |
| `GET /api/workspaces/:id/rdp-tunnel` | `cmd/station` 合成入口 | 已有 setup 状态、固定端口和拒绝条件，当前不读取实机服务或凭据 |
| `GET /api/workspaces/:id/novnc-tunnel` | `cmd/station` 合成入口 | 已有 setup 状态、固定端口和拒绝条件，当前不读取实机服务或凭据 |
| `GET /api/client-script` | `cmd/station` 合成入口 | 校验 `kind` 并返回脱敏脚本预览元数据，不返回脚本内容或下载响应 |
| `GET /api/server-address` | `cmd/station` 合成入口 | 返回 `preview`/`redacted` 标记，不从离线合成目录推导真实主机地址 |
| `POST /api/workspaces/:id/start`、`stop`、`provision`、`setup` | 已有 `PlanPanel` | 只生成固定管理命令，不调用 systemd 或网络 |
| `POST /api/workspaces/:id/repair-agents` | 已有 `PlanPanel` | 智能体树检查和修复仍需真实主机验证 |
| `POST /api/workspaces/:id/destroy` | 已有 `PlanPanel` | 删除策略只在离线目录和 fake runner 中验证 |
| `POST /api/workspaces/:id/agents` | 已有 `PlanPanel` | 只接受固定 agent/action 字段 |
| `POST /api/workspaces/:id/components` | 已有 `PlanPanel` | 只生成组件开关计划 |
| `POST /api/workspaces/:id/egress`、`egress/clear`、`egress/test` | 已有 `PlanPanel` | 出口配置和测试仍是合成输入 |
| `POST /api/workspaces/:id/filelink`、`orcalink` | 已有 `PlanPanel` | 添加、配对、撤销步骤已经固定，真实服务尚未接入 |
| `POST /api/workspaces/:id/identity`、`identity/clear` | 已有 `PlanPanel` | [区域表单](LOCALE.md#在面板里操作)只处理显示字段，机器标识只显示配置标记 |
| `POST /api/workspaces/:id/open-ports`、`port`、`resources` | 已有 `PlanPanel` | 端口和资源检查不改真实主机 |
| `POST /api/workspaces/:id/pairing` | 已有 `PlanPanel` | 只生成状态和配对申请步骤，私钥、SSH 和 root 登记仍未执行 |
| `POST /api/workspaces/:id/rdp-password` | 已有 `PlanPanel` | 仅有请求边界，当前不生成或返回真实密码 |
| `POST /api/workspaces/:id/contacts`、`wxbridge-mode` | 已有 `PlanPanel` | [名单编辑和保存回读](PANEL-CONTACTS.md)及模式切换，真实微信收发见 W1/W2/W3 |
| `POST /api/workspaces/:id/compute/tiers`、`disconnect`、`mode` | 已有 `PlanPanel` | 复原档位、断开和模式的顺序，真实算力站仍见 S1/S6 |

## 结论和待办

当前仓库已经覆盖原版管理 API 的参数解析、命令计划、合成回放、固定拒绝条件和五类
只读预览入口。桌面隧道、RDP 隧道、noVNC 隧道、客户端安装脚本和服务器地址都已在
`cmd/station` 的本地合成 HTTP 面板中接线，但响应明确带有 `preview`/`redacted` 标记，
不会返回连接命令、真实地址、脚本内容或密码。

下一步应在一次性 Linux 测试主机上把这些预览入口接到显式的端口、身份和服务观察
回调。每个回调都必须拒绝合成目录外的路径、未配对工作区和过期凭据。当前默认体验包
仍不启动真实管理服务监听器，也不执行隧道转发或脚本下载。

