# 隔离区、通讯区与算力站

[返回首页](../README.md) · [控制面源码](../workspace) · [路由测试](../workspace/routes_test.go)

一个 `workspace.Manager` 表示一台合成服务器。隔离区的角色为 `work`，通讯区为 `comm`。通讯区创建时指定一个实际存在的隔离区。两个通讯区可以有同名联系人，联系人也可能恰好叫 `ws02`。程序始终从通讯区的配属记录取得目的地。

在仓库根目录执行 `go test -count=1 -v ./workspace`。[双租户用例](../workspace/routes_test.go)给两个通讯区设置了相同备注。第一个通讯区请求访问第二个隔离区时，程序应拒绝。销毁隔离区后，即便新工作区取得原编号，旧通讯区也无法重获原授权。

## 调用顺序

|步骤|调用与效果|
|---|---|
|建立配属|用 `m := workspace.New()` 创建实例。先 `m.Create(workspace.CreateRequest{})` 得到工作区 w，再 `m.Create(workspace.CreateRequest{Role: workspace.Comm, Target: w.ID})` 得到通讯区 c。两次调用都返回记录和错误。|
|启动与授权|依次检查 `m.Start(w.ID)`、`m.Start(c.ID)`、`m.EnableLink(c.ID)` 和 `m.Pair(c.ID)` 的错误。开通可以先于启动，配对要求双方运行。|
|设置名单|调用 `m.SetContacts(c.ID, contacts, groups)` 或 `m.SetContactsJSON(c.ID, raw)`。用 `m.ControlJSON(c.ID)` 取得供 `wxbridge.NewFromControl` 使用的数据。|
|检查消息|私聊调用 `m.Resolve(c.ID, "主控", "")`，群聊调用 `m.Resolve(c.ID, "协作群", "组员甲")`。返回的 `Route.WorkID` 来自配属，`Agent` 是默认智能体。私聊中的智能体切换由桥维护，工作区保持原样。|
|登记站点|仅对工作区调用 `m.SetStations(w.ID, "single", []workspace.Station{{Slot: 1, Online: true}})`。传入各行代表已配对的模拟站点。|
|分派与撤销|消息进入前重新核对名单，再用 `m.RouteStation(c.ID, route.WorkID, 0)` 核对实时授权和站点可用性。`m.DisableLink(c.ID)` 同时清除开通和配对标志。旧 Route 仅供观察。|

以下名单可交给 `SetContactsJSON`。群里的助手不会接收自己发出的消息。

```json
{
  "contacts": [{"name": "主控", "agent": "claude"}],
  "groups": [
    {"name": "协作群", "self": "助手", "members": ["组员甲", "组员乙"], "agent": "codex"}
  ]
}
```

## 影响可用性的变化

- `Allocate` 预留编号和端口，`Provision` 把记录推进到停止状态。`Create` 连续执行这两步。`History` 可以观察中间状态。`Destroy(id, true)` 保留编号、用户名和端口，`Destroy(id, false)` 释放记录。
- `Start` 在同一把锁内检查名额和内存。工作区按独占内存之和计量，通讯区另计运行名额，启动要求可用内存至少达到其设定内存的 5/6 向下取整再加 512 MiB。默认通讯区运行名额为 1。两个通讯区同时运行可使用 `NewWithLimits(Limits{MaxShared: 2})`。
- `Observe` 接收人工给定的服务观测。即使记录显示失败，只要主服务仍在运行，资源就继续计入占用。停止会使路由暂时不可用。修改目标端口会使配对失效。
- `SetFeatures` 可单独关闭私聊或群聊。已有名单保留，关闭期间禁止更改对应名单。停用私聊时输出显式的 `private:false` 和空数组，避免桥回退到默认联系人。
- `SelectStation(w.ID, 0)` 返回已选站点，已选编号不再配对时使用最小配对编号。掉线、暂停、到期时保留原选择，`RouteStation` 拒绝分派。单站模式用 `UseStation` 切换，当前站点有排队、运行或取消中的任务时拒绝切换。多站模式允许临时指定其他已配对编号。
- 传文件与发消息有各自独立的状态。`SetFileLink` 记录模拟文件通道状态，`AuthorizeFiles` 复查目标、组件、通道与运行状态。

## 资源调整

参见[分配前的两轮清点](ALLOC.md)和[实际内存样本、调额与重连](WORKSPACE-RESOURCES.md)。

`m.SetResources(w.ID, 3, 4097)` 返回改动后的编号、核数、内存和错误。也可将 `{"cpus":3,"memoryMB":4097}` 的字节交给 `m.SetResourcesJSON(w.ID, raw)`。请求限 512 字节，两项必须同时给出正整数。核数上限取整机核数与 1,024 中的较小值。内存至少 1,024 MiB，上限取扣除预留量后的整机容量与 16 TiB 中的较小值。

只有停止或失败的工作区能调整。停止时相同配置会返回 `ErrState`，失败时允许用原值重试。成功后状态不变，再次启动才会核算其他工作区占用及通讯区可用内存。例如两套工作区可以各自配置 5,120 MiB，在总可分配量只有 7,168 MiB 时无法同时启动。

用 `m.ResizeWithUnits(id, cpus, memoryMB, before)` 可以另外传入合成的服务、资源组及文件通道快照。仅更新已存在、数值改变且归工作区管理的单元。以上例计算，主服务和资源组的 CPU 配额为 300%，内存软限 3,414 MiB、硬限 4,097 MiB，文件通道上限 1,024 MiB，三者任务数上限均为 1,536。快照归调用者保存。写入冲突、模拟重载失败和提交失败均返回原快照，管理器中的配置保持不变。[调整与回滚测试](../workspace/resize_test.go)

## 环境检查

`workspace.CheckPlatform(release, machine)` 只读取调用者给出的版本描述和架构字符串。以下是离线模型的版本规则。

|合成环境|隔离区|通讯区|
|---|---|---|
|Ubuntu 22.04，x86_64|允许|允许|
|Ubuntu 24.04 或 26.04，x86_64|实验性支持|拒绝|
|其他架构、系统或无法识别的版本|拒绝|拒绝|

单独的通讯区版本条件 `CommVersionAllowed` 在没有版本信息时不会拦截。需要完整检查时使用 `m.CreateChecked(req, release, machine)`，它还要求整机版本和架构通过，拒绝时不分配编号。原有 `Create` 不检查环境。此处未检查已安装软件或服务是否就绪。[环境测试](../workspace/preflight_test.go)

## 实现范围

[分配与记录](../workspace/manager.go)、[状态迁移](../workspace/lifecycle.go)、[参数](../workspace/requests.go)、[名单](../workspace/contacts.go)、[路由](../workspace/routes.go)及[站点](../workspace/stations.go)全部由 Go 标准库实现。主机容量、运行观测和站点状态均为模拟输入。示例主机设为 8 核、16384 MiB，预留 768 MiB，工作区运行名额为 4。没有系统探测、真实防火墙、转发、证书、进程部署、用户目录或持久化。重建 Manager 会清空本次记录。
