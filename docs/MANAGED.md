# 受管记录与配置预览

[文件模型](../workspace/managed.go) · [模板](../workspace/managed_render.go) · [残留判定](../workspace/managed_residue.go) · [测试](../workspace/managed_test.go)

这组工作区接口只处理调用方提供的合成记录。它没有主机文件接口、进程句柄或命令参数。下例将注释格式的资源预览放入内存，再检查当前工作区的归属。

```go
func preview() (workspace.ResidueReport, error) {
    files, err := workspace.NewManagedFiles(nil)
    if err != nil {
        return workspace.ResidueReport{}, err
    }
    text, err := workspace.RenderManagedPreview(
        workspace.ManagedMarker+"\n# wsNN CPUQUOTA MEMHIGH MEMMAX",
        workspace.ManagedPreview{ID: "ws01", Port: 6768, CPUs: 2, MemoryMB: 3072},
    )
    if err != nil {
        return workspace.ResidueReport{}, err
    }
    err = files.WriteManaged("ws01.note", workspace.ManagedWrite{Text: text, Mode: 0600})
    if err != nil {
        return workspace.ResidueReport{}, err
    }
    return files.ReviewResidue("ws01", workspace.ResidueObservation{})
}
```

结果的 `Cleared` 包含 `ws01.note`，表示模拟清理能够移除该记录。调用结束后，`files` 中仍有这条记录。

## 读取、归属与更新

`NewManagedFiles` 接受普通文件、目录和链接三类记录。名称只有一至两段，每段最多 255 个 ASCII 字母、数字或 `_.@-`。拒绝空段、单点、双点和重复名称。第二段必须属于清单中已声明的目录。链接没有目标，模型不会跟随链接。输入和返回的字节均为副本。

|接口|判定规则|
|---|---|
|`ReadText`|最多读取给定字节数且不超过 1 MiB。负数上限按零处理。遇到无效 UTF-8 时使用替换字符。缺失或不可读时返回假。|
|`ReadOwned`|只返回属主编号匹配、大小不超过上限的完整普通文件。缺失返回 `ErrNotFound`，类型、属主或大小不合要求返回 `ErrDenied`。|
|`IsManaged`|可读取的普通文件，前五行中有一行去掉首尾空白后完全等于 `ManagedMarker`。空行占用行数。仅凭工作区名称前缀不能证明文件归属。|
|`WriteManaged`|允许新建和替换已有受管记录。已有链接、目录、不可读记录或无标记文件均触发 `ErrUnitConflict`。归属检查针对原记录，新文本需要保留标记才能再次作为受管文件更新。|
|`RemoveManaged`|只移除带标记的合成记录。重复移除已经不存在的记录不会报错。|

文件属主校验和受管标记校验各自独立。属主、组和权限是记录中的数值，没有对应的账户操作。暂存或替换失败时，旧记录保持原样。如果替换后才出现同步失败，`ErrManagedSync` 表示新内容已经可见，持久化结果无法确认。这些故障由测试输入指定。

## 预览与进程结果

`RenderManagedPreview` 只接受空行和注释行。输入上限为 4096 字节，拒绝无效 UTF-8、空字符和脚本首行。输出要求前五行有受管标记，末尾补换行。工作区编号和端口需落在对应组内。标签和目录占位符需要显式提供合成标签，生成的目录名不指向主机路径。

省略资源值时使用两核和 3072 MiB。CPU 百分比为核数乘以 100，内存软限制为总量的六分之五向下取整。文件组件配额取总量的四分之一，至少 256 MiB，且不超过总量。任务数上限取 1024 和核数乘以 512 中的较大值。显示和语言替换采用固定注释，遇到其他未解析的已知占位符就拒绝返回预览。

[桌面语言预览](LOCALE.md) 复用此处的输入检查、语言替换、标记判定和末尾换行处理。它只接受已经解析完资源占位符的显示模板。

`ProcessObservation.Result()` 按合成事件返回结果。超时为 124，启动失败为 127，两者均清空输出。流式模式保留返回码，丢弃模拟输出。普通模式保留两路文本并统一行尾。`OK()` 只对零返回码为真。

## 残留判定

`OwnUnitName` 只匹配完整工作区编号，或编号后紧跟连字符、点号、`@` 的合法名称。类似 `ws01f` 的名称不会算入 `ws01`。

`ReviewResidue` 在副本中检查受管普通文件、依赖目录中的链接和工作区专属的附加配置目录。未标记条目会保留，不能移除的子项会使附加配置目录仍然存在。返回值分成三组。

* `Cleared` 记录模拟清理成功的名称。
* `Conflicts` 记录无法确认归属或操作受阻的名称。
* `Remaining` 复查匹配的顶层条目、合成对象以及角色查询结果。保留主目录时跳过主角色及其目录，文件组件的记录仍会核对。

该模型不执行进程终止、服务启停、真实账户查询、目录清理或系统配置写入。
