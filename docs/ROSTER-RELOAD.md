# 联系人名单保存与重载

[管理端](../cmd/station/zones_control.go) · [通信区](../wxbridge/roster.go) · [助手别名](ASSISTANT-ALIAS.md) · [断线与恢复](BRIDGE-CONNECTION.md)

通信区按管理端生成的 `contacts.json` 内容判断名单是否变化。保存时会先校验联系人、群成员、模型和功能权限，再比较[管理端输出](../workspace/contacts.go)。例如，省略默认的 `agent` 和显式填写 `"agent":"claude"` 会得到相同的内容。调换联系人顺序会改变内容，也可能改变接收群确认请求的主控人。

| 操作 | 当前助手与模型 | 消息归属 |
|---|---|---|
| 重复保存同一名单 | 保留 `/新` 选中的目标和 `/模型` 临时设置 | 原有确认、附件批次和忙碌状态继续有效 |
| 修改名单，保留同名私聊 | 按新的名单恢复保存的模型。有效默认目标未变且上次选择仍存在时沿用原选择 | 私聊编号保持稳定，已指定目标的附件批次仍发给原目标 |
| 删除联系人后重新加入 | 重新按配置选择助手 | 撤销时清理的任务、待确认消息和文件不会复活 |
| 通信区断线期间更新名单 | 保存名单不会解除断线状态 | 仅保留归属和权限仍有效的记录，断线期间的新消息需要重发 |

私聊编号 1 使用连接配置中的目标表。其他联系人排到名单首位也不会继承该表。计算默认目标时优先选择与名单 `agent` 同名的目标，否则使用连接配置决定的默认目标。恢复 `route.json` 时比较的是这个有效默认值。临时模型只在本次桥运行期间生效，真正冷启动后回到管理端保存的配置。

## 离线复测

在仓库根目录运行下列命令。六项测试使用合成会话和临时目录，覆盖管理面板、`set-contacts`、`roster`、通信目录和主机目录迁移、断线、冷启动及旧事件回放。

```sh
go test ./wxbridge ./cmd/station -count=1 -run '^Test(Zone)?RosterReload'
```

也可以运行 `go run ./cmd/station -offline-zones`，依次输入以下事件。

```jsonl
{"op":"roster","roster":{"contacts":[{"name":"主控"}]}}
{"op":"bridge-tick","tick":{"connection":{"restart":true,"config":{"defaultTarget":"Writer","targets":{"Writer":{"environment":"ws01","worktree":"branch:docs"},"Analyst":{"environment":"ws01","agent":"codex","worktree":"branch:review"}}}}}}
{"op":"message","message":{"id":"select","title":"主控","side":"L","text":"/新 analyst"}}
{"op":"message","message":{"id":"override","title":"主控","side":"L","text":"/模型 temporary ultra"}}
{"op":"roster","roster":{"contacts":[{"name":"主控","agent":"claude"}],"groups":[]}}
{"op":"bridge-tick","tick":{"elapsed_ms":30000}}
{"op":"message","message":{"id":"before","title":"主控","side":"L","text":"/模型"}}
{"op":"roster","roster":{"contacts":[{"name":"乙"},{"name":"主控"}]}}
{"op":"bridge-tick","tick":{"elapsed_ms":30000}}
{"op":"bridge-tick","tick":{}}
{"op":"message","message":{"id":"after","title":"主控","side":"L","text":"/模型"}}
```

第一次推进 30 秒后仍为 `running`。查询能看到 `temporary` 和 `ultra`。第二次推进 30 秒时返回 `result=reload`、`exit_code=4`，下轮恢复运行。最后一次查询仍属于 `ext-Analyst`，临时模型已经清除。离线入口在保存时立即执行撤权和名单更新，`bridge-tick` 另行模拟通信区的定时检查和重启。

## 对照范围

原部署的 `workspace_ctl/role.py` 生成控制名单，`wxbridge_lib/run.py` 比较名单内容并按稳定编号分配目标，`wxbridge_lib/bridge.py` 根据已存的 `default` 和 `current` 恢复选择。这里复测合成输入和本地持久化，未连接真实微信或远程管理服务。

第 14 版及以前的事件按当时的重载顺序回放，包括重复保存造成的临时模型重置。第 15 版起新事件使用上述判定。纯历史回放重建当时的状态，持久目录冷启动还会执行恢复步骤。详见[通信区用例](../wxbridge/roster_reload_test.go)和[联调用例](../cmd/station/zones_roster_reload_test.go)。
