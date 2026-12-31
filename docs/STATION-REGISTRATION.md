# 离线登记与换机

[第 76 组联调](ASSISTANT-REGISTER.md)将电脑端配对预览、工作区登记和微信附件交付串起来，包含换机后旧回执和旧登记的处理。

修订 32 在[待配对记录](STATION-PENDING.md)基础上补充 `compute register-key`。登记时，隔离工作区核对配对编号，替换指定槽位，向算力站返回回执。收到上线事件后，微信通信区才有可能把任务派给新电脑。当前工作区的授权、选台和任务档位检查仍然生效。

## 走完一次登记

以下示例用于新建的默认 `zones` 会话。第一条命令返回 `data.pairId`。示例中的 `0000000000000001` 是新会话第一次签发的模拟编号。已有记录的会话应在后续命令中使用本次返回的编号。

```json
{"op":"admin","admin":{"argv":["compute","pair-file","ws01"],"payload":{"host":"station.example","slot":2,"days":7,"stationDays":30,"label":"设计机"}}}
{"op":"admin","admin":{"argv":["compute","register-key","ws01"],"payload":{"v":1,"pairId":"0000000000000001","nonce":"0123456789abcdef0123456789abcdef","pub":"qa-device-2"}}}
{"op":"admin","admin":{"argv":["compute","status","ws01"]}}
{"op":"station-link","id":"ws01","slot":2,"pairId":"0000000000000001","mode":"online"}
{"op":"admin","admin":{"argv":["compute","status","ws01"]}}
```

第一次查状态时，`stations` 数组中 2 号行应为 `paired=true`、`waiting=false`、`online=false`。上线后应为 `online=true`。顶层的在线状态仍是 1 号的投影。重复提交相同的登记请求，结果为 `used`。重复提交同一台电脑当前的连接状态，原有在线观测保持不变。

## 请求和回执

`register-key` 省略载荷时，`data` 为 `{"id":"ws01","handled":false}`。有载荷时只接受下列四个字段，最多 4096 字节。无效格式、重复字段和白名单外的内容在进入历史前被拒绝。

| 字段 | 接受的值 |
| --- | --- |
| `v` | 整数 1 |
| `pairId` | 16 位小写十六进制，来自本次待配对记录 |
| `nonce` | 32 位小写十六进制，用于区分每次申请 |
| `pub` | 三台模拟电脑 `qa-device-1`、`qa-device-2`、`qa-device-3`，或失败样例 `qa-offer`、`qa-invalid` |

外层 `ok` 表示管理员命令是否得到处理。`data.paired` 表示此次登记是否成功。`data.result` 是给网关的回执，含 `v`、原样返回的 `nonce`、布尔值 `ok` 和成功时的 `fingerprint` 或失败时的 `code`。服务端通过后，模拟电脑仍需核对回执的随机数和预期指纹。

| 顺序 | 条件 | 结果 |
| --- | --- | --- |
| 1 | 区域不存在、属于通信区、已进入拆除流程，或算力功能已关闭 | `unavailable` |
| 2 | 该工作区找不到待配对编号，包括重发、撤销和已经使用 | `used` |
| 3 | 配对记录对应的槽位超出当前安装上限 | `unavailable` |
| 4 | 已到达或超过配对记录的截止时刻 | `expired` |
| 5 | `qa-offer` 模拟复用一次性材料，`qa-invalid` 模拟无效设备材料 | `invalid` |
| 6 | 以上条件均未命中 | 成功登记并返回指纹 |

每次登记都在单个管理器锁内完成查找、校验和更新。同一待配对记录的并发请求只有一次能成功。失败时原电脑和未消费记录均保持原状。

## 槽位与恢复

- 重发或撤销待配对记录不影响当前电脑。新登记成功才替换旧电脑。该槽的实时连接、历史观测、任务和本地偏好会被清理。其他槽保留原有状态和待配对记录。
- `stationDays` 从成功登记时刻起算，按 UTC 秒记录。0 表示长期。工作区的模式、当前选台、备注和已设置的授权档位均保留。尚未分配权限的新工作区保持空档位。
- `station-link` 只接受 `online` 和 `offline`，工作区、槽位和当前登记编号必须一致。离线再上线可沿用同一个编号。旧电脑无法用旧编号改变替换机的状态。已过期或在桌面设置为断开的电脑不能报告上线。`compute remove` 或清单移除该槽会清掉当前登记编号。
- 检查点和整机备份通过事件重放恢复。普通主机目录只在 `study/stations/<工作区编号>.json` 的对应 `stations` 行增加 `pairId`，并核对 `pending.serial`、重复编号和待配对编号。修订 31 的旧历史只接受待配对记录。对外工作区清单和原版格式的槽位列表保持原有字段。

## 与原部署的差距

依据部署版 `workspace_ctl/compute.py` 第 482 至 503、597 至 727 行复原判断顺序和回执字段。原版从专用账号的请求文件读取公钥并写回结果。这里把管理输出和网关回执放在一次离线调用中，不读写真实请求文件、账号或密钥，不启动连接和服务。原版文件属主、权限、锁忙、文件损坏与写回故障未模拟。

模拟指纹将 `offline-v1/` 加设备别名的 SHA-256 摘要作为 32 字节公开样例，按 SSH Ed25519 公钥格式编码后计算标准 SHA-256 指纹。只接受固定别名。模拟编号和指纹不能用于设备认证。

## 复测

```sh
go test -count=1 -run '^TestStation(Registration|Service|LinkGeneration)' ./workspace ./cmd/station
```
