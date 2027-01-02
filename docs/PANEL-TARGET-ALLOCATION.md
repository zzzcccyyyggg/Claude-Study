# 创建通讯区时核对同号工作区

这是本地离线面板的防误操作扩展。另一个标签页即使在两次刷新之间把乙区彻底拆除，再以原来的名称、编号和资源重建，之前选中乙区的表单也要重新确认。编号和显示名相同，仍可能是两次不同的分配。

## 页面行为

1. 创建通讯区时，只有一个可选工作区会预选它，有多个仍需手动选择。选好后，普通停机、启动、列表排序不改变选择。
2. 列表刷新发现原目标消失或同号换代时，表单清空选择，禁用确认并提示原编号。保留名称、联系人和资源等草稿。即使只剩一个选项，也要手动重新选择。
3. 如果在下次刷新之前提交，服务端拒绝旧选择。页面移除失效项并尝试重读。读取失败时，等待下一次轮询恢复候选。页面不会自动重发创建请求。
4. 重新选中后按原表单提交。默认自动配对只用于会话通道，文件仍须另行开启。

## 证据与范围

留存的网页包 `web/assets/index-BdvXlkuA.js` 中，按从零开始的 Unicode 字符偏移，`105698` 的 `Su` 按编号判断目标是否还在，`281725` 提取候选编号，`283104` 提交 `target`。留存 `api/server.js` 第 39752–39753、42630–42662、43005–43042 行只证明目标编号和当前列表。第 43872–43879 行的 `machineIdSet` 是布尔值，第 43970 行可读的 `createdAt` 不在候选列表中。

归档 [alloc.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/alloc.py#L141) 核对目标存在、角色与拆除状态。[destroy.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/destroy.py#L198) 完全拆除后删除记录，编号可再次分配。[state.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/state.py#L565) 记录的时间精度为秒。这些材料无法证明原版有跨重启稳定的实例标识。本地不按用户名、日期或设备设置推断身份。

本地 [Manager](../workspace/manager.go#L280) 保存目标代次，每次新分配都会递增代次。[只读快照](../workspace/panel_allocation.go) 在读锁下只列未拆除且未进入拆除的工作区。[面板](../cmd/station/panel_target_allocation.go) 为当前 Manager 中的每次分配生成临时标记，同一次分配在标签页间共用。重开面板后重新生成，即使导入副本时内部计数从头开始也不会沿用旧标记。

- `GET /api/workspaces` 保留原数组，在响应头按编号附带标记，例如 `X-Local-Target-Allocation-ws01`。新页面创建通讯区时在 `POST /api/workspaces` 的 `X-Local-Target-Allocation` 请求头回传选中项的标记。
- [处理器](../cmd/station/panel_http.go#L209) 在同一把面板锁下核对目标及其当前代次，再执行原创建流程。过期、错区、空值、多个标记均返回 `409 STALE_TARGET`，未分配编号，也不写入事件。其他路径、非通讯区或无效草稿携带该请求头时返回 `400 BAD_REQUEST`。
- 标记不授予权限。状态文件、JSON 请求体、会话历史、JSONL 命令及现有通讯区的 `X-Local-Allocation` 均保持原格式。未带新请求头的旧客户端仍走原流程，无法证明它们此前选择的是哪次分配。旧通讯区与旧任务继续按[原有配属校验](../workspace/routes.go#L15)处理。

## 离线复测

在源码根目录运行，需有 Go 和 Node.js。测试仅使用内存 HTTP 处理器、合成 DOM、临时会话目录，不启动监听服务。未安装 Node.js 时三个页面用例会跳过。

```sh
node --check cmd/station/panel/panel.js
go test -count=1 -v ./workspace ./cmd/station -run '^TestPanel(WorkAllocations|TargetAllocation)'
go test -count=1 ./workspace ./cmd/station -run '^Test(Panel|ZonesCollection|RouteIsolationAndWithdrawal|FileLinkEnable|ForwarderRetireReusedTarget|PairDisabledAndReusedID)'
```

- [工作区测试](../workspace/panel_allocation_test.go) 核对两次原生状态字节完全相同、分配代次不同，并排除保留家目录的已拆除项。
- [面板测试](../cmd/station/panel_target_allocation_test.go) 运行完整嵌入脚本，模拟第二个标签页换代、轮询、提交冲突、读取失败、重选成功、仅一个候选及重开表单时迟到的旧列表。另核对旧选择不改变历史、重开临时会话后拒绝旧标记、旧客户端仍可创建。
- 本轮在 Windows、Go 1.26.11 和 Node.js 24.24.0 下通过新增的 6 个测试。扩展回归包含这些测试，工作区 23 项、站端 91 项，另有 17 个子测试，无跳过。这里只验证本地离线实现，未验证原管理服务或现场浏览器。
