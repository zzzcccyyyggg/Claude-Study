# 合成主机检查

[工作区管理](WORKSPACE.md) · [兼容性检查](../workspace/hostchecks.go) · [文本检查](../workspace/hostchecks_text.go)

基础检查只读内存记录。它不会采集主机信息、读取系统文件、执行命令、生成规则、启动服务或发起网络请求。示例里的地址类别由调用者给定，不能用本模块确认真实主机是否连通。

## 兼容性报告

三区运行入口执行 `fw-compat` 时，会检查本机已存在的站点连接，更新[最近在线与传输记录](TELEMETRY.md#单轮巡检)。提供安装选项或上次刷新未完成时，先更新运行中的名单与算力策略。

`m.FWCompat()` 提供无参数的 `fw-compat` 报告。默认假定模拟通道与当前配属一致，未观察到外部链，也未发生维护变更。空记录集的 JSON 形状如下。

```json
{"chains":[],"foreign":0,"removed":0,"added":0}
```

仍有有效配属时，通信与文件通道各按启用状态计入三项，两个都启用时 `orcalink.wanted` 为 6。计数独立于配对和文件授权进度，不能据此授予访问权。未启用且没有变动或错误时省略 `orcalink`。表缺失时 `table` 为假，观测不可读时为 `null`。

要检查特定情形，可显式提交合成观测。

```go
fixture := workspace.FWFixture{
    Chains: []workspace.FWChain{{
        Family: "lab", Table: "sample", Chain: "guard",
        Hook: "forward", Type: "filter", Policy: "drop",
    }},
    Markers: []workspace.FWMarker{{
        Family: "lab", Table: "sample", Chain: "guard", Side: "out",
    }},
}
report, err := m.CheckFWCompat(fixture)
```

若至少一个工作区尚未拆除，此例会识别一条外部链和一个缺项。模拟成功时 `added` 为 1。若指定相应方向失败，计数为 0，诊断仍为 `incomplete`。所有工作区均已拆除时只统计可清理的现存标记。相同快照可重复检查，每次结果相同。

|观测|判定|
|---|---|
|链筛选|按转发、过滤、默认丢弃三个条件筛选。跳过自有表、单独统计的旧式链和不合规标识。|
|标记匹配|按族、表、链三项精确匹配。两个方向均有记录时视为已覆盖。重复标记不增加缺项，无法清理的标记仍可证明存在。|
|旧式链|单独提供两个方向的数量。清理时每个方向最多计五项。|
|诊断|无候选时为空，全部已覆盖时为 `covered`，否则为 `incomplete`。`Affected` 只列前三项。两字段只供 Go 调用者查看。|
|维护记录|`Refresh` 只汇总显式给定的变更结果。`Quiet()` 仅依据新增、清理和网络脚本变更数判断是否静默。|

## 运行中刷新安装选项

在常规离线会话中，向管理入口发送一份完整的合成配置。例如，只开群聊，保留固定任务，并把台数上限降为一台。

```json
{"op":"admin","admin":{"argv":["fw-compat"],"payload":{"hostLimits":"COMM=group\nCOMPUTE=task\nCOMPUTE_STATIONS=1\n","computeSeen":[]}}}
```

- `hostLimits` 只接受三种安装键、空行和注释，最多 4096 字节。省略某行时按[原解析默认值](HOST-FEATURES.md)处理。空文件会启用两种聊天、关闭算力并把台数上限设为三台。未识别的键和超出固定任务范围的执行档位会被拒绝。聊天或算力选项重复、值无效时，按原版关闭对应功能，保留无效标记。存档只记为空值，不保留输入原文。台数无效时降为一台。带临时客机的专用会话不支持这个入口。
- `commWriteFailed` 和 `computeWriteFailed` 可分别列出模拟写失败的通信区和工作区编号。每项最多八个，不能重复、填错角色或指定已拆除的分区。传入 `hostLimits` 后，不能再手填 `refresh.commControl` 或 `refresh.computeLimits`。
- 下次执行普通 `fw-compat` 会重试未完成的写入。用本机面板打开已保存的会话时，后台巡检也会重试。首次巡检在启动一分钟后，随后每 30 秒一次。重试成功会记入历史，纯在线观测仍单独保存。新上限立刻限制本机授权。未成功发布的站点清单仍保留上次写入的数据。待重试的通信名单可用整机备份保存，备份保留上次成功写入的名单和重试记录。普通导出需待名单对齐。正常的关停和重开均可在不同目录间迁移。
- `commControl` 和 `computeLimits` 只统计本次实际变化的分区数。无变化则省略。相同的安装选项、没有待办写入且没有新的在线观测时，重复巡检不新增历史记录。

[第 78 组](ASSISTANT-HOST-REFRESH.md)可以复现从私聊停用、群聊继续到重新授权后取回三号站成果的全过程。

## DNS 与代理提示

`workspace.CheckDNS(hosts, current)` 接受有序的合成文本切片和当前工作区副本指针。可以使用 `nameserver lab-public4-a` 这样的片段。所有地址以 `lab-` 加类别表示，可附加短标签区分同类样本。

- 从主机观测按出现顺序提取、去重，只接受 `public4`。期望列表最多取两个主机项，再用两个固定样本补充，总计最多三项。
- 当前副本只允许注释、空行及一至三条合规记录，重复行计入总数。即使与期望列表不同，合法旧副本仍然有效。无效时 `Effective` 返回两个兜底标签，`Reason` 区分 `missing`、`format`、`scope`、`count`。
- `workspace.CheckHostProxy(samples)` 按全局片段、补充片段的顺序检查。只处理标记为普通文件的合成记录，补充片段还需以 `.sh` 结尾并排除受管记录。返回最多五个合成标签，不返回变量值。
- 代理提示识别本地名称，以及 `zero4`、`zero6`、`loop4`、`loop6`、`private4`、`link4`、`shared4`。其他类别或未知名称不推断连通性。跳过变量引用和带身份信息的片段。

## 验证范围

在仓库根目录运行 `go test -count=1 -run '^TestHost(Compat|DNS|Proxy)' ./workspace`。测试覆盖配属失效、重复标记、诊断范围、空清单、观测故障、记录顺序和截断。合成类别只验证分支选择，不验证实际地址归类、系统配置读取或维护动作是否成功。
