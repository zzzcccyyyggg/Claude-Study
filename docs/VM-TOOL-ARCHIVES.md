# vm-agent 工具包的安装、更新与移除

[VM 配置文件](VM-TOOL-PROXIES.md) · [TAR 链接](VM-ARCHIVE-LINKS.md) · [移除事务](VM-ARCHIVE-REMOVE.md) · [APT 系统包](VM-AGENT-APT.md) · [待办](../TODO.md#p2-原版差异与兼容性)

本页地址来自 Linux amd64 安装样本 `vm-agent-installed.elf`，SHA-256 为 `187ec6eb33b6f85371c5b75d4effefee4e0ea1a1beda59c2091c8b84f25485f0`。原始函数名、调用位置、立即数和字符串用于核对控制流。服务器明文和开源仓库中的其他版本不能直接套用这些地址。

## 能核对的规则

| 原程序位置 | 行为 | 复原实现 |
| --- | --- | --- |
| `runArchiveToolchain`，`0x72bd15` 起 | 固定走客机回环 HTTP 代理 `127.0.0.1:3128`。拨号和 TLS 握手分别限时 20 秒，等待响应头 45 秒，禁用自动压缩 | [下载器](../vmagent/tool_download.go) |
| `0x733420`、`0x72eac5` 附近 | 重定向仅接受无用户信息的 HTTPS 地址，已有 8 个请求时拒绝继续。要求状态 200，压缩包最多 512 MiB，核验 SHA-256 | [内存传输测试](../vmagent/tool_download_test.go) |
| `0x72fe60–0x7300cc` | 路径最多 4096 字节，处理单个 `./` 和尾部斜线。顶层目录须匹配清单，安装记录文件名保留给安装器 | [成员路径](../vmagent/tool_runner.go) |
| `0x730209–0x730261`、`0x73134d` | 最多 150,000 个成员，累计文件内容 2 GiB。TAR 另限原始解压流 2304 MiB，包含头与填充 | [逐块计量](../vmagent/tool_runner.go) |
| `0x73031e–0x7303a8` | 新文件先以 `0600` 创建。原成员有任意执行位时设为 `0755`，其余设为 `0644` | [文件落盘](../vmagent/tool_runner.go) |
| `0x730f07–0x730fe3` | `tar.xz` 从标准输入读取，固定使用 `/usr/bin/xz --decompress --stdout --memlimit-decompress=128MiB`，环境为 `PATH=/usr/bin:/bin` 和 `LC_ALL=C` | [解包器](../vmagent/tool_runner.go) |
| `0x72c912–0x72c92f`、`0x72fa40–0x72fb08` | `go@1.26` 对应目录 `go-1.26`。检查 `bin` 下可执行的普通文件，Maven 使用 `mvn`，Python 使用 `python3`，其余取工具名前缀 | [安装检查](../vmagent/tool_installation.go) |
| `0x72d408–0x72d4c3` | 在暂存树写入紧凑 JSON `.wscompute-tool.json`，记录 `id`、`version` 和 `sha256`，随后调整目录权限 | [安装记录](../vmagent/tool_installation.go) |
| `0x72d544–0x72d591` | 升级调用 `renameat2`，标志为 2，即 `RENAME_EXCHANGE`，之后同步父目录。初次安装走重命名分支 | [Linux 发布](../vmagent/tool_publish_linux.go) |
| `0x72cc67–0x72ce49` | 移除时先把目标移入事务区，成功与未安装两种情况有不同回执 | [移除和回滚](VM-ARCHIVE-REMOVE.md) |

## 在复原版中的行为

普通离线会话默认只维护合成记录。显式注入 `LinuxToolchainRunner` 后才允许走安装路径。安装入口会对照当前架构[内置清单](../vmproto/catalog/)中的完整条目。下载测试使用预设 HTTP 应答，没有访问外部站点。客机路径 `/opt/tools` 在离线树中对应 `.pc/offline-tools/tools`。

1. 先核对目录属主与权限，再对打开的工具目录加可取消的文件锁。移除与安装共用锁，已有待核对的事务时保留副本并停止安装。
2. 下载至私有临时文件。核验摘要后才解压。`tar.gz` 和 `tar.xz` 共用 TAR 读取器，读取结束后继续消费尾部以检查流错误。ZIP 遇到链接即拒绝。TAR 链接的解析顺序和额外限制见[专项说明](VM-ARCHIVE-LINKS.md)。
3. 在临时目录检查主程序和回执，验证通过才对外发布。Linux amd64 和 arm64 更新使用目录原子交换。首次安装额外使用 `RENAME_NOREPLACE`，拒绝覆盖并发创建的同名目录。若内核不支持对应操作则报错。Windows 的合成测试使用保留旧目录的重命名流程。
4. 在锁释放前重新合并[离线索引](../vmagent/tool_archive_index.go)，保留其他工具和 APT 状态。磁盘树已发布且有效而索引未落盘时，重复安装可补记且不会重新下载。仅有索引、缺少主程序或磁盘记录不匹配时不会据此误报成功。

安装树交换和本地索引更新是两个提交步骤。交换前解包失败可以保留旧树。交换后同步、清理或写索引失败会报告错误，不能保证整台机器断电后自动回到旧版。已有移除事务不会自动删除。保留现场供后续核对。

## 复测

```sh
go test -count=1 -run 'ToolArchive|Toolchain|ToolDownload|ArchiveMember|ReplaceToolDirectory|ExtractTar' ./vmagent
python -I -B -X utf8 scripts/vm_guest_tests.py --runtime "<本地 Linux 客机运行时>"
```

第二条在一次性无网 Linux amd64 客机中以 UID 1000 运行，包含原子交换、锁等待取消、前向链接、硬链接、真实目录权限错误与回滚、清单补记和并发移除。仅使用合成文件，未把归档里的程序当作可执行文件启动。对真实下载、上游架构包、工具启动、客机升级和断电恢复，仍需专用环境验证。
