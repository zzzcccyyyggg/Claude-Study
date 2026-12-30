# 会话自动配对怎样读取启动记录

在仓库根目录运行以下测试。全程使用合成输入和模拟时钟，不读取系统日志，不接触账号，不向设备发送配对请求。

```sh
go test ./workspace ./cmd/station -count=1 -run '^TestPairingLoop'
```

[记录筛选](../workspace/pairing_loop.go)与[定时配对](../cmd/station/zones_pair.go)共用[配对入口校验](ACCESS.md)。原部署的 `pairing.py` 负责链接校验，`lifecycle.py` 负责选择启动记录，管理面板负责[重试与巡检](PAIR-RETRY.md)。

## 如何避免拿错配对信息

1. 首次读取对应工作区最近 300 行的查询结果。查询失败时终止本次尝试。若能识别浏览器入口，只在这批结果里寻找属于目标端口的有效配对信息。
2. 首次查询成功却没有浏览器入口时，才查看本次服务的运行编号。去掉首尾空白后，编号必须正好是 32 位小写十六进制字符。取不到编号或查询失败时，本次尝试失败。
3. 回退只看该次运行中以 `Web client URL: ` 或 `Pairing URL: ` 开头的行，不再截取最后 300 行。浏览器入口和配对信息不能跨两批记录拼接。后面的无效候选不会覆盖前面有效的候选，另一条候选参数里的嵌套标记也不会单独生效。

对外只返回可用性、来源和端口。原始记录和运行编号不进入事件。单份合成记录上限为 1 MiB。配对成功只改变会话通道的配对状态，文件权限仍单独检查。

## 复测回退和离线恢复

启动 `go run ./cmd/station -offline-zones-empty` 后按行输入。通信区第一次没有拿到有效的运行编号。9 秒后模拟管理进程停机一天。原有创建任务和计时器随进程结束，已开启的会话通道及尚未消费的合成观测保留。

```jsonl
{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces","body":{"name":"工作区"}}}
{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces","body":{"name":"通信区","role":"comm","target":"ws01","orcalink":true}},"pair":{"results":["invocation-invalid","rotated"]}}
{"op":"advance","seconds":9}
{"op":"pair-status","id":"ws02"}
{"op":"advance","mode":"offline","days":1}
{"op":"advance","seconds":59}
{"op":"pair-status","id":"ws02"}
{"op":"advance","seconds":1}
{"op":"pair-status","id":"ws02"}
```

三次查询应分别看到创建重试还剩 1 秒、首次巡检还剩 1 秒、巡检通过回退完成配对。最后一次 `paired=true`、`create_attempts=0`、`heal_attempts=1`。停机期间不会补跑错过的计时器。保存同一逻辑会话的检查点并继续时，原计时进度保留。

| `pair.results` 合成值 | 对本次尝试的影响 |
| --- | --- |
| `ok`、`rotated` | 分别由近期查询或本次运行的回退查询取得有效配对信息 |
| `recent-failed`、`invocation-failed`、`invocation-invalid`、`current-failed` | 首次查询、编号查询、编号格式或当次记录查询失败 |
| `unrelated`、`split` | 配对信息在无关行，或两种入口分别来自两次查询 |
| `missing`、`browser-only`、`wrong-port` | 缺少入口、仅有浏览器入口或端口不匹配 |
| `retry`、`stopped` | 模拟暂时失败或任一端未运行。后者会结束创建重试 |

读取失败会进入原有重试流程。创建阶段每 10 秒一次，含首次最多 12 次。之后由每分钟的巡检决定是否补配，同一通信区两次巡检尝试至少间隔 5 分钟。

## 对照范围

| 项目 | 一致 / 总数 |
| --- | --- |
| 链接格式、已筛选快照与单次申请 | 328 / 346 |
| 近期读取、运行编号与回退筛选 | 90 / 90 |
| 创建重试、忙碌、停机、恢复及巡检 | 2,384 / 2,384 |

定时观测来自 72 个场景，包含 17 次模拟停机重启，同一场景有多个观测时点。模拟重启按进程内状态丢失建模。已有的 18 项[本地额外拒绝](ACCESS.md)仍保留。对照不能验证真实系统的日志归属、单次服务执行、客户端身份或设备间握手。
