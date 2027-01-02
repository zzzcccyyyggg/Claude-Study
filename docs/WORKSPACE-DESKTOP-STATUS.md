# 离线查看桌面与远程入口

管理员关闭桌面后，记录里的 RDP 开关可能仍为开启。重新启用桌面时，这个选择会继续生效。用合成副本的绝对路径替换 `ABS`，查询保存的开关和对应的服务文件。

```text
workspace-ctl --offline-root ABS -- status ws01
```

响应的 `data.scope` 仍为 `offline-record-only`。下面节选自桌面关闭、RDP 选择保留且副本中已有四份服务文件的结果。

```json
{
  "components": {"desktop": false, "rdp": true, "files": true},
  "desktop": {
    "installed": true,
    "on": false,
    "rdpOn": false,
    "units": [
      {"name": "ws01-desktop.service", "present": true},
      {"name": "ws01-xrdp.service", "present": true},
      {"name": "ws01-rdp.service", "present": true}
    ],
    "novnc": {"deployed": true}
  }
}
```

- `components` 保留所有原选择。完成过安装后，`desktop.on` 取桌面选择，`desktop.rdpOn` 只有在桌面和 RDP 同时开启时才为真。两者都只反映配置。
- `desktop.units` 按桌面、xrdp、RDP 转发排序。`desktop.novnc.deployed` 单独核对浏览器入口的单元文件。主服务的顶层 `units` 和文件通道的 `files` 各自独立。
- 仍保留 `rdpPort` 和 `novncPort`。查询不会推断监听、健康度、进程状态、登录或鉴权结果，不返回单元内容、用户目录、联系人或内部地址。停止和失败记录也可查到静态信息。

## 副本的证据范围

先检查副本内的 `ABS/etc/systemd/system`。没有这个目录、父路径经过链接或目录不可核实时，保留旧副本的响应结构，省略 `desktop`。省略表示这次没有可用的桌面样本。能打开可信目录时，按以下顺序判断。

| 记录和副本 | 返回的 `desktop` |
| --- | --- |
| `setupVersion` 缺失或为 0 | `installed`、`on`、`rdpOn` 和 `novnc.deployed` 均为 `false`，`units` 是 `[]`。跳过四个文件名，即使有残留文件也一样。 |
| `setupVersion >= 1`，目录为空、只有其他编号或其他服务文件 | `installed: true`，按已保存的配置给出两个开关。三个 `present` 和 `novnc.deployed` 都为 `false`。 |
| `setupVersion >= 1`，桌面关闭 | `installed: true`，`on` 和 `rdpOn` 为 `false`。仍逐一检查四个文件，保留原来的 `components.rdp`。 |
| `setupVersion >= 1`，某个桌面文件有多个硬链接或读取元数据失败 | 整个 `desktop` 省略。仍独立判断[主单元](WORKSPACE-CORE-UNITS.md)和[文件通道](WORKSPACE-FILE-UNIT.md)。 |

例如，已安装的工作区只备份了文件通道单元，依旧可以看到桌面开关。此时四个文件标记均为 `false`，它们只能说明副本中未找到相应的普通文件，无法证明原机器已卸载桌面。查询只检查由已校验编号推导的文件名。空文件算普通文件。末级符号链接、同名目录和缺项算未发现。查询不读取单元内容，不创建写锁，不改写清单或索引。

原版 [state.py 第 491 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/state.py#L491) 将缺失的安装版本按 0 处理。[lifecycle.py 第 37–44 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/lifecycle.py#L37) 用该版本判断安装，缺失的开关默认开启。[第 593–640 行](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/lifecycle.py#L593) 在安装前直接返回空单元列表，安装后查询全部四项，没有要求至少找到一个文件。文件名取自 [state.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/state.py#L151)，普通文件依据 [runner.py](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/runner.py#L106)。缺目录和共享文件时省略是离线副本的保守限制。

## 复测

```text
python -I -B -X utf8 scripts/workspace_desktop_status_compare.py --json
python -I -B -X utf8 scripts/workspace_core_unit_compare.py --json
python -I -B -X utf8 scripts/workspace_file_unit_compare.py --json
python -I -B -X utf8 scripts/workspace_record_status_compare.py --roundtrip --json
python -I -B -X utf8 scripts/workspace_component_compare.py --roundtrip --json
go test -count=1 ./workspace ./cmd/workspace-ctl
```

脚本核对归档清单后只抽取固定函数、常量和普通文件判定表达式。文件判断来自合成目录的内存快照，运行状态与监听查询由返回空值的桩代替。每次查询核对完整的离线 JSON 和副本字节、修改时间。

- Windows 实测桌面专项 24 次。20 次直接核对原函数字段，含已安装但四项均未找到 8 次、安装前 3 次、保留部分或全部单元 9 次。其余 3 次核对无目录或目录位置为普通文件的兼容输出，1 次核对已安装且文件共享时保留未知。
- 主单元 22 次、文件通道 23 次均通过。另用不含单元目录的合成副本核对状态和组件设置，站端导入、导出、重开后各为 4、19、19 个文件，查询不改变索引。
- 新增 `TestOfflineRootDesktopStatusNegativeSamples`、`BeforeSetup` 和 `NegativeSymlinks` 三项。Windows 跳过最后一项，原有测试中的符号链接分支也只在 Unix 检查。无网 Linux 客机已实跑三项检查，包括符号链接。
