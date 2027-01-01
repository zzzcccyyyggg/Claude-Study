# v0.1.64-offline · 多站连接与旧答复复核

[首页](../README.md) · [复测记录](VALIDATION-0.1.64.md) · [未完成事项](../TODO.md) · [上一版](RELEASE-0.1.63.md)

这版解决三个容易混淆的问题。`pc vm connect` 会联系哪些电脑、离线工作区能查出哪些算力站信息，以及微信答复写到一半时能否确定已经处理完。

| 区域 | 可以复测的行为 | 保留的限制 |
| --- | --- | --- |
| 算力站 | [按站号连接和端口登记](PC-ROUTING.md)核对当前站、候选站、部分成功和超时。已被其他站占用的端口会指出站号和对应关闭方式 | 端口测试只处理状态与回执。缺少流时要单独执行连接命令。复原端修正原版两处报错中的站号 |
| 隔离区 | [`compute status`](ISOLATION-PARITY.md)能在已导出的副本上查询站点、档位、有效期和历史传输。查询前后文件与索引一致 | 不访问主机网关或 SSH 材料。离线 `online` 固定为 `false` |
| 微信通信区 | [第 81 组演练](ASSISTANT-REVIEW.md)导入原版函数生成的队列。`assistant-status` 增加只读 `review` 模式，标出可能重复收取的请求，返回同一路由候选数 | 同样的三份文件可能对应两种中断结果。保留原记录。提示本身不能证明已发送、已送达或应删除 |

## 单独复跑

在仓库根目录使用 Python 3.10+ 和 Go 1.26+。这些命令只使用本地材料、临时目录和模拟输入。

```powershell
python -I -B -X utf8 scripts/pc_routing_compare.py
python -I -B -X utf8 scripts/workspace_compute_status_compare.py --roundtrip --json
python -I -B -X utf8 scripts/wechat_reply_window.py
python -I -B -X utf8 scripts/assistant_review.py
```

完整联调见[场景索引](SCENARIOS.md)。要查看实际文件如何从通信区到算力站再交付原联系人，可运行[第 80 组](ASSISTANT-RESUME-REPLY.md)的 `python -B -X utf8 scripts/assistant_resume_reply.py`。

## 证据范围

[服务器明文归档](ORIGINAL-DEPLOYMENT-ARCHIVE.md)按原字节保存。新加的对照使用指定的归档函数，单独保留 Go 实现和测试。开源站端和二进制证据的来源分别见[站端说明](COMPUTE-STATION-LIVE.md)和[样本清单](ORIGINAL-BINARY-MANIFEST.md)。

本版面向离线研究和本机演示。Windows 体验包未签名。未进行主机安装、真实微信或助手登录、真实跨机配对及授权撤销，也没有修改生产环境。
