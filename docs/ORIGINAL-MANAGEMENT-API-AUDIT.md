# 原版管理面板 API 审计

这份清单对照原始部署里的 `opt/workspace-mgr/api/server.js` 与当前 Go 端口。
它只记录入口和边界，不把原版服务端的响应、后台任务或权限效果推定成已经实现。

## 证据

| 文件 | SHA-256 |
| --- | --- |
| 原始 `opt/workspace-mgr/api/server.js` | `5b370f1a44ede97d0e1a4d3a29480c7780b12d40686e1d92e981daa8284eeff8` |
| 当前 `workspace/panel.go` | `0e268d4207facde41b8d0211c23008e23c58c6914715f70d4bbad711b197ef91` |

原文件登记了 40 个 Fastify 路由。路径带 `:id` 的项目在实际请求中还要经过
工作区编号、角色、状态和权限检查。当前源码通过 `workspace.PlanPanel` 生成
无副作用的命令计划，再由 `cmd/station` 的合成面板消费，当前没有启动原版的
Fastify HTTP 监听器。

## 路由对照

| 原版入口 | 当前离线边界 | 说明 |
| --- | --- | --- |
| `GET /api/host` | 已有 `PlanPanel` | 只生成 `host-status` 计划 |
| `GET,POST /api/host/clean` | 已有 `PlanPanel` | 只生成扫描或固定清理计划，真实执行仍在 H2/O1 边界 |
| `GET /api/orca-runtime`、`POST /api/orca-runtime/update` | 已有 `PlanPanel` | 仅有本地计划和合成回放 |
| `GET /api/workspaces` | `cmd/station` 合成入口 | `workspace.PlanPanel` 本身不作为 HTTP handler |
| `POST /api/workspaces` | `cmd/station` 合成入口 | 创建工作区和通信区的回放，不创建真实账号 |
| `GET /api/workspaces/:id` | 已有 `PlanPanel` | 生成 `status` 计划 |
| `GET /api/workspaces/:id/link` | 已有 `PlanPanel` | 生成状态和链接查询计划，绝不返回真实凭据 |
| `GET /api/workspaces/:id/compute` | 已有 `PlanPanel` | 生成算力状态查询计划 |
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
| `POST /api/workspaces/:id/identity`、`identity/clear` | 已有 `PlanPanel` | 只处理显示字段和离线状态 |
| `POST /api/workspaces/:id/open-ports`、`port`、`resources` | 已有 `PlanPanel` | 端口和资源检查不改真实主机 |
| `POST /api/workspaces/:id/pairing` | 已有 `PlanPanel` | 只生成状态和配对申请步骤，私钥、SSH 和 root 登记仍未执行 |
| `POST /api/workspaces/:id/rdp-password` | 已有 `PlanPanel` | 仅有请求边界，当前不生成或返回真实密码 |
| `POST /api/workspaces/:id/contacts`、`wxbridge-mode` | 已有 `PlanPanel` | 只更新通信区计划，实机微信收发见 W1/W2/W3 |
| `POST /api/workspaces/:id/compute/tiers`、`disconnect`、`mode` | 已有 `PlanPanel` | 复原档位、断开和模式的顺序，真实算力站仍见 S1/S6 |

## 结论和待办

当前仓库已经覆盖原版管理 API 的参数解析、命令计划、合成回放、固定拒绝条件和五类
只读预览入口。桌面隧道、RDP 隧道、noVNC 隧道、客户端安装脚本和服务器地址都已在
`cmd/station` 的本地合成 HTTP 面板中接线，但响应明确带有 `preview`/`redacted` 标记，
不会返回连接命令、真实地址、脚本内容或密码。

下一步应在一次性 Linux 测试主机上把这些预览入口接到显式的端口、身份和服务观察
回调。每个回调都必须拒绝合成目录外的路径、未配对工作区和过期凭据。当前默认体验包
仍不启动真实管理服务监听器，也不执行隧道转发或脚本下载。

