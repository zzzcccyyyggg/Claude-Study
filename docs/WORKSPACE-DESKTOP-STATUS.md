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

- `components` 保留所有原选择。`desktop.on` 取桌面选择，`desktop.rdpOn` 只有在桌面和 RDP 同时开启时才为真。两者都只反映配置。`installed` 依据记录的 `setupVersion >= 1`。
- `units` 按桌面、xrdp、RDP 转发排序。`novnc.deployed` 单独核对浏览器入口的单元文件。旧安装可能没有该文件。这里的 `false` 只说明副本的指定位置没有相应普通文件。
- 仍保留 `rdpPort` 和 `novncPort`。查询不会推断监听、健康度、进程状态、登录或鉴权结果，不返回单元内容、用户目录、联系人或内部地址。停止和失败记录也可查到静态信息。

## 副本的证据范围

只检查 `ABS/etc/systemd/system` 下由已校验编号推导的四个文件名。至少一个是单一链接的普通文件且四项均能判断时才追加 `desktop`。空文件也算普通文件。缺项、末级符号链接或同名目录算未发现。父路径经过链接、样本存在多个硬链接或无法核实任一项时，省略整个 `desktop`。同目录的[文件通道状态](WORKSPACE-FILE-UNIT.md)独立判断。查询只看元数据，不读取服务文件内容，不写入副本。

原版会返回实时状态，未完成安装时会返回 `installed: false` 并跳过桌面单元检查。离线查询也跳过检查，此时保留原有 `setupVersion` 和原 JSON 结构。没有本区桌面样本时同样省略 `desktop`。这是兼容旧副本的范围限制，不能由省略推断桌面未安装或不可用。

依据为归档 [lifecycle.py 的安装与开关规则](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/lifecycle.py#L37)、[桌面与 noVNC 状态](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/lifecycle.py#L593)、[单区查询](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/lifecycle.py#L648)、[state.py 的单元命名](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/state.py#L151)及 [runner.py 的普通文件判定](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/runner.py#L106)。

## 复测

```text
python -I -B -X utf8 scripts/workspace_desktop_status_compare.py --json
go test -count=1 ./workspace ./cmd/workspace-ctl -run "^TestOfflineRoot(DesktopStatus|CLI|Agent|FileUnit|RecordStatus|Component|Resize|FilesList)"
```

脚本核对归档清单后只抽取固定函数和常量。文件判断来自合成目录的内存快照，运行状态与监听查询由返回空值的桩代替。只比对原函数返回的静态字段。编译的本地命令执行 13 次查询，每次对比完整 JSON 及副本文件内容和修改时间。

- 9 次原文对照覆盖四种桌面与 RDP 开关组合、旧安装无 noVNC、同名目录、仅桌面单元、仅 noVNC 单元和通信区默认选择及失败状态。
- 4 次兼容检查覆盖缺少目录、仅有文件通道、其他编号的样本和安装前的残留文件。Go 回归另查保存开关后重开、硬链接、两种通道独立性和只读查询。符号链接分支仅在 Unix 上执行。
