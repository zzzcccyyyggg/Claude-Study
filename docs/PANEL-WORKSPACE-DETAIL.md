# 面板工作区详情与记录状态

在本地 HTTP 面板读取 `GET /api/workspaces/ws01` 时，`record.state` 和 `record.failedStep` 保留合成工作区记录，顶层 `state` 和 `failedStep` 说明这次详情的显示结果。列表继续显示记录状态。显示值不会启动工作区，也不能改变配属、授权或任务准入。

例如，合成工作区启动到最后一步失败，服务已经运行。详情中的关键字段如下。

```json
{"record":{"id":"ws01","state":"failed","failedStep":"启用单元"},"derivedState":"running","state":"running","failedStep":null}
```

原版部署的 `opt/workspace-mgr/api/server.js` 第 40148–40149、40177–40185、43090–43123 行将记录与显示状态分开。对于 `running`、`stopped`、`destroyed`，顶层失败步骤为 `null`。对于 `failed`，只有 1 至 20 个汉字、英文字母、数字、空格、下划线或连字符组成的步骤可以显示。步骤不合法时显示“对账”。`absent`、缺失或未知状态均显示 `failed` 和“对账”。

[面板脚本](../cmd/station/panel/panel.js)在打开工作区或通讯区详情时读取同一份状态，弹窗停留期间随页面轮询更新。网络失败时明确提示重试。显示不一致时不提供新增的微信桥切换按钮。[界面测试](../cmd/station/panel_detail_ui_test.go)还验证两个请求先后顺序相反、全表换代、弹窗关闭、切到其他表单和字段错位等情况。

## 可见范围

- `record` 只包含已有公开记录中的编号、用户、角色、状态、失败步骤、保留目录标记、资源和组件、环境准备信息、区域设置、配属和通信名单、两条通道的开关与标记、已保存的端口及别名。名称、计算站点、实时读数和作业状态不写进 `record`。没有附加家目录路径、主机标识、现场探测或凭据。
- 第 42647、43103、43870–43880、43954 行对应列表 `identity` 和详情 `record.identity`。没有配置时返回 `configured=false`、`America/Los_Angeles`、`C.UTF-8`、`1600x900` 和 `machineIdSet=false`。显式设置同样的默认值仍为 `configured=true`。`machineIdSet` 只读副本保存的布尔标记。原有顶层扁平字段继续供本地页面使用。
- 第 42936–42941、43023–43030、43096–43102、43122 行将列表和详情的可见读数分开。离线面板仅在记录和详情都为运行中时显示已有的工作区内存或通信区心跳。仅因详情观测失败而隐藏读数时，列表仍可使用同一运行期的样本。实际停止、重新分配和缓存时限仍依原规则处理。
- 投影在面板事件成功后进行。标准输入 `panel-api`、创建回复、存档格式和历史校验保持原样。离线副本只覆盖已有静态字段和合成观测，不推测原机状态。

## 复测

```text
go test -count=1 ./cmd/station -run "^TestPanelWorkspaceDetail"
```

六项测试使用 `httptest.NewRecorder`、合成记录和临时存档，不建立监听。覆盖状态不一致、缺失观测、默认与显式区域、缓存可见范围、其他 GET 路由隔离，以及关闭重开后详情不变、会话文件字节和事件数不变。
