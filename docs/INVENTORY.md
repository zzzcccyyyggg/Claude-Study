# 宿主资源清单与容量预览

`workspace.SummarizeInventory` 只解析显式传入的合成文本和工作区记录。它不读取宿主文件、查询用户或进程，也不调用系统命令。`m.HostInventory()` 在同一把读锁下读取内存管理器的限额、记录和服务状态，返回相同结构。管理器未持有的外部监听、路由和文件声明保持为空。

在 `station -offline-zones` 中输入 `{"op":"admin","admin":{"argv":["host-status"]}}` 可读取 `Manager.HostStatus()`。响应中的 `data.capacity` 和 `data.occupied` 与管理器清单一致，另含当前功能档位、依赖和[主机准备检查](HOST-STATUS.md)。默认九项检查使用合成就绪样例。要复测缺项，可在 `admin.payload` 中传入完整的 `HostStatusSnapshot`，其中清单字段与诊断字段并列。此次观察不会改动管理器。

## 离线示例

```go
s := workspace.InventorySnapshot{
    CPUCores:  8,
    NetNS:     "ws01 (id: 4)",
    Listeners: "LISTEN 0 1 [::]:6768",
    Limits:    "MAX_RUNNING=4\nRESERVED_PORTS=6769",
    MemInfo:   "MemTotal: 8388608 kB\nMemAvailable: 3145728 kB",
}
records := []workspace.Record{}
report, err := workspace.SummarizeInventory(s, records)
if err != nil {
    panic(err)
}
id, port, err := report.NextSlot(records)
if err != nil {
    panic(err)
}
fmt.Println(id, port) // ws02 6770
```

第一个命名空间已占用，端口 6768 在监听，6769 留作保留。编号与端口各自从最小可用值开始。样例中总内存为 8192 MB，扣除默认预留的 768 MB 后可分配 7424 MB，当前可用内存为 3072 MB。

## 输入及输出

| 快照字段 | 处理规则 |
| --- | --- |
| `NetNS`、`NSListeners`、`Listeners` | 按命名空间清单筛选分区监听，取每行第 4 列本地端点最后一个冒号后的端口，支持 IPv4、IPv6 和通配符。 |
| `Addresses`、`Routes`、`Links` | 识别 `10.200.N.x` 的子网编号，以及 `veth-wsNN@if...` 的链路名。可以单独用 `HostAddresses`、`LinkNames` 提取排序去重的地址、链路。 |
| `Users`、`DirectoryUsers` | 仅需合成用户名，每行一条。前者出现在 `occupied.users`，后者只参与选址。 |
| `Declarations` | 每项传 `Kind`、`Name`、`Text`。仅接受 `unit`、`sbin` 和 `bin` 类别，`unit` 限 `.service`。忽略非普通文件、空文本和前五行带管理标记的条目。`declaredBy` 中的路径仅作来源标签。 |
| `PortGroup`、`Limits` | 组号 0 至 3，起始端口为 `6768 + 1000 × 组号`。清单统计 12 个端口，选址和保留限前 8 个。限额识别 `MAX_RUNNING`、`MAX_SHARED`、`HOST_RESERVE_MB`、`RESERVED_PORTS`。 |
| `CPUCores`、`MemInfo`、`Running` | 显式 CPU 核数、以 kB 表示的 `MemTotal` 和 `MemAvailable`、已启动服务清单。服务行首列为 `wsNN.service`。 |

`SummarizeInventory` 的输出由 `occupied` 和 `capacity` 两部分组成。运行数量按去重后的活动服务计数，通讯区单列为 `sharedRunning`。普通工作区只要服务活动，或记录为启动中、运行中、停止中之一，即计算一次已承诺内存。通讯区与无记录服务不计入该内存。旧记录未设内存时采用 3072 MB。传入 `nil` 记录表示清单不可用，`memCommittedMB` 为 `null`，传入明确的空切片则为 0。

`NextSlot` 仅预览，不预留资源或修改管理器。应传入同一时点的记录，包含已保留的工作区。保留端口配置无效时摘要显示空列表，预览返回 `ErrInvalid`。编号或端口耗尽时返回 `ErrCapacity`。JSON 报告不含链路等临时选址信息，反序列化后应从输入快照重新计算。实际创建仍由现有管理器负责。

## 回归

```sh
go test -count=1 ./workspace -run '^TestInventory'
```

用例覆盖合成清单、端口组边界、缺失值、工作区与通讯区的容量统计和内存管理器的只读隔离。
