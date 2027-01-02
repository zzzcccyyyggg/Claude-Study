# 从副本查看工作区共用的主机信息

`workspace-ctl --offline-root ABS -- status ws01` 读取指定工作区的记录。将 `ABS` 换成合成副本的本地绝对路径。有可读样本时，原来的 `data` 下多一项 `identity.facts`，可以把工作区配额与样本中的主机容量分开看。`data.scope` 仍是 `offline-record-only`。

例如，副本的 `proc/cpuinfo` 含四个不同的 `processor` 编号，`proc/meminfo` 含 `MemTotal: 8388608 kB`，其余样本缺失。此时 `data.identity` 为

```json
{
  "facts": {
    "hostname": null,
    "kernel": null,
    "os": null,
    "cpuModel": null,
    "hostCpus": 4,
    "hostMemoryMB": 8192,
    "hostTimezone": null
  }
}
```

工作区的 `cpus`、`memoryMB` 和 `memoryNow` 不受影响。工作区、通信区和仍在清单内的已停止、失败或拆除记录读取同一批样本。主机时区与工作区独立设置的时区可不同。

## 依据和边界

[原版 lifecycle.status](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/lifecycle.py#L703) 调用 [identity.status](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/identity.py#L251)。离线命令只保留 [facts 及四个纯解析函数](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/identity.py#L204) 能说明的共用信息。不会读取或返回 `machineId`、`hostMachineId`，也不会把工作区环境配置当作主机信息。以下相对路径全部位于显式副本内。

| 样本 | 字段和规则 |
| --- | --- |
| `proc/sys/kernel/hostname`、`proc/sys/kernel/osrelease`、`etc/timezone` | `hostname`、`kernel`、`hostTimezone` 只取第一行，保留空首行的含义。去除两端空白后为空、超过 120 个 Unicode 码点或含小于 32 的控制字符或 DEL 时返回 `null` |
| `etc/os-release` | `os` 取首个行首为 `PRETTY_NAME=` 的值，去外部空白和双引号后按首行规则清洗。样本路径来自 [config.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/config.py#L130) |
| `proc/cpuinfo` | `cpuModel` 取第一个以 `model name` 开头的行中首个冒号后的文字。第一条失败时不改用后面的值 |
| `proc/meminfo` | `hostMemoryMB` 取首个完整符合 `MemTotal:`、至少一个空白、1 到 12 位十进制数字、单个空格和 `kB` 的行。数值除以 1024 向下取整，显式零仍为零。该规则比 `host-status` 的容量解析更严格 |

**核数属于离线替代。** [原版 Files.cpu_count](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/runner.py#L120) 使用运行环境。这里与[离线主机容量查询](WORKSPACE-HOST-STATUS.md)共用 [offlineProcessors](../workspace/offline_resize.go#L14)，仅统计完整、有效 UTF-8 的 `proc/cpuinfo` 中不重复的非负 `processor` 编号。样本未提供、被截断、编号为空或重复、含无效编号时，`hostCpus` 为 `null`。不会回退到执行命令的电脑。

[读取实现](../workspace/offline_identity_facts.go)遵循 [Files.read_text](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/runner.py#L82) 的每文件 1 MiB 前缀和 UTF-8 替换解码。离线额外限制为固定路径、逐层目录检查及单链接普通文件。无法核验的目录、符号链接、硬链接和无关文件不作为样本。六份样本全缺失或不可信时沿用旧回包，省略 `identity`。有一份可信空文件时返回七项 `null`。已有索引与历史文件只作为原有副本内容保留，查询不改写它们，也不代表索引已经通过导入校验。

## 复测

```sh
go test -count=1 ./workspace -run '^TestOfflineRootRecordStatusFacts'
python -I -B scripts/workspace_status_facts_compare.py --json
python -I -B scripts/workspace_record_status_compare.py --json
```

[专项脚本](../scripts/workspace_status_facts_compare.py)核对本地归档摘要后，只抽取上述纯函数和常量，用内存文件表和逐例指定的核数做原文对照。脚本在临时目录禁下载编译 `workspace-ctl`，用合成数据逐项比较完整响应，逐次检查副本文件字节与修改时间。Windows 实测 20 次查询通过，其中原文与受控核数对照 15 组、旧回包 3 组、硬链接隔离 2 组。已有记录对照另通过 9 次查询，包含 2 次预期拒绝。

[四个 Go 测试](../workspace/offline_identity_facts_test.go)在 Windows 通过，覆盖主机与工作区区分、阈值和单位、样本前缀、硬链接及恢复。仅 `TestOfflineRootRecordStatusFactsLinks/symbolic-links` 在 Windows 跳过，Linux 下用上述同一条 Go 命令可验证副本内外的文件链接、目录链接和恢复。
