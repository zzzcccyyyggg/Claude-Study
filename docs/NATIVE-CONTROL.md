# 通讯区控制目录

[第 74 组联调](ASSISTANT-MODE-TREE.md)演示怎样在本机查看模式请求、暂停标记与已处理序号，并复测中断后的恢复。

[通信区角色与整机迁移](COMM-ROLE.md)可生成和核对控制目录对应的四份单元配置、旧目录更新与冲突处理。

`workspace.Manager` 可以把已有通讯区记录转换为微信桥所读的控制文件，并反向核对一组合成文件。输入和输出都是内存中的文件名与字节，不读取主机目录，不启动微信桥。请只使用合成名称和内容。

## 生成与核对

先创建目标工作区，再创建指向它的通讯区。分区停机时也能导出。以下示例可放在已导入 `wscompute/workspace` 的 Go 函数内。

```go
m := workspace.New()
work, err := m.Create(workspace.CreateRequest{User: "labone"})
if err != nil { panic(err) }
comm, err := m.Create(workspace.CreateRequest{
    Role: workspace.Comm, Target: work.ID, Contact: "值班员",
})
if err != nil { panic(err) }

files, err := m.NativeControl(comm.ID)
if err != nil { panic(err) }
files["mode.json"], err = workspace.NativeMode("manual", 1700000000123)
if err != nil { panic(err) }
mode, seq, err := m.CheckNativeControl(comm.ID, files)
if err != nil || mode != "manual" || seq != 1700000000123 {
    panic("控制文件与预期不符")
}
```

映射中只使用下表的文件名。调用方从[通讯区中转目录](BRIDGE-FILES.md)取出文件时，先去掉 `control/` 前缀。返回的字节由调用方持有。修改映射或校验文件都不会更改管理器里的名单、组件状态、配对授权或运行模式。

| 文件名 | 生成条件 | 示例内容 |
| --- | --- | --- |
| `contacts.json` | 必需，由当前功能配置筛选 | `{"contacts": [{"name": "值班员", "agent": "claude"}]}` |
| `target-home` | 指向目标工作区的合成用户家目录 | `/home/labone` |
| `off` | 仅当通讯区的 `wxbridge` 组件关闭 | 零字节 |
| `mode.json` | 可选，调用方通过 `NativeMode` 单独生成 | `{"mode": "manual", "seq": 1700000000123}` |

除空的 `off` 外，表中示例内容的末尾均有一个 LF。JSON 使用 UTF-8，冒号、逗号后保留一个空格，姓名中的标点保持原样。名单采用固定字段顺序，便于比较相邻两次同步是否需要更新。

## 名单和权限

- 管理器保留完整的 `Contacts` 和 `Groups`。旧记录只有单个 `Contact` 时，以该名称和默认智能体 `claude` 生成一条私聊记录。生成文件时按原顺序输出，首位私聊联系人承担群消息的核对。
- 关闭私聊时输出空的 `contacts` 和 `"private": false`，防止读取方回退到旧联系人。关闭群聊时省略 `groups` 并写入 `"group": false`。开启群聊且没有配置群时也省略 `groups`，此时不写 `group`。通讯功能整体关闭时两类名单均隐藏。恢复功能后可再次从管理记录生成完整名单。
- 停机、人工模式与关闭组件是三个独立状态。只看 `off` 无法判断通讯区是否运行。即使工作区编号相同，原目标被拆除后重新分配也不能继续使用旧绑定。
- `target-home` 使用目标工作区的实际合成用户名。兼容旧目录时可省略该文件。若提供，路径和末尾换行都必须与当前绑定一致。它仅供核验，不能用来指定本机读写位置。

## 模式与恢复

`mode.json` 表示一次管理请求。模式为 `manual` 或 `auto`，序号为非负的 64 位有符号整数，通常取请求发生时的 Unix 毫秒数。缺少文件时，核验函数返回空模式和序号 0。若显式提供序号 0，则仍会返回请求的模式。

恢复时还需核对微信桥自己的 `.wxbridge/modeseq.json` 与 `.wxbridge/pause`。前者记录已处理的序号，后者表示当前是否暂停。从第 15 版起，恢复目录时保留未处理请求。微信桥下一轮运行时，仅在尚无已处理序号或请求序号更大时应用请求。这样，已处理的旧请求不会覆盖后来在会话里执行的 `/继续`。

用 [`mode-status`](ASSISTANT-MODE.md) 可查询请求模式、请求序号、实际模式、上次已处理序号和是否待处理。`bridge-tick` 在关闭检查后、诊断让出前消费请求。没有联系人的空闲循环不处理。单独输入一条合成 `message` 时也会先检查模式。普通管理命令写入不模拟时间流逝。同一毫秒的最后一次请求覆盖此前的请求文件，若该序号已处理则实际模式保持不变。

`mode-poll` 只执行控制文件检查。用 `pause-error` 或 `sequence-error` 可以复测暂停标记写入失败和序号保存失败。后者会保留已改变的标记。两种失败都在下一轮重试。桌面操作只改变标记，确认输入仅保存是或否。第 14 版及更早的旧事件仍按原先的即时切换方式回放。

## 拒绝条件

核验以已加载的通讯区记录为准。名单允许等价的 JSON 空白和对象键顺序，联系人、群与成员的数组顺序必须一致。任一 JSON 文件超过 16 KiB、重复键、字段拼写不符、非法 Unicode、缺少名单、未知文件名、组件标记矛盾或模式请求无效，整组都会被拒绝。原版轮询会跳过读不懂的模式请求，离线核验会报告错误，以便先修正合成输入。

在仓库根目录运行 `go test ./workspace -run '^TestNativeControl' -count=1`，可核对文件字节、功能开关、联系人顺序、目标身份和模式边界。
