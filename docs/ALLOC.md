# 离线分配工作区

[管理器](../workspace/manager.go)的 `Allocate` 和 `Create` 与[两轮清点入口](../workspace/alloc.go)共用 `InventoryReport.NextSlot` 和写入路径。前者把一条记录留在 `allocating`，后者继续模拟配置，最终进入 `stopped`。启动前的运行名额和内存总量检查另行处理。

## 一次分配

下例把一条已有路由和一个监听记录作为合成输入。两个时点都观察到它们，首个可用编号为 `ws02`，网段为 `10.200.1.0/24`，端口为 `6769`。

```go
m := workspace.New()
scan := workspace.InventorySnapshot{
    Routes:    "10.200.0.0/24 dev manual",
    Listeners: "LISTEN 0 64 [::]:6768",
}
record, err := m.AllocateObserved(workspace.CreateRequest{}, workspace.AllocationObservation{
    Scans: [2]workspace.InventorySnapshot{scan, scan},
})
```

改用 `CreateObserved` 可模拟配置完成。把第二份快照改成空清单会选中 `ws01` 和 `6768`，两次结果不同，整个请求失败。若第二份快照只多占用了 `ws08`，选中结果不变，分配可以继续。

## 判定顺序

1. 从 `CreateRequest` 和管理器的 `Limits` 校验单套核数、内存和角色。通讯区另看安装功能、合成的 `OSRelease` 及目标记录。已知 Ubuntu 版本只接受 22.04 建通讯区，读不到版本沿用部署端的宽松判定。目标须为已有工作区，拆除中、已拆除和另一通讯区均不能作为目标。
2. 在管理器锁内用同一份已有记录做两轮选择。两次 `Scans` 的端口组都要和管理器一致。编号从 `ws01` 到 `ws08`，排除已存在记录、命名空间、两份用户清单、对应的 `veth-wsNN` 和已占用网段。每组的八个工作区端口从 `6768 + 1000 × 组号` 开始，单独按升序选择。宿主和各命名空间的监听、非托管服务或脚本中的声明、保留端口和已有记录都会占用资源。保留家目录的记录仍占用编号、端口和用户名。
3. `Failed[i]` 表示第 i 轮有清点步骤失败。空文本表示成功读到空清单。第一轮耗尽仍检查第二轮，不能用空清单代替执行失败。两轮必须选出相同的非空组合。
4. 指定用户名时先查记录，再查合成用户和组。调用方提供 `UserLookup: &[2]int{2, 2}` 表示两者都不存在。返回码 0 表示冲突，其他非 2 值或缺失观察表示步骤失败。
5. 请求的 `RequireMihomo`、当前默认出口 `DefaultEgress` 或曾经设置过默认出口 `DefaultWasSet` 任一为真，记录就保留 `EgressPending`。只在所有检查成功后递增分配序号并写记录。

观察入口的 `AllocationError` 提供固定的 `Code`、`Step` 和 `Message`。参数、前置条件、资源耗尽和步骤失败分别为 2、3、4、6。端口组错配、非法合成文件名等模型输入错误仍可返回 `ErrInvalid`。

## 复测与边界

```sh
go test ./workspace -run '^TestAllocationObserved' -count=1
```

[三个公开测试](../workspace/alloc_test.go)覆盖四个端口组、多来源占用、复查变化、失败不写入、通讯区绑定、保留家目录和自定义账号。另在私有验收环境提取留存的 `alloc.run`、`inspect`、`select` 与相关函数，用字典文件、模拟返回码和内存记录替代宿主。1,564 组与 Go 结果一致，其中 1,112 组成功，16 组参数错误、308 组前置条件不满足、56 组无资源、72 组步骤失败。

两轮观察仅通过 Go API 显式传入。普通 CLI 和历史回放继续使用管理器已有清单。观察入口使用类型化请求，零值沿用既有默认值。比较范围为有限合成样例，未覆盖所有原始 JSON 写法、任意操作系统输出或跨进程并发。核数、内存和通讯区功能依赖管理器配置，快照中的 `Limits` 只参与保留端口选择。程序不读取宿主文件、不执行清点命令、不创建真实用户或网络资源，也不连接任何代理。
