# Linux 客机的文件系统安装与核验

[返回首页](../README.md) · [整机导出](HOST-FILES.md) · [运行时生命周期审计](HOST-LIFECYCLE-AUDIT.md) · [隔离区待办](../TODO.md#p0-实机联调)

本版把一份已校验的整机导出展开为独立目录。目录包含锁定的账号文件、工作区和通信区的家目录、通信控制文件、文件访问权限、算力站配置及运行目录。适合查验两组工作区能否各自读取本区材料，以及文件账号能访问哪些路径。

整个过程不改客机当前的 `/etc/passwd`，不执行导入的服务配置，不启动系统服务。生成的目录不含内核、基础系统和程序，无法单独开机。

## 直接复测

在仓库根目录用 Go 1.26+ 和 Python 3.10+ 执行。普通预览可在 Windows 或 Linux 运行，不需要管理员权限。

```sh
python scripts/host_install.py
```

脚本先创建两对工作区和通信区，给乙区发送一份合成附件，再依次关闭、恢复服务并重新授权。它对四次导出分别预览两遍，比较清单与原文件，检查错误摘要会被拒绝。输出的 `shared=7` 指首份清单中 7 个带共享权限的文件或目录。

要实际检查属主与 ACL，在**一次性 Linux 客机**内使用 root、支持 POSIX ACL 的文件系统和私有临时目录。以下命令只生成临时测试目录，结束后清理。

```sh
python scripts/host_install.py --install-in-guest
go test -count=1 ./internal/hostinstall
go test -count=1 ./cmd/station -run '^TestHostInstall'
```

脚本可用 `--station /绝对路径/station` 复用已有程序。客机流程另核对四份安装结果与预览一致、重复安装被拒、文件被改动后核验失败且保留现场。

## 检查指定导出

先用 [面板保存模式](PANEL-STORE.md) 创建带工作区的测试存档，关闭占用它的进程。以下路径是示例，假定客机已准备好 root 所有的私有目录 `/fixture` 和同一用户创建的存档 `/fixture/store`。

```sh
station -offline-host-export /fixture/store /fixture/source
station -offline-host-plan /fixture/source
station -offline-host-install /fixture/source /fixture/image
station -offline-host-verify /fixture/source /fixture/image
station -offline-host-repair /fixture/source /fixture/image
station -offline-host-remove /fixture/source /fixture/image
station -offline-host-upgrade /fixture/old /fixture/new /fixture/image
```

- 输入可用普通导出或 [通信区角色导出](COMM-ROLE.md)。含历史备份须先按[迁移指南](HOST-FILES.md)恢复，保留备份直至所有未决回执已核对。安装清单不会复制 `study/` 的迁移数据。
- Linux 上源目录及子目录须由当前用户持有，权限为 `0700`，文件为 `0600`。目标须使用独立、规范的绝对路径。安装要求目标不存在，父目录由 root 持有且组和其他人不可写。拒绝链接跳转和源、目标嵌套。
- 安装先在同一父目录暂存，完成写入、授权和核验后改名发布。普通错误会清理本次暂存目录。核验只读，适用于刚生成的静态目录，运行中产生的额外文件也会被判为变化。
- `-offline-host-repair` 只在整棵目录的类型、清单和文件字节仍完全一致时运行。它使用不跟随链接的文件描述符恢复属主、模式和 POSIX ACL，不改写文件正文。发现新增、缺失、链接、硬链接或内容变化时先拒绝，内容变化不会被覆盖。修复完成后会再次完整核验。
- `-offline-host-upgrade` 同时接收旧导出、新导出和已安装目录。它先按旧导出完整核验现有目录，再在同一父目录生成新目录，核验通过后原子换名。换名或新目录复核失败时恢复旧目录。新目录已经发布而旧回退目录清理失败时保留该隔离目录供审计，并返回错误，不覆盖新目录。此入口只处理静态演练目录，不迁移运行中产生的文件，不创建账号、挂载或系统服务。
- `-offline-host-remove` 只接受仍与来源清单完全一致的静态目录。它会先完成同样的只读核验，再把目录移入 `.station-remove-*` 隔离名并按清单逆序删除。发现新增文件、篡改、链接或权限变化时保留现场并拒绝删除，来源目录始终不变。代码层的 `Plan.ResumeRemove` 可对已隔离目录再次核验并继续删除，非法隔离名会拒绝处理。
- `source_sha256` 是来源清单的 SHA-256。报告列出路径和身份，不包含文件正文。请使用自建测试导出，摘要只用于一致性核对。

## 权限如何分配

编号均为演练分配的合成值。下表以区号 `NN` 表示 01 至 08，用户自定义的登录名与区号分别保留。

| 对象 | 清单规则 | 核验重点 |
| --- | --- | --- |
| 工作区和通信区 | UID 与主组为 1100 加区号，家目录 `0750` | 两区各自持有家目录，通信数据另设私有目录 |
| 文件账号 `wsNNf` | 文件组件启用时使用 2100 加区号 | 数据目录及子目录有访问与默认 ACL，文件有访问 ACL。不会因此获得家目录遍历权，实际文件服务仍需受控挂载 |
| 网关账号 `wsNNc` | 有已配或待配站时使用 4100 加区号，附加对应工作区组 | 运行目录 `0750`，站点清单 `0640`。套接字另见[网关测试](GATE-SOCKET.md) |
| 管理与通信 | 管理组为 6100，状态文件 `0640`，通信控制父目录 `0700` | 重新生成每个通信区的四份固定角色配置，拒绝内容冲突 |

实现入口见 [命令分派](../cmd/station/zones_install.go)、[目录规划](../internal/hostinstall/plan.go)、[账号](../internal/hostinstall/identity.go)、[安装与核验](../internal/hostinstall/install_linux.go) 和 [ACL](../internal/hostinstall/acl_linux.go)。

## 显式目标根的执行计划

`internal/hostinstall.BuildExecutionPlan` 接收一个显式绝对目标根和已经解析的 `workspace.Command`，输出固定步骤、是否会改变主机以及是否需要 root。`TargetRoot` 会拒绝当前系统根目录、相对路径、路径穿越和不安全分隔符；在真正执行前可调用 `TargetRoot.Validate`，它逐级 `Lstat` 并拒绝符号链接或非目录。该 API 只生成计划，不运行命令、不调用 systemd、不创建账号、不改网络或挂载。真实平台执行器仍须在一次性 Linux 主机上显式接入并单独核对权限。

仓库还提供 `internal/hostinstall.Executor`。它要求显式注入 `StepRunner`，再次验证固定步骤和目标根，并在后续步骤失败时按逆序调用回滚。`NewExecutor(runner, false)` 不允许任何主机变更；启用变更还要求 Linux、root 和 `allowMutation=true`。runner 不接受 shell 字符串，只能由平台适配器把固定步骤绑定到受信参数数组。现有 fake runner 只验证接线和回滚顺序，未接入真实账号、挂载、配额、systemd 或网络命令。

回滚使用独立的清理 context。即使后续步骤因调用方取消而失败，已经完成的变更仍会按逆序回滚，默认清理上限为 30 秒，可通过 `ExecutorOptions.RollbackTimeout` 显式缩短。清理失败会在回执中标记 `rollbackError`，并保留原始失败原因。

仓库现在另提供一个显式的 `LinuxStepRunner`。它只绑定可审计的绝对 argv，并且目前执行目标根目录存在性、一级文件清单、`host-clean scan`，以及主机包、通信包、防火墙、端口组、开放端口文件、文件服务目录和 DNS 文件的固定存在性检查。后七项只证明指定的受管文件可读或目录存在，不解析版本、规则、监听状态或网络连通性，结果仍需由上层报告和真实验收补充。未完成的账号、systemd、挂载、配额和网络变更步骤会返回固定的“不支持”错误，不会退回 shell。默认入口仍然不执行主机动作。需要在一次性 Linux 测试机上明确使用 root 调用：

```sh
go run ./cmd/workspace-ctl --apply-target /fixture/host-root -- host-status
go run ./cmd/workspace-ctl --target-root /fixture/host-root --apply host-status
```

`--apply-target` 和 `--target-root ... --apply` 是唯一的内置执行入口。输出的 `linux-apply` JSON 会在 `files-list` 和 `host-clean` 的固定 `find` 步骤中增加 `report.readOnlyEntries`，其中只有相对目标根的路径，其他步骤的原始命令输出仍会丢弃。Windows、非 root、目标根不存在、计划步骤未绑定或任一步失败都会返回错误并保持默认的无副作用边界。当前 runner 尚未实现真实账号、服务、网络、挂载或配额生命周期，这些缺口仍按 [`TODO.md` 的 H1、H2、H3、H4、S7](../TODO.md#p0-实机联调) 验收。

命令行也提供同样的无副作用边界

```sh
go run ./cmd/workspace-ctl --plan-target /fixture/host-root -- set-port ws02 7768
```

它会输出 `offline-target-plan` JSON 和固定步骤。目标目录可以尚不存在，计划不会创建目录或读取主机。真实执行仍需独立 runner，并继续按 [`TODO.md` 的 H1、H2、H3、H4、S7](../TODO.md#p0-实机联调) 验收。
