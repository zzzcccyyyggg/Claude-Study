# 通信区角色文件与整机迁移

[第 70 组联调](../scripts/assistant_role.py) · [工作区清单](WORKSPACE-STATE.md) · [微信控制目录](NATIVE-CONTROL.md) · [整机迁移](HOST-FILES.md)

从仓库根目录运行 `python scripts/assistant_role.py`，用 80 次交互、4 个会话复测两条独立配属。所有目录都建在临时目录下，程序不启动 systemd，也不读取当前电脑的真实系统配置。

## 四份文件由谁使用

每个未拆除的通信区生成四份名为 `50-workspace-comm.conf` 的配置。下表以通信区 `ws02` 为例，路径相对于快照中的 `etc/systemd/system/`。工作区没有这些文件。自定义的用户名只影响家目录，单元名称仍按编号生成。

| 子目录 | 配置 | 用途 |
|---|---|---|
| `ws02.slice.d/` | `CPUWeight=20` | 资源竞争时降低通信区的 CPU 调度权重 |
| `ws02.service.d/` | `OOMScoreAdjust=800` | 内存耗尽时提高该服务被选中回收的倾向 |
| `ws02-setup.service.d/` | 同一内存设置和 `WS_ROLE=comm` | 指明使用通信区的安装流程 |
| `ws02-desktop.service.d/` | 同一内存、角色设置及 `BindReadOnlyPaths` | 将本区控制目录以只读方式映射给桌面 |

桌面配置的来源是 `/etc/workspace-mgr/wxbridge/ws02`，目标为桌面私有的 `/tmp/.wxbridge-control`。这两个绝对路径只出现在配置正文里。迁移程序从快照的相对目录读取数据，不会跟随正文去访问主机文件。

通信区 `ws04` 的另外三份正文可以与 `ws02` 相同，桌面绑定必须指向它自己的控制目录。导入时以主机清单中的角色和编号逐份重建预期内容。只要发现错绑、缺件、未登记编号、工作区名下出现配置或多余文件，整组拒绝。重新计算摘要也不会改变这一步的结果。

## 在独立目录间操作

以下命令以已有的离线会话目录 `store` 为来源。输出目录必须尚不存在。示例使用 Windows PowerShell，每行都是独立的一次转换。

```powershell
.\station.exe -offline-host-role-export store native-roles
.\station.exe -offline-host-role-import native-roles restored
.\station.exe -offline-host-role-backup store full-roles
.\station.exe -offline-host-role-import full-roles replayed
.\station.exe -offline-host-role-sync native-roles checked-copy
```

- **原格式与完整备份。** 角色导出在原有整机目录中加入角色文件，索引增加 `with_roles: true`。备份还带会话历史，恢复时必须从历史重新生成相同的目录。原有 `-offline-host-export` 和 `-offline-host-backup` 仍输出旧格式。
- **校验与恢复。** `-offline-host-role-import` 要求角色配置，`-offline-host-import` 兼容新旧两种目录。普通恢复在核对完整配置后，仅把基础目录写进[当前版本的种子](STORE.md)。下次按当时的清单重新生成角色文件。第 28 版旧程序无法直接打开第 29 版种子。要用旧版复测，请由它自行导入普通的整机导出目录。纯原生目录可以没有本地 `study/` 索引，不能混用其他会话留下的索引。
- **生成和修复。** `-offline-host-role-sync` 也接受旧导出目录。新目录中重新生成缺少的配置，修正有管理标记的旧单元、名单、`target-home` 和 `off`，保留独立的 `mode.json` 请求。遇到无管理标记的同名配置就停止。对于带索引的目录，修复前或修复后的整套文件必须与原始摘要一致。同步不会替换源文件，也不会修复会话、附件或授权记录。
- **查看同步结果。** `updated` 列出配置或控制文件有变化的通信区。`reload_required` 只列出单元配置变化的通信区，表示原版此时需要重载服务配置。连续同步相同目录时两个列表均为空。

## 第 70 组怎样核验三区协作

1. 建立两个工作区和两个通信区，自定义四个用户名。甲区保留待确认消息，乙区保留待处理附件。检查原格式、带角色的普通导出和完整备份，一共只有八份角色文件。
2. 将乙区桌面指向甲区并更新索引摘要。两种导入都拒绝。再移走甲区名单，改变目标家目录并增加关闭标记。同步后两个区都有更新，只有乙区需要重载。结果和原始正确快照逐字节一致。
3. 恢复到新目录，移走旧存档并重启工作区。乙区助手在已配对的一号站只打包一次。甲区原来的确认提示仍可处理。即使给甲区开通文件权限，也不能领取乙区的 ZIP。
4. 冷启动后由乙区原联系人领取，核对压缩包中的文件名和全部字节，拒绝他人确认及重复领取。

## 对照范围

原版角色管理的 303 个合成场景覆盖写入 39 项、移除 73 项、旧挂载目录清理 7 项、启动准备 94 项、控制目录同步 44 项和名单刷新 46 项。核对输出字节、文件属性、错误和失败后的残留文件，包含 130 个失败分支。

[配置与移除](../workspace/role_files.go)和[启动准备与名单刷新](../workspace/role_control.go)处理内存中的文件及权限记录。真实目录迁移一律使用受限的测试目录权限。没有安装或启用服务，也未实测内核调度、实际挂载、宿主账号或桌面进程的运行结果。

[主机角色转换](../cmd/station/zones_host_roles.go) · [恢复与历史复核](../cmd/station/zones_host_restore.go) · [允许的目录形状](../wxbridge/host_tree.go) · [命令行测试](../cmd/station/zones_host_roles_test.go)
