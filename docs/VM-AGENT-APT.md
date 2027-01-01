# VM 代理的 APT 策略与离线记录恢复

[代理配置](VM-AGENT-PROXY-AUDIT.md) · [策略渲染](../vmagent/apt_policy.go) · [目录生命周期](../vmagent/apt_policy_files.go) · [测试](../vmagent/apt_policy_test.go)

`aptManager.policy` 为一次工具链操作建立独立目录。样本中的工具链使用 `/run/wscompute/apt-policy-<随机数>`。目录内有 `apt.conf`、`debian.sources` 和空目录 `empty`。这套路径与通用 guest setup 的临时文件分开处理。

## 静态证据

电脑端留存的 `vm-agent-installed.elf` 的 SHA-256 为 `187ec6eb33b6f85371c5b75d4effefee4e0ea1a1beda59c2091c8b84f25485f0`。下表地址对应这个样本的 Linux amd64 虚拟地址。核对过程只读取程序段、字符串和调用指令。

| 地址 | 观察结果 |
| --- | --- |
| `0x725fe7`、`0x880530` | `runAptToolchain` 复制默认管理器。第二个字符串字段是 `/run/wscompute`，第一个字段 `/home/.wscompute-apt` 对应另一处记录目录 |
| `0x729105–0x729121` | `aptManager.policy` 把第二个字段和 11 字节前缀 `apt-policy-` 传给 `os.MkdirTemp` |
| `0x86dcad`、`0x7295f4` | `debian.sources` 是 308 字节的两段 deb822 文本，SHA-256 为 `8abf8cc4e1dae5c6bde55fd1b15691d48c80073c263707b13d3528a3b5b542dc` |
| `0x86dde1`、`0x7292f6` | `apt.conf` 首段长 696 字节，SHA-256 为 `db39258b2d2d868e800742210ce0af253fc1a5a91bca029b56133b533f270e8a`，与 `BuildToolProxyFiles().APTConfig` 一致 |
| `0x7292d5–0x729465` | 先追加 `Dir::Etc::sourcelist` 指向同目录的 `debian.sources`，再依次追加 `parts`、`sourceparts`、`preferencesparts` 指向 `empty`。四个路径均按 Go `%q` 引用 |
| `0x729486–0x729885` | 先建 `empty`，再写源文件和配置文件。依次对 `debian.sources`、`apt.conf`、`empty` 和策略目录设置 0644、0644、0755、0755 |
| `0x7298a4–0x729966` | 返回五项有序的子进程环境和清理函数 |
| `0x72997c–0x7299b2`、`0x729a36` | 建立目录后的写入或权限设置失败时调用清理函数。该函数递归删除本次临时目录 |

源文件只列 Debian trixie、trixie-updates、trixie-security 的 main 组件，两个源都使用 `/usr/share/keyrings/debian-archive-keyring.gpg`。测试同时固定两个原始字节段的摘要和一个完整渲染样例的摘要。

以 `/run/wscompute/apt-policy-1234567890` 为测试路径，返回的环境如下。

```text
APT_CONFIG=/run/wscompute/apt-policy-1234567890/apt.conf
PATH=/usr/sbin:/usr/bin:/sbin:/bin
HOME=/root
LC_ALL=C
DEBIAN_FRONTEND=noninteractive
```

## 离线接口

- `RenderAPTPolicy(dir)` 接收已经选定的 Linux 绝对目录，生成路径、两份文件内容和独立的 `Env` 切片。它不访问文件系统。路径需要规范且不含控制字符，目录名应以 `apt-policy-` 开头，前缀后至少有一个字符。
- `PrepareAPTPolicy(root)` 接收调用方用 `os.OpenRoot` 打开的私有临时目录，用它代表客机的 `/run/wscompute`。实际文件只写入这个根下的新子目录。`policy.Directory` 和 `policy.Env` 始终包含客机路径，临时根在宿主上的位置不会写进文件。宿主上的相对落点为 `path.Base(policy.Directory)`。
- 成功后必须先调用返回的 `cleanup()`，再关闭传入的根句柄。清理会核对目录身份，拒绝删除替换后的同名目录，重复调用会返回首次清理的结果。测试包含中途写入失败、同名替换、重复清理和两个并存的策略目录。调用方应保持暂存目录私有，避免其他进程同时改名或写入。

```sh
go test -count=3 -shuffle=on -run '^TestAPTPolicy' ./vmagent
```

本轮在 Windows 和无网 Linux amd64 客机中运行了六项测试。Linux 以 UID 1000、`umask 0077` 运行并核对最终权限。Windows 只核对文件类型和内容，不据此推断 Unix 权限。

## 安装、检查和重试

[显式 Linux 执行器](../vmagent/apt_install.go)使用同一份策略完成索引更新和精确安装。默认离线入口仍使用合成清单。测试向执行器传入记录命令的函数与合成的 dpkg 数据，不运行实际 APT、dpkg 或网络访问。

| 证据 | 对应实现 |
| --- | --- |
| `0x880550`，`0x7288e0`，`0x728700` | 读取 `/var/lib/dpkg/status`。按空行分段，识别 `Package`、`Architecture`、`Status` 三个字段。仅接受当前架构或 `all`，以 ` ok installed` 结尾的状态计为已装，扫描行上限 4 MiB |
| `0x72ae7d–0x72aef6` | 先运行固定 `/usr/bin/apt-get update`，失败时不执行安装 |
| `0x72af08–0x72af7a`，`0x72b96f–0x72ba83` | 按 `install -y --no-install-recommends --no-remove --` 的顺序传参，每个待装包使用独立的 `?exact-name(包名)` 参数 |
| `0x728f20`，`0x72b048` | 工作目录为 `/`，使用策略生成的五个环境项，执行后再读包状态。进程成功但目标包未装也判错 |
| `0x7269e0`，`0x72ae55`，`0x72b661` | 请求清单去重排序，执行前后分别保存状态 |

[离线记录](../vmagent/apt_receipts.go)在调用前写入 `Pending`。取消时保留待核对项，部分成功时只把已验证的包移入已安装集合，未完成项仍可查询和重试。重试成功后清除对应失败状态，其他任务记录保留。仅在显式提供 `LinuxToolchainRunner` 且客机中存在合格的 `/run/wscompute` 时，才会进入操作系统执行路径。

```sh
go test -count=1 ./vmagent -run 'APT|RestoreMarker|ToolchainRunner'
python -I -B -X utf8 scripts/vm_guest_tests.py
```

## 从原版状态文件恢复所有者变更

[状态解码](../vmagent/apt_recovery.go)和 [Linux 恢复入口](../vmagent/apt_recovery_linux.go)使用 [Go 类型元数据](../vmagent/types_gen.go)中的 `aptState` 和 `ownerAptChange`。`DecodeAPTState(data)` 可在各平台读取单份内存副本。`RecoverOfflineAPT(ctx, guest)` 在 Linux 上处理调用者明确打开的私有合成目录。其他平台返回 `errors.ErrUnsupported`。

`guest` 代表一棵临时客机文件树，必须有自有且不可由组或其他人写入的 `home` 子目录。它与映射 `/home/dev` 的 `DiskProjects` 根及 `.pc/offline-tools/tools-fixture.json` 相互独立。入口只读写 `guest` 内相对路径 `home/.wscompute-apt`。使用下列两份数据可复现一次合并。

`home/.wscompute-apt/state.json` 的初始内容为

```json
{"removing":"jq","packages":["jq","git"],"pending":["jq","tree"],"failed":["jq","tree"],"reason":"上次未完成"}
```

`home/.wscompute-apt/root-apt-00000000000000000042-.root-apt-873` 的内容为

```json
{"Add":["tree","cmake","cmake","jq"],"Remove":["jq"]}
```

将私有测试根传给 `vmagent.RecoverOfflineAPT(ctx, guest)` 后，返回的 `APTState` 和保存的 `state.json` 对应以下内容。

```json
{"removing":"jq","packages":["cmake","git","tree"],"pending":["tree"],"failed":["tree"],"reason":"上次未完成"}
```

`Add` 合并进 `packages` 并排序去重，原有 `pending` 和 `failed` 不会因此消失。`Remove` 随后从三份名单中移除指定包。最后一个失败项被移除时一并清空 `reason`。独立字段 `removing` 保留给后续的 dpkg 状态核对。`packages` 记录用户选择，无法单凭这份记录断定软件已经安装。

| 样本地址 | 对照行为 |
| --- | --- |
| `0x726e00–0x7279a0` | `aptManager.load` 对 `state.json` 使用非阻塞、拒绝跟随链接的打开方式，核对普通文件、有效 UID、单一硬链接和权限。读取至多 1 MiB 加一字节，超出 1 MiB 拒绝。校验 `removing` 和三个列表的包名。 |
| `0x727ea0`、`0x72809b–0x728299` | `aptTrustedDir` 检查有效 UID 和权限。父目录禁止组及其他人写入，记录目录禁止组和其他人访问。需要时以 0700 创建记录目录，以 0600 创建 `lock`。 |
| `0x7282ad`、`0x728396`、`0x72856b` | 通过 `flock(LOCK_EX\|LOCK_NB)` 加独占锁，每 150 毫秒重试。取得锁后处理所有者事件。关闭文件描述符释放锁，保留锁文件供等候者使用。 |
| `0x71fced–0x71fd8b`、`0x72018b–0x720472` | 原钩子在新增或移除列表非空时保存事件。临时前缀为 `.root-apt-`，发布格式为 `root-apt-%020d-%s`。离线入口只消费已经发布的文件。 |
| `0x720760–0x720d31`、`0x70c440–0x70c576` | 按 `root-apt-*` 文件名顺序逐份验证、合并并保存。每份保存成功后才删除该事件。中途失败时，之前提交的事件已生效，当前及后续事件可供修复后重试。 |
| `0x7279e0–0x727e20` | 写同目录 `.state-*` 临时文件。JSON 尾部包含换行，文件同步并关闭后重命名，再同步目录。重命名后、删除事件前中断时，重放同一事件的结果保持不变。 |

离线入口另要求合成根本身私有，对锁和事件也检查所有权、链接和权限，事件大小同样限制为 1 MiB。为避免重写时丢字段，未知或重复的 JSON 键、空事件和无效 UTF-8 均会被拒绝。调用方须保持临时树私有，避免不遵守锁约定的写入者。恢复操作不会主动运行系统钩子、查询实际包数据库、调用包管理器或改动已有工具清单。

[跨平台解码测试](../vmagent/apt_recovery_test.go)和 [Linux 文件测试](../vmagent/apt_recovery_linux_test.go)覆盖先后顺序、重复事件、失败重试、超限保存、链接与 FIFO 拒绝以及进程间锁。`scripts/vm_guest_tests.py` 在无网卡 RAM 客机内以 UID 1000 执行，另启同一个测试二进制持有合成锁文件，检查等待取消和解锁后恢复。

原版 `/var/lib/dpkg/updates` 中断修复、`removing` 与真实 dpkg 状态的核对、`ownerAptConfig` 和终端钩子的实际执行仍在本次离线范围之外。
