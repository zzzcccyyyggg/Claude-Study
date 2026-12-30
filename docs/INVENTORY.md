# 从主机资源清单到新建工作区

原版管理命令 `host-status` 调用 `inventory.collect` 汇总占用，`allocate` 调用 `alloc.inspect` 两次清点。离线入口接受[合成观测](../workspace/inventory_flow.go)，包含命令输出文本、返回码和文件内容。所有输入都留在本地模拟环境，不查询宿主账号、网络或系统服务。

## 在三区会话中分配

在默认 `station -offline-zones` 会话中逐行输入以下两条 JSON。已有工作区 `ws01` 和通讯区 `ws02` 分别占用 6768、6769。

```jsonl
{"op":"admin","admin":{"argv":["host-status"],"payload":{"inventory":{"cpuCores":4,"meminfo":"MemTotal: 8388608 kB\nMemAvailable: 6291456 kB","limits":"HOST_RESERVE_MB=1024\nRESERVED_PORTS=6770","netns":"ws03","nsListeners":{"ws03":"LISTEN 0 8 *:6771"},"declarations":[{"kind":"unit","name":"demo.service","text":"--port=6772"}]}}}}
{"op":"admin","admin":{"argv":["allocate"],"payload":{"request":{},"inventory":{"scans":[{"cpuCores":4,"meminfo":"MemTotal: 8388608 kB","limits":"HOST_RESERVE_MB=1024\nRESERVED_PORTS=6770","netns":"ws03","nsListeners":{"ws03":"LISTEN 0 8 *:6771"},"declarations":[{"kind":"unit","name":"demo.service","text":"--port=6772"}]},{"limits":"RESERVED_PORTS=6770","netns":"ws03","nsListeners":{"ws03":"LISTEN 0 8 *:6771"},"declarations":[{"kind":"unit","name":"demo.service","text":"--port=6772"}]}]}}}}
```

第一条读取 `data.capacity` 和 `data.occupied`。主机内存 8192 MB，扣除 1024 MB 后可分配 7168 MB，当前可用 6144 MB。这里省略了系统、软件包等准备检查的输入，`prepared` 可为 `false`。第二条按相同的占用情况重新检查两次。已有 `ws03` 命名空间、保留端口 6770、分区监听 6771 和声明端口 6772，因而得到 `ws04`、`10.200.3.0/24`、6773，状态为 `allocating`。

若要验证失败，先在新会话中给第二次清点加上 `"exitCodes":{"ns:ws03":124}`。分配会报第 6 类错误“清点资源”。改为只加 `"links":"2: veth-ws04@if8:"`，前后可用编号变化，分配会报第 4 类错误“分配”。两者都不写工作区记录。

## 观测、配额与失败处理

- `Manager.CollectInventory` 用当前记录计算容量。`HostStatusSnapshot.Inventory` 接收同一结构，避免与外层平铺清单混用。只读采集仍解析非零返回码附带的输出。涉及分配的探测失败时，该报告的 `NextSlot` 也会拒绝选址。
- `exitCodes` 缺省表示合成探测成功。接受 `netns`、`links`、`addresses`、`routes`、`listeners`、`directoryUsers`、`ns:<命名空间>`、`running`。仅清单内的命名空间参与清点。`running` 只影响状态统计。没有观察值的文本按空文本处理。
- `AllocateInventoryJSON` 拆分创建请求和观测，先按第一份观测校验 CPU 核数、总内存与预留内存。通讯区再检查功能开关、系统版本与目标。管理器原有资源和功能约束仍有效。`MAX_RUNNING`、`MAX_SHARED`、已承诺内存和当前可用内存参与容量展示，运行限制由启动流程另行判断。观测不会改写管理器持久限额。
- `scans` 必须恰好两份，端口组与管理器一致。两次独立选择的编号和端口一致才会预留。自定义用户名还需要 `userLookup` 两个模拟返回码，依次代表用户与同名组，均为 2 才表示未占用。`CreateInventoryJSON` 额外模拟配置完成，最终为 `stopped`。详见[分配规则](ALLOC.md)。
- Go 调用方可用 `(*ManagedFiles).InventorySource` 在同一把读锁下读取逻辑文件 `limits.conf`、`meminfo`、`users` 和 `unit/`、`sbin/`、`bin/` 下的声明。每份文件最多读前 1 MiB，跳过链接、不可读项和非普通文件，按目录及文件名排序。合成用户只需填写模拟的工作区编号，避免放入真实账户数据。
- `ParseInventoryListeners` 保留行序、地址、端口和原行，`Wildcard()` 识别通配绑定。只有当前端口组内的端口号进入清单。旧平铺快照保留原解析方式，新增入口还支持 Unicode 十进制端口与多种分行符。

## 已有快照接口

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
go test -count=1 ./workspace -run '^Test(Inventory|AllocationObserved|HostStatus)'
```

[新增用例](../workspace/inventory_flow_test.go)覆盖四组端口、内存目录、清点失败、参数顺序、创建工作区和绑定通讯区。另用留存原函数和内存输入逐组核对清单、容量、监听行及分配结果，493 组均一致，其中 129 组使用合成目录。173 组分配成功，24 组参数错误，108 组前置条件不满足，40 组没有可用组合，148 组清点或查询失败。对照范围不含真实命令、真实进程竞争或系统安装。
