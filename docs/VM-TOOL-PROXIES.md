# VM 工具配置的原版对照

[客机环境](VM-AGENT-ENVIRONMENT.md) · [APT 临时目录](VM-AGENT-APT.md) · [HTTP 目标解析](VM-PROXY-TARGET.md) · [原版对照脚本](../scripts/vm_tool_proxy_qemu.py) · [合成输入及预期摘要](../vmagent/testdata/tool_proxy.json)

本次对照限于 Linux amd64 的 `vm-agent --configure-tool-proxies`。本地保留的 `vm-agent-installed.elf` 的 SHA-256 为 `187ec6eb33b6f85371c5b75d4effefee4e0ea1a1beda59c2091c8b84f25485f0`。仓库只包含合成输入、预期退出码和输出文件摘要。真实安装包、ELF、客机基础镜像和用户文件均不随源码分发。

## 怎样复测

```sh
go test -count=1 ./vmagent -run 'ToolProxy|Maven|Gradle|ProxyFiles'
python -I -B -X utf8 scripts/vm_tool_proxy_qemu.py
python -I -B -X utf8 scripts/vm_tool_proxy_qemu.py --runtime "<QEMU 运行目录>" --original "<留存 ELF 文件>"
python -I -B -X utf8 scripts/vm_guest_tests.py --runtime "<QEMU 运行目录>"
```

第一条命令直接用保存的摘要测试合并函数，适用于没有样本的电脑。第二条命令只在一次性 Linux 客机里运行复原程序。第三条命令先在宿主上核对样本哈希，再把已核对的字节放入客机，逐项还原相同的初始文件，分别运行两个程序。第四条命令运行 Linux 版 Go 测试，补测安装记录、身份和链接等操作。缺失运行时输出的 `skipped` 不计作通过。

客机依赖本地保留的 Windows QEMU、内核、固件和带 Python 3.12 的 `base.cpio.gz`。可通过 `--runtime` 或 `REPRO_QEMU` 指定。共用的[启动代码](../scripts/qemu_lab.py)只创建内存文件系统，不挂载宿主文件夹或磁盘，禁用网卡。客机断言网络接口仅有 `lo`。两个程序都以非 root 身份运行，传入特意不同的 `HOME` 来检查目录选择。

## 已观察到的行为

| 入口或函数 | 当前样本地址 | 行为 |
| --- | --- | --- |
| `ToolProxyHelper` | `0x7323c0` | 用户和组的真实、有效编号均为 1000，附加组为空或只含 1000。身份不符返回 64 |
| `configureToolFiles` | `0x732540` | 使用固定的 `/home/dev`。先更新 `.m2/settings.xml`，再独立更新 `.gradle/gradle.properties`。无法打开家目录返回 3 |
| `regularConfig` | `0x7327e0` | 已有目标须为当前有效用户可写的普通文件，属主对应当前用户且只有一个硬链接，大小至多 1 MiB |
| `updateToolFile` | `0x7328a0` | 不改写相同内容，更新后也不得超过 1 MiB。临时文件模式 0600，写完同步，提交前核对旧文件身份。新建不得覆盖并发写入的文件 |

退出码以位组合。Maven 和 Gradle 的写入或解析失败分别占 1 和 2，替换冲突配置分别占 4 和 8。首次补齐缺项不算冲突。例子中已有空 Maven 文件与过期 Gradle 代理同时出现时，首次返回 9，再次返回 1。原文件继续为空，Gradle 的设置已生效。

- **Maven**　只更新同一命名空间内 `settings/proxies/proxy` 的直系节点。受管 ID 是 `wscompute-http` 和 `wscompute-https`。其他仍生效的代理会被停用，已停用的 `vm-agent` 条目原样保留。修正时保留无关 XML、注释、前缀和原编码。不存在的文件会新建，已有空文件、损坏 XML、重复受管 ID 或不能无损还原的编码会拒绝。
- **Gradle**　管理 HTTP 与 HTTPS 的主机、端口以及 `systemProp.http.nonProxyHosts` 五个键。处理 Java 转义、续行、注释和换行格式，保留用户名及其他无关键。无法解析的 Unicode 转义、NUL 和悬空续行会拒绝。
- **复原工程的差异**　原版新建时使用 `RENAME_NOREPLACE`。跨平台回放以同目录硬链接发布并移除临时名来避免覆盖。Windows 不模拟 Linux UID 和组。`GuestSession.setup` 在区域验证通过后只处理带回放标记的私有家目录。应用程序可通过 `ToolProxyStatus` 读取结果，文件告警不改变协议确认。独立入口只支持 Linux 客机。

## 结果与限制

121 组初始文件各运行两遍，每个程序再做 13 项身份与文件检查，一共 510 次独立进程调用。两个程序的文件字节、退出码、更新后的权限和第二次运行时的文件身份、修改时间都满足检查。额外覆盖只读文件、其他属主、硬链接、目录与末级符号链接、管道、输入超限和合并后超限。客机和 QEMU 均退出 0。

该结果不覆盖任意编码的 XML、掉电时的持久化、实际 Maven/Gradle 解析、可用的网络转发或真实软件包下载。所测的代理配置和真正的转发授权分别验收。
