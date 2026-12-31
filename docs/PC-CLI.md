# `pc` 命令行

[返回首页](../README.md) · [站端功能表](COVERAGE.md) · [待办清单](../TODO.md#p2-原版差异与兼容性)

仓库现在包含一个 Linux 用户端 `cmd/pc`。它连接当前工作区的 `compute-gate` Unix 套接字，使用与原版 `/usr/local/bin/pc` 相同的长度前缀 JSON 帧。命令只提交预定义的站端操作，不执行用户提供的 Shell 字符串。

## 支持的操作

```sh
pc status
pc tasks
pc --json status
pc 站
pc 用 2
pc jobs
pc vm ensure
pc vm stop
pc port list
pc port open 8123
pc port close 8123
pc toolchain list
pc toolchain add go@1.26
pc toolchain rm go@1.26
pc toolchain apt jq sqlite3
pc toolchain apt --组 基础
```

套接字默认是 `/run/compute/gate.sock`，也可以用 `PC_SOCKET` 或 `COMPUTE_GATE_SOCKET` 指定绝对路径。`pc 用 N` 把当前站号保存到用户状态目录。Linux 默认是 `~/.local/state/pc/station`，目录和文件使用私有权限。

`toolchain` 会提交固定版本和 SHA-256，随后读取 `exec.read` 直到任务结束。工具包是否可用仍由 VM 代理和策略决定，离线环境会按原错误返回。`port` 只管理虚拟机回环端口，不能监听主机端口。

`vm ensure` 和 `vm stop` 只发送虚拟机开关机控制请求。普通输出分别是启动请求已发送或虚拟机已关机，`--json` 返回站端的确认对象。站端会根据当前权限、文件复制、项目同步和任务状态拒绝不安全的关机。

`tasks` 输出 34 项固定任务清单，不会启动算力站。

## 边界

当前命令已经覆盖状态、站点选择、作业查询、虚拟机开关机、端口控制和工具链请求。文件收发、固定任务、受控程序、原生执行、虚拟机文件和桌面操作仍通过三区助手入口与协议测试覆盖，通用 Shell 执行也不会开放。真实 Unix 套接字、真实账号和跨机器配对需要按 [TODO](../TODO.md) 的实机项目验收。
