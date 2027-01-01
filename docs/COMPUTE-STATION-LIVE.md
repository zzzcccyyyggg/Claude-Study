# 原始 Windows compute-station 端口

仓库现在保留了从服务器 `netns-egress-infra/compute-station` 源码得到的独立端口 `cmd/compute-station-live`。它包含原始的 `pair`、`run`、暂停控制、SSH `hello`/`station.status`、spool、文件锁、MCP 授权和 Windows 沙箱适配代码。

这个端口与默认的离线 `cmd/compute-station` 分开。它不会被现有 Windows 体验包默认启动，构建和运行需要显式指定命令：

```sh
go run ./cmd/compute-station-live --version
go build -o compute-station-live ./cmd/compute-station-live
```

`pair` 和 `run` 会执行真实 SSH、写入私钥和配置、建立常驻 worker，并可能访问远端算力站。当前仓库没有对它们自动调用，也没有把它们接入默认演示脚本。请只在专用测试主机、固定 host key、可撤销账号和可回滚目录下使用。

默认离线控制面仍是 [`COMPUTE-STATION-CLI.md`](COMPUTE-STATION-CLI.md)。它的 `pair --dry-run --pair-file` 只校验已生成材料，不发起 SSH。

## 已验证

端口目录包含原始源码的非测试实现和对应测试。当前环境下以下命令通过：

```sh
go test ./cmd/compute-station-live ./internal/recoveredstation/...
```

`internal/recoveredstation` 是为了避免与仓库现有离线控制面冲突而采用的命名空间。源文件中的原始 import 已改为当前仓库模块路径，协议、spool、锁和安全边界保持原结构。
