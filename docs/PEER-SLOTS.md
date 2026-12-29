# 微信联系人与群的固定编号

一个通讯区用两张独立的表记住号码。私聊的 `peers.json` 和群聊的 `group-slots.json` 都保存原名、正整数编号和下一个可用编号。下例的两张表分别对应私聊和群。

```json
{
  "peers": {"slots": {"原主控": 1, "值班员": 4, "已移除": 5}, "next": 9},
  "groups": {"slots": {"项目组": 1}, "next": 2}
}
```

当前名单若依次为“值班员、原主控、新联系人”，另有“项目组”，分配结果如下。

| 名单中的名称 | 接收主控确认 | 编号 | 逻辑目录 | 示例会话标题 |
| --- | --- | --- | --- | --- |
| 值班员 | 是 | `4` | `peers/4` | `ext-codex-4` |
| 原主控 | 否 | `1` | `.` | `ext-codex` |
| 新联系人 | 否 | `9` | `peers/9` | `ext-codex-9` |
| 项目组 | 否 | `g1` | `peers/g1` | `ext-claude-g1` |

主控按当前私聊顺序确定，只有私聊 1 号使用根目录。关闭私聊后没有主控。已移除的名字即使留在表中，也没有读消息、接收答复或领取文件的权限。

## 导入、换序和导出

```go
files := wxbridge.PeerSlotFiles{
    Peers:  json.RawMessage(`{"slots":{"原主控":1,"值班员":4,"已移除":5},"next":9}`),
    Groups: json.RawMessage(`{"slots":{"项目组":1},"next":2}`),
}
b, err := wxbridge.NewFromControlWithSlots(controlJSON, files)
if err != nil {
    return err
}
for _, peer := range b.PeerSlots() {
    fmt.Println(peer.Name, peer.Slot, peer.Dir, peer.Suffix, peer.Primary)
}
if err := b.ReloadControl(nextControlJSON); err != nil {
    return err
}
saved := b.ExportSlots()
```

- 先在新建的桥上装入两张表，再按已授权的准确名称和类别关联会话。API 只接收 JSON 数据，不打开目录或真实客户端。不要在活动会话中直接替换编号。
- 首次没有表时按名单顺序从 1 编号。换序保留原编号。改名使用新编号，恢复原名会取回仍保留的原编号。私聊改为同名群聊时只查群表。退群重加可以复用原编号，撤权期间的消息不会自动成为新请求。
- 私聊和群聊各保留最多 64 个名字。先给新名字编号，再按编号从小到大清除不在当前名单内的旧名字。新号码从 `max(next, 最大已有编号 + 1, 1)` 开始，历史空号不会发给新人。
- 两个名字占用同一编号时，按源 JSON 文件的键顺序保留第一个。后面的名字若仍在名单中则另取新号。读取前不要把对象转成无序映射再重新编码。布尔值、字符串、小数、零和负数均不作为已有编号。快照中的编号和下一编号会重新计算，导出时两张表均有 `slots` 和 `next`。
- `PeerSlots()` 只列在用的私聊和群。`ExportSlots()` 同时包含已移除的历史名称，应像合成会话记录一样按通讯区隔离，仅供本机状态恢复。只凭目录名或槽位号不能确认历史文件归属。

## 边界与验证

原名单按小写名称判重。当前桥另外拒绝在同一名单中显示成同一个标题的名称，例如半角 A 与全角 Ａ。先移除再单独改用另一种写法时，编号仍按原始字符串分别保留。缺省表可省略，显式提交的表要求合法 UTF-8 JSON 对象，单张最多 64 KiB，单个对象最多 1024 个键。名称最多 32 个字符。拒绝重复 JSON 键、含路径分隔符的名称和越界整数。导出目录名只取自固定前缀和编号。

在仓库根目录运行 `go test ./wxbridge -run 'TestPeerSlot|TestSlotRetention|TestStableThreads'`。测试覆盖顺序变化、同名冲突、撤权、保留上限、损坏数据和重新导入。
