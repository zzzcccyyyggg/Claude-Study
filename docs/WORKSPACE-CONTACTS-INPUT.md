# 离线副本的通信名单输入

`workspace-ctl --offline-root COPY -- set-contacts ws02` 从标准输入接收一份 UTF-8 JSON 名单。`COPY` 是临时合成副本的绝对路径，须有可编辑的通信区 `ws02`。成功后会替换这一区的完整名单。要保留已有群，提交时也要带上它们。

```json
{
  "contacts": [
    {"name": "合成甲", "model": null, "effort": null},
    {"name": "合成乙", "agent": "codex", "model": "m.1", "effort": "minimal"}
  ],
  "groups": [
    {"name": "合成群", "self": "助手", "members": ["甲", "乙"], "agent": "codex", "model": null, "effort": "ultra"}
  ]
}
```

先前离线命令会把这份输入、空私聊名单和缺成员的群都报成「名单格式不对」。现在这份输入成功，首位合成甲成为主控，使用默认 `claude`。合成乙的模型和强度、合成群的强度均保留。私聊和群的 `model`、`effort` 可以省略、写空字符串或 `null`。这三种写法都会清掉对应的指定值，保存结果中不写该字段。`agent` 只在省略时取默认值。

## 原版依据和保留边界

以下源码位于 [归档 workspace_ctl](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/)。

- [contacts.py 第 14–37 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/contacts.py#L14) 限制 16,384 字节，先查顶层，再查私聊，最后查群。退出码 2 的参数错误区分「没有名单」「名单不是 JSON」「名单格式不对」「名单不对」和「群不对」。两张表都有错时先报私聊。
- [state.py 第 337–411 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/state.py#L337) 和 [config.py 第 340–357 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/config.py#L340) 约束名称、模型和强度。私聊 1–5 个，群 0–5 个，每群 1–10 名成员。名称最多 32 字，保存时不得有括号。模型须以英文字母或数字开头，后续可再用点、下划线、连字符，总长最多 64。`minimal` 和 `ultra` 仅适用于 `codex`。
- [contacts.py 第 40–70 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/contacts.py#L40) 要求未开通的名单保持原样。即使只编辑群，清除隐藏私聊的已选模型也会被拒绝，退出码为 3。省略 `groups` 等同空列表，已有隐藏群也受这项保护。参数和渠道检查不通过时不改名单。原有写入顺序保留，若状态已保存但控制文件同步失败，仍返回 6。
- [role.py 第 123–141 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/role.py#L123) 决定 `contacts.json` 的字节格式。没有群时命令回包为 `groups: []`，控制文件省略 `groups`。私聊关闭时控制文件中 `contacts` 为空数组并带 `private: false`。

离线命令保留重复键、非法 UTF-8、未配对代理码拒绝规则。原文用真假值判断可选字段，离线只允许字符串和 `null`，不把 `false`、`0` 或空容器当成未选择。仅 [离线名单入口](../workspace/offline_contacts.go) 复用面板的单项解析。历史事件使用的 `Manager.SetContactsJSON` 和通用请求解析保持原约束。带站端索引的导出目录仍拒绝直接修改。

## 复测

在项目根目录，使用本地 Go 和 Python 运行。

```text
go test -count=1 ./workspace ./cmd/workspace-ctl
go test -count=1 ./cmd/station -run "^Test(HostContacts|ZoneRosterReload|RosterSync|ConfirmationRosterChanges)"
python -I -B -X utf8 scripts/workspace_contacts_compare.py --roundtrip --json
```

[专项脚本](../scripts/workspace_contacts_compare.py) 核对归档清单中的长度和摘要，按名称提取解析、渠道判断和文本生成纯函数。它禁用 Go 下载，在临时目录构建并调用离线程序。没有运行原服务、微信客户端或助手。

- 默认 42 次命令。36 次与原函数逐项核对，其中 8 次成功并逐字节比对控制名单，24 次参数错误，4 次渠道拒绝。另有 6 次离线严格拒绝。拒绝后检查文件未变。
- `--roundtrip` 再做两轮站端本地导入和导出，共 4 次站端调用。每轮重开检查主控、两张名单、目标、关闭的链接与文件通道、控制名单字节，并验证索引拒写。合计 44 次 `workspace-ctl` 调用。当前合成样本的四次文件计数为 `[5, 29, 29, 29]`，后面三次相同。
- 新增 4 项 `TestOfflineRootContacts` 测试，另有 18 项上述站端定向回归。以上在 Windows 离线复测，不代表真实客户端已读取名单。
