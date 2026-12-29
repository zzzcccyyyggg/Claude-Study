# 文件通道与用户目录状态

[工作区管理](WORKSPACE.md) · [文件通道状态](../workspace/files.go) · [微信桥状态](../workspace/homefile.go) · [内存文件模型](../workspace/homefile_memory.go)

`files-list` 和 `files-info` 回答的是哪些工作区有文件通道、通道是否在线。两者都不枚举用户目录中的文档。跨区收发文件使用单独的[传输协议](XFER.md)。

## 文件通道

|调用|结果|
|---|---|
|`m.FilesList()`|按编号排序，列出所有尚未注销的工作区。包括正在分配的记录，保留自定义用户名。|
|`m.FilesInfo(id)`|返回单个工作区的编号、状态和通道信息。未知编号返回 `ErrNotFound`，正在分配、注销中或保留目录的已注销记录返回 `ErrState`。|
|`m.FilesInfoObserved(id, observation)`|以显式传入的一次合成观测替换默认推断。不会改变工作区状态或授予访问权。|

`files.unit` 给出组件名称、主状态、子状态和是否存在。只有主状态为 `active`、子状态为 `running` 且存在监听观测时，`files.ok` 才为真。安装记录与运行状态分别判断。普通调用依据工作区当前运行状态、主服务观测和文件组件开关推断。

通道用户和工作区用户分别展示，后者允许自定义。同步目录只给出相对名称。地址、端口和通道用户均为离线模型的元数据。授权项包括[手动登记的数字编号](LOCALACCESS.md)和合成通信区关联，指纹与主机凭据字段留空。没有创建用户、生成密钥、准备系统服务或打开监听。实际跨区操作仍需检查当前文件授权。

## 微信桥状态

`m.WXBridgeStatus(id, raw, now)` 对通信区读取一份调用方给出的合成 JSON，`now` 使用秒。缺文件用 `nil` 表示，返回 `absent`。空文件、超过 4,096 字节、无效 UTF-8 或无效结构返回 `unknown`。隔离区调用会被拒绝。

|字段|保留规则|
|---|---|
|`state`、`why`|只保留已知状态和原因，未识别的状态回退到 `unknown`，原因置空。|
|`age`|以当前秒数减 `updatedAt` 的整数秒数，未来时间归零。时间缺失、非整数或无法表示时置空。|
|`contacts`、`groups`|只保留 0 到 16 的整数。|
|`contactsBad`、`manual`|前者只保留真值，后者仅接受布尔值，保留显式的假值。|

其余字段全部舍弃。`m.PanelBridgeStatus(id, raw, now)` 仅为运行中的通信区提供嵌入卡片的状态，省略外层已有的工作区编号，并把达到十亿秒的年龄置空。调用时即时计算，未模拟面板的定时刷新和缓存。

## 合成文件与更新冲突

`ReadHomeSample` 检查给定的用户名、路径片段和合成文件属性。缺失返回 `missing`，链接或读取失败返回 `unreadable`，非常规文件、属主不符或超过调用方上限返回 `not-ours`。逻辑片段只允许 1 至 64 个 ASCII 字母、数字、点、下划线或连字符，拒绝单独的点和双点。

`workspace.NewHomeFiles(m)` 创建仅存在于内存中的测试对象。用它可以模拟状态生产者更新小文件。以下顺序能验证两个写入者之间的冲突。

1. `parts := []string{"data", "sample.txt"}` 指定一份工作区数据。
2. `rev, err := h.Write(id, parts, 0, []byte("one"))` 只允许新建。
3. `doc, err := h.Read(id, parts, 4096)` 返回独立的字节副本和当前版本。
4. `next, err := h.Write(id, parts, rev, []byte("two"))` 只在版本仍一致时替换。另一个写入者继续使用旧版本会得到 `ErrHomeConflict`。

每次调用都应先检查错误。允许的范围是 `data` 下的合成记录和通信区的 `.wxbridge/status.json`，每个工作区最多 64 项，每项最多 4,096 字节，逻辑路径最多 8 段。禁止文件与目录前缀相互遮挡。注销后复用相同编号也无法读取旧分配中的数据。文件模型的版本和写入限制用于本地测试，没有增加通用面板写文件路由，也不读取任何用户目录或凭据。

[列表与状态测试](../workspace/files_test.go) · [合成文件、格式与并发测试](../workspace/homefile_test.go)
