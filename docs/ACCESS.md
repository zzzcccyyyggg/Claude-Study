# 三种配对与交接

| 入口 | 确认内容 | 不会授予的权限 |
| --- | --- | --- |
| `link`、`pair-offer` | Orca 浏览器入口是否存在、配对信息是否属于本工作区 | 通讯区的会话权限及文件权限 |
| `orcalink` | 通讯区与隔离工作区的配属和会话授权 | 文件传输 |
| `filelink` | 文件通道与接收端是否就绪 | 跨联系人或跨群领取附件 |

登记电脑另走[站点管理](STATIONS.md)。用户浏览器与微信桥不能互相代替完成配对。关闭其中一条通道后，原有工作区的其他授权按各自条件检查。

## 离线复测

执行 `go run ./cmd/station -offline-zones`，按行输入以下事件。

```jsonl
{"op":"panel-api","api":{"method":"GET","path":"/api/workspaces/ws01/link"}}
{"op":"panel-api","api":{"method":"POST","path":"/api/workspaces/ws01/pairing","body":{}}}
{"op":"admin","admin":{"argv":["link","ws01"],"payload":{"rotated":true,"wrongPort":true}}}
{"op":"admin","admin":{"argv":["pair-offer","ws01"],"payload":{"exit":4}}}
```

前两次分别检查启动记录和新配对结果。第三次模拟近期记录已轮转，回退到本次运行的记录。即使配对端口有误，仍可单独识别浏览器入口。最后一次模拟旧版 Orca 不支持生成新配对信息，返回前置条件错误，失败阶段为“Orca 版本”。

[验证器](../workspace/pairing.go)检查格式、字段集合、作用域和目标端口，拒绝额外转发地址。只从合成输入构造样例。结果只含端口、来源、浏览器入口及配对信息可用性。没有真实登录链接或设备材料，不能据此登录或判断对方身份。

## 对照边界

346 个合成样例中有 328 个与参考结果一致。复原代码额外拒绝了端口前缀混淆 7 例、重复对象键 4 例、尾部换行 4 例和超范围端口 3 例。普通单次输出允许去掉一个结尾换行。观察到的差异与[测试](../workspace/pairing_test.go)均保留。

[入口联调](../cmd/station/zones_maintenance_test.go)覆盖停机、撤销两条通道以及不会保存配对内容。真实客户端注册、回调、服务单元和凭据管理仍需独立验证。
