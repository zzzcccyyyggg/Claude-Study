# 第 78 组 · 主机安装选项变更后继续交付

在仓库根目录运行以下命令。需要 Go 1.26+ 和 Python 3.10+。

```sh
python scripts/assistant_host_refresh.py
```

[复测脚本](../scripts/assistant_host_refresh.py)启动三个离线会话，共 72 次交互。通信区 `ws02` 接受群消息和私聊，隔离区 `ws01` 保存助手回合，三号算力站实际将两份合成附件打包。脚本在临时目录里两次导出和导入，最后从原私聊取回 ZIP，核对文件名、顺序和内容。

## 跟踪同一份三号站申请

| 操作 | 预期结果 |
|---|---|
| 一、二号站已配对，创建三号站申请。将主机改为仅开群聊、最多一站，并模拟两处写入失败 | 本轮不报告成功更新的数量。下轮只发 `computeSeen:[]`，从已保存的安装选项重试，`commControl` 和 `computeLimits` 各为 1 |
| 再发同一配置，尝试登记三号站 | 会话文件逐字节不变。已配二号仍在线，三号返回 `unavailable`，原申请仍在等待 |
| 由主控私聊发送消息，再由项目组的张三提及助手 | 私聊得到 `drop`，理由为 `unknown-peer`。群聊转交隔离区，文字答复回到项目组 |
| 普通导出、导入，重新打开私聊并把上限恢复为三站 | 导入时仍只开群聊。恢复配置后，用相同的申请编号和随机数登记成功，再用一次得到 `used`。随后模拟三号站上线 |
| 原私聊交付两份附件。将 `COMPUTE` 从 `task` 切到 `off`，再切回 `task` | 两个阶段提交都失败。恢复后服务器允许固定任务，工作区的 `set` 和站点的 `effective` 仍为空 |
| 通过管理面板重新授权，再次请求三号站打包 | 缺少导入来源标记的请求仍会被拒绝。带正确标记的请求只执行一次。重启工作区后，按原任务编号从三号站取回结果 |
| 再次普通导出、导入，回复原私聊 | 只有原联系人能领取 ZIP。其他人不能领取或代确认。原联系人确认后不能重复领取 |

## 复测入口

[主机选项预览](HOST-FEATURES.md)用 `host-features`。要在本地三区会话中应用配置，脚本向管理端提交 `fw-compat`。下面三行依次模拟首轮失败、重试、重复刷新。

```jsonl
{"op":"admin","admin":{"argv":["fw-compat"],"payload":{"hostLimits":"COMM=group\nCOMPUTE=task\nCOMPUTE_STATIONS=1\n","commWriteFailed":["ws02"],"computeWriteFailed":["ws01"],"computeSeen":[]}}}
{"op":"admin","admin":{"argv":["fw-compat"],"payload":{"computeSeen":[]}}}
{"op":"admin","admin":{"argv":["fw-compat"],"payload":{"hostLimits":"COMM=group\nCOMPUTE=task\nCOMPUTE_STATIONS=1\n","computeSeen":[]}}}
```

`computeSeen:[]` 排除算力站观测更新对存档的影响。失败列表只用于离线模拟。两项计数分别按这次成功刷新的通信区和工作区数量计算，零值省略。同一工作区的策略和站点清单一起变化也只计一次。

## 迁移中要保留什么

两次都使用[普通主机目录](HOST-FILES.md)，不带 `study/session.bin`。每次导入都会核对文件数以及源目录内容。脚本在下一会话启动前清理上一份仓和导出目录。

- `etc/workspace-mgr/limits.conf` 保存当前安装选项。降额后，`run/workspace-compute/ws01/stations.json` 的 `max` 为 1，清单仍含两个已配站。待配申请单独保留在离线扩展 `study/stations/ws01.json` 中。
- `etc/workspace-mgr/wxbridge/ws02/contacts.json` 是微信桥实际读取的名单。仅开群聊时，`private` 为 `false`，`contacts` 为空。恢复后，两位原联系人重新出现，群成员保持不变。
- `var/lib/workspace-compute/ws01/policy.json` 分开记录服务器上限 `server` 和工作区授权 `set`。刷新时仅保留上限内已有的授权。关闭固定任务会清空授权，重新开启后需要显式授权。

这些检查对应原部署 `compat` 的逐区刷新、`role` 的控制名单生成和 `compute` 的策略收缩与站点发布。可对照[主机刷新入口](../cmd/station/zones_host_refresh.go)、[控制名单更新](../cmd/station/zones_host_contacts.go)、[工作区策略](../workspace/host_refresh.go)和[电脑登记](ASSISTANT-REGISTER.md)。

测试使用本地标准输入、合成消息、固定设备别名和模拟回执。没有接入真实微信、改动主机安装文件或调用生产服务。这里验证的是逐次刷新的结果，未测量线上定时器和网关传播延迟。
