# vm-agent 的执行环境和只读查询

[返回首页](../README.md) · [环境生成器](../vmagent/environment.go) · [客机查询](../vmagent/guest_environment.go) · [配置文件复测](VM-TOOL-PROXIES.md) · [APT 策略](VM-AGENT-APT.md)

`pc exec -- printenv TZ LANG LANGUAGE` 可以通过网关和站端查询当前客机的区域配置。`pc exec -- env` 返回完整的客机环境预览。两条命令只处理复原的变量，不会运行系统的 `env` 或 `printenv`，也不会从电脑读取同名变量。

## 客机逻辑

1. `BuildRecoveredEnvironment` 先填入 `HOME=/home/dev`、`USER=dev`、`LOGNAME=dev`、`SHELL=/bin/bash`、`TERM=dumb`，以及时区、语言、路径、HTTP 代理、`NO_PROXY` 和 `JAVA_TOOL_OPTIONS`。时区和语言取最近一次有效的 `setup`。无区域时默认为 `America/Los_Angeles` 与 `C.UTF-8`。
2. 原版按字节排序 `/opt/tools/*/bin` 的匹配项，最后追加 `/usr/local/bin:/usr/bin:/bin`。显式的 `RecoveredToolPath` 会展开给定的绝对路径模式。离线查询只按当前站已校验的工具安装记录构造逻辑路径，不读取宿主 `/opt`。
3. 原生 `exec.start` 在填好默认值后应用通过 `vmproto.ExecStart.Validate` 的请求赋值。普通键可以覆盖默认值。重复键、非法键名、超长值和 NUL 字节均被拒绝。保留键包括 `HTTP_PROXY`、`HTTPS_PROXY`、`NO_PROXY`、`ALL_PROXY`、四者的小写形式以及 `JAVA_TOOL_OPTIONS`。
4. 仅在没有 `LANGUAGE` 这个键时，按 `LC_ALL`、`LC_MESSAGES`、`LANG` 找第一个非空值。以大写 C 开头即停止且不生成偏好。`zh_CN.UTF-8` 生成 `zh_CN:zh`，显式 `LANGUAGE=` 保留空值。
5. 排序对象是完整的 `KEY=VALUE` 字符串，例如 `A0=1` 排在 `A=1` 前。指定变量名时按请求顺序输出，保留重复项，空值占一行。缺少任一键时仍输出其他已找到的值，任务退出码为 1。

## 进程和权限边界

直接 `pc exec` 仍不允许注入环境或指定项目目录。`env` 不接受参数，`printenv` 最多接收 64 个规范变量名，两者都不能启动其他命令。查询输出超过 512 KiB 会在启动固定工作进程前拒绝。原生请求中的环境赋值仅在合成查询结果中使用。

`LocalJobs` 使用当前程序的固定 `-offline-worker` 入口。工作进程只收到经 `BuildOfflineEnvironment` 生成的基础环境和标准输入中的结果。客机代理、请求赋值和宿主环境都不传入该进程。客机配置文件只在专用回放根下合并，既不修改主机代理，也不创建转发连接。

## 证据和复跑

| 材料 | SHA-256 |
| --- | --- |
| `vm-agent-installed.elf`，本轮执行环境与工具配置的对照样本 | `187ec6eb33b6f85371c5b75d4effefee4e0ea1a1beda59c2091c8b84f25485f0` |
| `vm-agent-linux-amd64.elf`，早期调用图样本 | `0030d25611c6e98ace983f7324b072bd8faa6b7b6e5467ed4907662eb4f64ea4` |
| `vm-agent-linux-amd64.reading.json` | `23b851c65841e1234b3d1fed890cd11a3ead1fa4a706ee8a29ac193ac350a75e` |

```sh
go test -count=1 ./vmagent ./station -run 'Environment|LocalCheck|WorkerLifecycle'
python -I -B -X utf8 scripts/pc_agent_qemu_smoke.py
```

[五进程测试](PC-AGENT-LAB.md)在网关重启前后分别查一次环境，核对时区、语言、代理、独立任务编号及回放目录的文件。这里运行的是重建程序。原版二进制的动态对照范围限于[独立工具配置命令](VM-TOOL-PROXIES.md)。
