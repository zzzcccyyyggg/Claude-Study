# 离线站文件区重开后的用量

同一显式离线目录再次打开时，已发布的普通文件要继续占用配额。原先 [OpenDiskProjects](../vmagent/disk_projects.go#L32) 能重新打开带标记的目录，[OpenFileArea](../vmagent/desktop_files.go#L34) 却从零开始计数。只重开 `FolderService` 会沿用同一份计数，无法复现这个问题。

## 实测变化

| 合成场景 | 修正前重开 | 修正后重开 |
| --- | --- | --- |
| 配额 5 字节，已发布 3 字节 | `du` 有 3 字节，用量 0，另写 3 字节成功 | 用量 3，另写 3 字节返回 `quota`，旧文件未变 |
| 已有 6 字节，重开时配额调到 3 字节 | 用量 0，还能新增 1 字节 | 如实显示 6，保留已有文件，允许缩小或删除，拒绝新增 |
| 独立站经网关查询，原有 3 字节 | 站点在线，`used_mb` 从 1 降到 0 | 保持 1，删除后及再次重开均为 0 |
| 直连 VM 的初始用量 2 MiB、上限 3 MiB、已发布 1 MiB | 只报 2，另写 1 字节成功 | 连续发布均为 3，拒绝新增，删除后恢复为 2 |

## 计数边界

- [初始化扫描](../vmagent/desktop_files.go#L62) 只访问已经逐级打开的 `.pc/offline-station`。客机项目、控制记录和 `.pc/offline-parts` 等兄弟目录均不参与。只读取目录项和文件元数据，不打开正文，不清理任何旧文件。
- 沿用 [du](../vmagent/folder.go#L209) 和 [InternalLeaf](../station/folder.go#L92) 的规则。每个普通路径按逻辑长度计一次，两个指向同一内容的硬链接分别计入。点开头的普通文件、隐藏目录、合法的 `.part` 文件均计入。跳过符号链接和特殊文件。`*.传输中`、`.result-*.tmp` 及其子树是本地保留项。
- 文件区打开时须完整扫描，不沿用交互式 `du` 的条数和时间截断。扫描报错或总数溢出会使本次打开失败。打开成功后用字节总数初始化 `AddedBytes()`，后续沿用[覆盖差额与发布](../vmagent/folder_transfer.go#L167)、[删除扣减](../vmagent/folder.go#L289)。同内容复用、改名和拒绝写入不会增加用量。
- [独立站](../cmd/station/main.go#L69) 的上限仍为 4096 MiB。[直连 VM](../cmd/vm-agent/main.go#L136) 将配置的 `initial.UsedMB` 视为文件区之外已占用的基线，上限为正时先扣掉它，剩余额度交给文件区。每次[发布状态](../cmd/vm-agent/desktop.go#L164)从原始基线加上当前文件区字节数向上取整的 MiB 值。基线不写回目录，也不累加上一次发布值。此处延续离线配置的含义。

## 原版证据及本地选择

证据取自本地归档的 `电脑端` 目录及[原始 pc 明文](../recovered/original-deployment/usr/local/bin/pc#L1966)，未运行原版程序。

| 归档位置 | 可确认的行为 |
| --- | --- |
| `layouts.json` 第 2331–2334、3499–3549 行，`IDA/compute-station-windows-amd64/station._ptr_Station.recountFolder.asm` 第 35–37、61–79 行 | `usage` 包含 `bytes` 和 `added`。`countFolder` 成功后写入新字节数并清空旧增量 |
| 同目录 `station._ptr_Station.checkQuota.asm` 第 76–86 行 | 查询 `folderUsed`，有效时比较文件夹用量加请求增量与上限 |
| `index.json` 第 7810–7823 行，Windows amd64 存档的 `countFolder.func1` 位于 `0x1405496a0` | 对普通文件的每个路径取长度并累加。跳过 `.result-*.tmp` 普通文件，另行判断“成果”目录下的解包暂存目录 |
| `index.json` 第 4722–4727 行，`isArchiveTemp` 位于 `0x1404f5840` | 检查 `.unpacking-` 前缀、26 位字母或数字 2–7 的主体和 `.tmp` 后缀 |
| 原始 `pc` 第 183–184、1966–1987 行 | 显示 `used_mb` 和 `limit_mb`，上传大文件前预估空间，同尺寸目标留给站端判断 |

本地 [ZIP 解包](../vmagent/fixed_archive.go#L219) 的暂存目录使用 `.result-*.tmp`。`成果/.unpacking-abcdefghijklmnopqrstuvwxyz.tmp` 在当前文件协议里可由普通命令合法创建，其下已发布的文件继续可见并计入用量。仅凭原版的暂存命名过滤会漏算这些文件。本地保留的 `*.传输中` 也没有据此推定为原版计数例外。

同步清点一次、遇到读取错误即拒绝打开、配置基线和现有 MiB 上取整均为本地实现选择。原版另有时间戳和增量缓存。这里没有重建其刷新时序、物理磁盘可用空间检查或多进程并发写入。专用目录由单一实例使用，外部直接变更要等下次打开文件区才能重新反映。不同版本的[开源目录统计](../internal/recoveredstation/fence/fence.go#L92)可旁证按普通路径累加，但其 MiB 换算方式不同。

## 离线复测

[无网客机的三次独立启动](PC-TRANSFER-LAB.md#三次独立启动)会保留实际文件区并重新启动网关、站端与虚拟机代理。其七次查询结果为 2、2、3、1、1、2、0 MiB。

在仓库根目录运行下列命令。

```sh
go test ./vmagent ./cmd/station ./cmd/vm-agent -run Recount -count=1 -v
```

- [文件区回归](../vmagent/file_recount_test.go)在临时目录中关闭并重建全部三层对象，验证重开、覆盖、拒绝、改名、删除、配额下降、硬链接、隐藏项和暂存边界。内存文件系统覆盖符号链接、特殊文件及中途读取失败。Windows 缺少符号链接权限时仅物理链接用例跳过。
- [独立站回归](../cmd/station/file_recount_test.go)经 `net.Pipe` 重新建立站端与网关，核对 `put`、`du`、`rm` 和真实 `station.status` 对应的 `Replay.LocalStatus()`。它读取与 `status` 相同的 `PcStatus`，避免管道关闭时仍有异步延迟探测。
- [直连 VM 回归](../cmd/vm-agent/file_recount_test.go)使用临时目录、合成请求和内存管道。重开文件区及文件服务后读取连续的 `station.status`，验证非零基线、满额拒绝和删除后的净变化。
