# 查看主机安装选项

本页介绍功能预览。[整机导入](WORKSPACE-INSTALLED-PROFILE.md)还读取主机内存、端口预留和运行上限。仅提供功能字段的轮询会保留这些资源设置。

[只读入口](../cmd/station/zones_components.go) · [配置解析](../workspace/host_features_text.go) · [主机目录导入](HOST-FILES.md#安装选项) · [单元测试](../workspace/host_features_text_test.go)

`host-features` 可以查看离线主机当前配置，也能预览一段 `limits.conf` 文本的含义。预览不会写入配置、变更授权或启动算力站。

要对运行中的模拟主机应用安装选项，请看[第 78 组联调](ASSISTANT-HOST-REFRESH.md)。管理端通过 [fw-compat](HOSTCHECKS.md#运行中刷新安装选项) 传入本次完整配置。

## 离线复测

在仓库根目录运行 `go run ./cmd/station -offline-zones`，按顺序每行输入一个事件。

```jsonl
{"op":"host-features"}
{"op":"host-features","params":[""]}
{"op":"host-features","params":["OTHER=1\nCOMM=group, private\nCOMPUTE=native,task,script\nCOMPUTE_STATIONS=2"]}
{"op":"host-features","params":["COMM=private,private\nCOMPUTE=native\nCOMPUTE_STATIONS=02"]}
{"op":"host-features"}
```

第一行和最后一行读取 `Manager.NativeLimits()`。预置示例开启私聊、群聊、固定任务，最多三台站。第二行传入空文本，按缺省值解释，算力功能关闭。第三行的结果如下。

```json
{
  "action": "host-features",
  "comm_description": "通讯区里装了私聊、群聊",
  "compute_description": "本地算力站最多开到：固定任务、受控程序、原生运行",
  "data": {
    "comm": {"comm": true, "private": true, "group": true, "valid": true},
    "compute": {"enabled": true, "tiers": ["task", "script", "native"], "valid": true},
    "max_stations": 2
  }
}
```

第四行重复了 `private`，算力档位缺少 `task`，两项的 `valid` 均为 `false`，站点上限回退到 1。各项独立解析。请求参数可省略或传入一段文本，最多 4096 个 UTF-8 字节。多个参数、包含 NUL 或超长的文本返回 `action=error`。

## 三项配置的规则

| 键 | 未声明 | 有效值 | 重复或无效 |
|---|---|---|---|
| `COMM` | 私聊、群聊均开启 | `off`、`private`、`group` 或两者组合 | 通信关闭，`valid=false` |
| `COMPUTE` | 关闭 | `off` 或包含 `task` 的组合，另可选 `script`、`native` | 算力关闭，`tiers=[]`，`valid=false` |
| `COMPUTE_STATIONS` | 3 | `1`、`2`、`3` | 1 |

- 每个键独占一行，区分大小写。只有 LF 开始新的一行，支持 CRLF。键前及等号前只允许 ASCII 空格和制表符。无关行会被忽略，值后的行内注释会算入值。
- 值及逗号分隔项去除首尾空白，包含 Python `str.strip` 处理的 U+001C 至 U+001F。重复项、空项、未知项均无效。`off` 必须单独使用。
- 合法组合允许任意顺序。输出固定按 `private,group` 和 `task,script,native` 排列。预览生成的三行标准文本会写入回退值。运行中刷新另保留 `COMM` 和 `COMPUTE` 的无效标记，以便重启后用 `valid` 和中文说明继续排查。

## 代码接口与范围

| 原版 `workspace_ctl/features.py` | Go 接口 |
|---|---|
| `parse`、`read` | `ParseCommFeatures`、`ReadCommFeatures` |
| `value_of`、`describe` | `CommFeatures.Value()`、`CommFeatures.Describe()` |
| `parse_compute`、`read_compute` | `ParseComputeFeatures`、`ReadComputeFeatures` |
| `compute_value_of`、`describe_compute` | `ComputeFeatures.Value()`、`ComputeFeatures.Describe()` |
| `parse_compute_stations`、`read_compute_stations` | `ParseComputeStations`、`ReadComputeStations` |

`workspace.ParseHostFeatures(text)` 一次解析完整文本。`ReadHostFeatures(files)` 从内存中的 [ManagedFiles](../workspace/managed.go) 读取逻辑文件 `limits.conf`，最多读前 1 MiB，解码时替换无效 UTF-8。文件缺失或不可读时按空文本处理。`HostFeatures.LimitsText()` 返回三行规范化配置。对于手工构造的档位列表，`Value()` 按固定顺序去重，`Describe()` 按输入顺序说明。已启用且标为有效的记录若含未知档位，后者返回 `ErrInvalid`。

完整文本预览可以识别所有原版档位。[主机目录导入](../workspace/host_features.go)仍沿用旧协议，只接受这三个键、注释和空行，最多 4096 字节，要求有效 UTF-8 且不含 NUL。它保留旧版空白处理规则，拒绝 `script` 和 `native` 档位。预览中看到这些名称不会获得对应执行能力。

## 对照结果

离线对照调用了留存的 10 个原版函数和 `runner.Files.read_text`，用内存假文件模拟缺失、无权限、目录、截断和解码错误。共 **2474 组，全部一致**，其中 2398 组为文本解析，48 组为反向取值和描述，28 组为文件读取。原版部署文件和私有对照驱动未放入公开仓库。

公开测试可从仓库根目录执行。

```sh
go test ./workspace -count=1 -run '^TestHost(Feature|ProfileInstallation|LowerLimit)'
```
