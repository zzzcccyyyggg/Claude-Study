# 工作区的待配对记录

修订 31 支持在离线三区会话中给工作区的指定槽位登记、重发和撤销待配对记录。管理端可以观察到期时间和电脑有效期。微信通信区继续使用已配对电脑，空槽要等模拟登记完成才可用于派单。

## 试运行

在默认的 `zones` 示例会话中逐行输入以下 JSON。示例使用工作区 `ws01` 和通信区 `ws02`。默认清单的 1 号、2 号已在线。

```json
{"op":"admin","admin":{"argv":["compute","pair-file","ws01"],"payload":{"host":"station.example","slot":2,"days":0,"stationDays":30,"label":"设计机"}}}
{"op":"admin","admin":{"argv":["compute","status","ws01"]}}
{"op":"admin","admin":{"argv":["compute","revoke-pair","ws01"],"payload":{"slot":2}}}
{"op":"admin","admin":{"argv":["compute","revoke-pair","ws01"],"payload":{"slot":2}}}
```

首条命令返回 `data.id`、`user`、`slot`、`pairId`、`expires`、`stationDays` 和 `offline=true`。`pairId` 是本会话内 16 位十六进制模拟序号，无认证能力。状态中查找 `slot=2` 的行，可以同时看到 `paired=true`、`online=true` 和 `waiting=true`。两次撤销分别得到 `revoked=true` 和 `false`。`paired` 表示工作区内是否仍有任一台已配对电脑。撤销保留备注、现有电脑、选中槽位及任务。省略撤销载荷或传入 `{}` 可撤销所有槽的待配对记录。

以下示例使用尚未登记的 3 号槽。`stations` 提交整份清单，应同时保留原有电脑。

```json
{"op":"admin","admin":{"argv":["compute","pair-file","ws01"],"payload":{"host":"station.example","slot":3,"days":7,"stationDays":2,"label":"工作机"}}}
{"op":"advance","mode":"offline","days":1}
{"op":"stations","id":"ws01","stations":[{"slot":1,"online":true},{"slot":2,"online":true},{"slot":3,"online":true}]}
{"op":"admin","admin":{"argv":["compute","status","ws01"]}}
{"op":"advance","mode":"offline","days":2}
{"op":"admin","admin":{"argv":["compute","status","ws01"]}}
```

新增 3 号时消耗有效的待配对记录，电脑有效期从这次模拟登记起算。第二次查询显示该电脑已到期。已有槽的在线、暂停或清单模式变化不会确认换机。要模拟换机，可以先在 `stations` 清单里移除旧电脑，保留该槽的待配对记录，再提交新增电脑。`compute remove` 会一并删除指定槽的待配对记录。其他槽仍有电脑或待配对记录时，保留其他槽及工作区档位设置。

## 输入约束与状态

请求最大 4096 字节。仅工作区可用，正在拆除或已拆除的工作区不可用。新发要求服务器启用算力功能，且槽位不超过安装上限。停用功能后仍可查询和撤销。

| 字段 | 默认 | 校验和含义 |
| --- | --- | --- |
| `host` | 必填 | 1 至 253 个 ASCII 字符，首尾为字母或数字，中间还允许点、冒号和连字符。兼容原正则允许的单个末尾换行 |
| `port` | 22 | 1 至 65535 的整数 |
| `slot` | 1 | 1 至 3 的整数 |
| `days` | 7 | 0 至 30 的整数。0 表示待配对记录有效至 `9999-12-31T23:59:59Z` |
| `stationDays` | 0 | 0 至 3650 的整数。0 表示登记后的电脑无固定截止日 |
| `label` | 保留 | 去除首尾空白前最多 16 个字符。允许中文、ASCII 字母数字、空格及 `._-`，首字符需为中文或字母数字。空串清除备注 |

同槽重发替换原记录并更新序号。其他槽的待配对记录独立。模拟时钟到达截止时刻时 `waiting=false`，`pending.expired=true`，已配对电脑的有效期保持原值。过期的待配对记录须重发或撤销后才能在空槽模拟新增。状态顶层只映射 1 号，每个槽看 `stations` 数组。管理面板通过已有的 `GET /api/workspaces/ws01/compute` 投影显示有效记录的 `waiting` 和 `pendingExpires`。

## 恢复与边界

- 检查点和整机备份按历史命令重放。修订 30 及以前的记录保留原有行为，升级后可追加新命令。请仅输入示例地址和合成数据，历史会保留原始请求。
- 普通主机目录在 `study/stations/<工作区编号>.json` 可选的 `pending` 字段保存模拟序号和逐槽到期信息。读取时校验编号、槽位、时间及天数，按导入时的模拟时钟重新判断到期。完成撤销后保留序号，避免重新分配刚撤销的编号。此文件不保存主机地址和端口。单纯的 `compute status` 观测样例仍按原有观测规则处理。
- 这里只处理离线元数据。默认管理回执不会发起连接或写入密钥。需要复原密钥材料时，显式调用[离线 pair-file 材料 API](PAIR-FILE-MATERIAL.md)，它只在内存中生成 OpenSSH 材料和一次性授权行，不消费待配对记录。第 32 版新增[离线登记](STATION-REGISTRATION.md)和[电脑端回执、单站上线](ASSISTANT-REGISTER.md)。真实 `pairFile` 的 root 落盘、主机身份校验、设备连接与网关进程管理尚未实现。`stations` 是模拟库存输入，不能验证设备身份。沿用仓库的严格 JSON 请求规则，拒绝重复字段。
- 原行为依据为部署版 `workspace_ctl/config.py` 第 426 至 436 行及 `workspace_ctl/compute.py` 第 94 至 180、753 至 815、830 至 912、1131 至 1152 行。

## 复测

```sh
go test -count=1 -run '^TestStationPending' ./workspace ./cmd/station
```

覆盖校验顺序、模拟时钟边界、同槽重发、跨槽撤销、保留派单、登记、损坏输入、旧版本回放、普通主机往返和整机备份。
