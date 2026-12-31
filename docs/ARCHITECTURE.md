# 算力站的四个程序如何协作

要从微信收件、隔离区和站点选择开始，可先看[三部分联调](ZONES.md)。本页从站端请求开始。

[返回首页](../README.md) · [功能对照](COVERAGE.md) · [复测与证据](VALIDATION.md)

## 从能跑的最短路径开始

执行 `python scripts/demo.py`，同时打开 [客户端示例](../scripts/demo.py)、[站端入口](../cmd/station/main.go) 和 [任务队列](../vmagent/fixed_jobs.go)。示例把请求直接送到站端，便于单独观察文件与任务的关系。样本联调还会经过网关和两个代理。

```mermaid
sequenceDiagram
    participant C as 演示客户端
    participant S as station
    participant F as 共享目录
    participant Q as 固定任务队列
    C->>S: hello
    S-->>C: hello 与 station.status
    C->>S: put 素材/demo.txt
    S->>F: 核验长度和摘要后提交
    S-->>C: 状态与完成结果
    loop 文件校验、ZIP 打包
        C->>S: run
        S->>Q: 登记任务
        S-->>C: 任务编号与状态
        C->>S: wait
        Q-->>S: 当前结果
        S-->>C: 排队、运行或完成
    end
    C->>S: get 成果中的压缩包
    S-->>C: 长度、摘要、数据
    Note over C: 检查 ZIP 成员路径并逐字节比对
```

[握手](../proto/handshake.go) 协商角色、版本和能力。控制消息采用 4 字节大端长度和 JSON。`t` 指明类型，`id` 关联请求和回复。控制流还会穿插状态与心跳。示例通过 `receive` 处理这些事件，再核对业务回复编号。

[本机双向心跳](../proto/connection.go)使用进程内管道时，读到心跳后把回执交给已有的心跳线程写出。每端队列最多缓存 8 个回执。这样两端同时收到心跳时都能继续读，避免同时阻塞在无缓冲管道的写入操作上。其他连接保留同步应答。用[双向测试](../proto/pipe_test.go)检查两端的未答心跳是否都已清空，以及后续业务消息能否继续交换。

## 四进程模式

1. **工作区与网关**　[compute-gate](../cmd/compute-gate/main.go) 以回放参数启动。[控制连接](../gate/control.go) 处理请求，[策略投递](../gate/policy_delivery.go) 跟踪权限变更。状态、当前策略和对端能力共同决定一项请求能否通过。
2. **PC 本地会话**　[pc-agent](../cmd/pc-agent/main_linux.go) 是 Linux 入口。常驻模式按站点维护进程锁与重试计划。[身份检查](../pcagent/status_linux.go) 核对套接字所在目录、属组与实际对端 UID。连接被明确拒绝时会等待重试。默认演示无需创建这个套接字。
3. **站端分派**　[station](../cmd/station/main.go) 维护共享目录和任务队列，向网关发送站点状态。[VM 适配器](../cmd/station/native.go) 记录挂起请求，转发控制消息并合并任务列表。适配器接收状态回执时限制队列、容量和工作负载范围，并拒绝重复或异常的活动任务，避免坏回执替换上一份有效状态。状态变更先于相关成功回复。撤权会取消在途任务，[文件权限状态](../cmd/station/folder_epoch.go) 防止旧队列在恢复授权后继续执行。
4. **虚拟机侧**　[vm-agent](../cmd/vm-agent/main.go) 在临时目录内提供 [VM 会话](../vmagent/guest_session.go)、[工具记录](../vmagent/guest_inventory.go)、[项目同步](../vmagent/project_sync.go) 和 [任务输出](../vmagent/outlog.go)。[桌面状态](../cmd/vm-agent/desktop.go) 把传输和运行任务计入忙碌判断。

站端与客机之间使用测试适配器。外侧保持控制消息格式，内侧可将控制流与 VM 文件流复用到同一对继承管道。离线联调通过断网客机的虚拟串口连接两侧。此处的进程接线、启动参数和模拟设备描述属于测试设计。

## 三类文件操作

| 操作 | 数据流向 | 阅读入口 |
| --- | --- | --- |
| `put` / `get` | 工作区与站端共享目录之间，可在 VM 关机时使用 | [网关传输](../gate/transfer.go) · [站端文件夹](../vmagent/folder_transfer.go) |
| `vm 放` / `vm 取` | 站端共享目录与运行中的 VM 私有目录之间 | [调用分派](../cmd/station/copies.go) · [站端校验](../vmagent/station_file_stream.go) · [客机校验](../vmagent/guest_file_stream.go) |
| `sync` | 按项目清单计算内容差异，提交新版本并处理冲突 | [网关同步](../gate/sync.go) · [接收分块](../station/upload.go) · [磁盘事务](../vmagent/disk_projects.go) |

### VM 文件流如何结束

[帧编解码](../mux/frame.go) 采用 9 字节头，包含类型、流编号和数据长度。编号 0 留给控制消息，两端按奇偶编号开流。单帧上限 64 KiB，初始窗口 256 KiB，读端消费后返还窗口额度。每个方向最多同时打开 256 条复用流，站端另将待处理文件请求限定为 16 条。后一个数字来自本工程的资源限制。

- **放入**　站端使用 `put.atomic:<字节数>:<客机路径>` 开流。客机确认后，站端发文件内容和 32 字节 SHA-256，再关闭写方向。客机核对长度、摘要、流结束和目标版本，提交暂存文件，然后发 JSON 回执。站端检查错误字段和确认长度。
- **取回**　站端使用 `get.sized:<客机路径>` 开流并关闭写方向。客机返回 8 字节大端长度、正文和 32 字节 SHA-256。站端检查配额、流结束和摘要后才在成果目录发布，重名时选用新名称。
- **取消或断线**　关闭未完成的流会触发重置，等待窗口的写入者会被唤醒。已收齐正文与 FIN 的流在普通断连后仍可读完。撤权取消对应复制。

参见 [复用流压力测试](../mux/session_test.go)、[站端请求测试](../cmd/station/copies_test.go) 和 [两端分离目录测试](../vmagent/station_file_stream_test.go)。`Open` 取消时调用者可以立即返回，对端完全不读时后台写入的回收依赖写超时或会话关闭。四进程适配器设置了 30 秒写超时。

## 修改功能时从哪里开始

| 行为 | 代码入口 | 建议复测 |
| --- | --- | --- |
| 配额、休眠、手动关机 | [电源状态](../station/power.go) · [手动操作](../station/manual_power.go) | `go test ./station ./cmd/vm-agent` |
| 档位、重连、取消 | [网关](../gate/control.go) · [常驻连接](../pcagent/keeper.go) · [策略](../cmd/station/policy.go) | `go test ./gate ./pcagent ./cmd/station` |
| 上传与文件流 | [窗口和关闭](../mux/stream.go) · [客机接入](../cmd/vm-agent/copies.go) | `go test -shuffle=on -count=10 ./mux ./cmd/station` |
| 文档和 PDF | [文档](../vmagent/desktop_docs.go) · [PDF](../vmagent/desktop_pdf.go) | `go test ./vmagent -run 'TestPDF|TestDoc'` |
| 桌面设置 | [设置状态](../station/vm_ui.go) · [回放入口](../cmd/station/ui.go) | `go test ./cmd/station -run TestOperator` |

带 `_gen.go` 的文件记录从样本恢复的字段、布局和工具版本。修改处理逻辑时优先在普通源码中补行为和测试。若新增协议字段，需要单独核对对应样本、位宽和布局。
