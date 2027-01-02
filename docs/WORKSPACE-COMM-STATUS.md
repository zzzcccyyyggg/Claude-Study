# 从工作区副本核对通信软件

[主机状态](WORKSPACE-HOST-STATUS.md) · [桌面状态](WORKSPACE-DESKTOP-STATUS.md) · [核心单元](WORKSPACE-CORE-UNITS.md)

要排查通信区为什么缺少微信或 OCR 文件，先将 `COPY` 换成已有合成副本的绝对路径，在本项目的 `workspace-ctl` 下运行以下命令。

```text
workspace-ctl --offline-root COPY -- host-status
```

例如副本里的清单指定 `demo.deb`、`a.whl`、`b.whl`，缓存只有第一和第三份，桥程序也不存在。返回的 `data.commPackages` 如下。

```json
{"ready":false,"missing":["a.whl"],"wechatVersion":"1.2.3","bridgeInstalled":false}
```

缓存齐全且桥程序具备执行位时，Linux 合成副本显示 `ready=true`。这只说明样本满足原版的文件检查，无法据此判断登录状态、服务存活或实际收发。

## 对照关系

| 副本相对路径 | 可见结果 |
| --- | --- |
| `usr/local/lib/workspace-mgr/comm/comm-packages.json` | 只读上限为 1 MiB 的普通文件。空文件和清单格式错误分别返回原版两种 `problem`，同时 `ready=false`、`missing=[]`、`wechatVersion=null`。清单未提供时省略整个 `commPackages`，旧副本的返回结构保持原样 |
| `var/cache/workspace-mgr/comm/` | 按清单顺序先核对微信包，再核对每个 wheel。缺目录按空缓存处理。目录、符号链接和临时文件不计入已备文件。只检查名称和元数据，不读取包内容。Windows 还复核文件名大小写，最多枚举 32,768 个目录项 |
| `usr/local/lib/workspace-mgr/wxbridge/wxbridge` | 缺件时返回 `bridgeInstalled=false`。Linux 只检查合成普通文件的执行位，不执行。Windows 上仅凭文件存在不能推断 Linux 权限，此时不输出 `bridgeInstalled`。若缓存也齐全，`ready=null` 表示尚无法确认。仍缺包时能确定 `ready=false` |

[配置项](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/config.py#L366)指定了这三个路径。[原始主机状态](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/hoststatus.py#L249)将缺件作为提示，不用它决定工作区能否创建。[原始清单读取与状态](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/commpkgs.py#L28)只判断文件存在性和桥的可执行性。版本、文件名、地址、摘要格式和重复项由[清单解析器](../workspace/packages_comm.go)校验。状态查询不会访问清单中的网址，不下载、核验包内容、启动服务或写入副本。校验实际包内容是另一项准备操作。

[离线读取](../workspace/offline_comm_status.go)不跟随链接或信任共享硬链接。超出读取限制的清单、无法核实的缓存及目录不产生软件清单结果。桥程序的权限或归属无法判断时不推断执行状态。原版调用 [`os.access`](../recovered/original-deployment/usr/local/lib/workspace-mgr/workspace_ctl/runner.py#L97) 的真实用户、挂载点和访问控制条件仍待实机核验。

## 复测

```powershell
python -I -B -X utf8 scripts/workspace_comm_status_compare.py --json
go test -count=1 ./workspace -run '^Test(OfflineRootHostStatusComm|HostStatus|CommManifest|CommPackage)'
```

[对照脚本](../scripts/workspace_comm_status_compare.py)核验明文归档的长度和摘要，仅选取指定的常量、清单解析及状态函数。文件操作由内存替身提供。Windows 上 32 次 CLI 查询包含 26 次与归档结果逐字段对照、6 次离线边界检查。覆盖 8 种缓存组合、11 个清单问题、大小写差异、同名目录、桥文件、未提供和超限样本。每次查询前后都比较文件字节和修改时间。其中四次直接复制[部署时的原始清单](../recovered/original-deployment/usr/local/lib/workspace-mgr/comm/comm-packages.json)，包含微信 4.1.13.26 和 9 份 wheel，分别模拟空缓存、仅有 wheel、缺一份 wheel 和缓存齐全但桥程序缺失。缓存里只写入合成标记。
