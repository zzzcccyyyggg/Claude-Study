# 电脑端设置页的本机 HTTP 回归

在源码根目录运行 [owner_http_smoke.py](../scripts/owner_http_smoke.py)。需要 Python 3.10+ 标准库。第一条命令使用 PATH 下的 Go 1.26+，关闭工具链下载和模块下载，构建本机版 `./cmd/station` 到临时目录。已有本项目本机可执行文件时选其余任一条。省略 `--json` 可看中文摘要。

```text
python -I -B -X utf8 scripts/owner_http_smoke.py --json
python -I -B -X utf8 scripts/owner_http_smoke.py --station .\station.exe --json
python3 -I -B -X utf8 scripts/owner_http_smoke.py --station ./station --json
```

只传可信的本地程序。脚本自行启动并依次关闭 3 个子进程，每次都使用新的临时工作目录，将该进程的用户目录、应用配置和临时位置指向同一目录。它只读取子进程打印的 IPv4 回环随机端口，直接请求 `127.0.0.1`，不使用代理、不跟随跳转。没有指定现有服务的参数。Windows 需要在支持控制台事件的终端运行，脚本向自己创建的独立进程组发送 Ctrl+Break。Linux 仅向对应子进程发送 SIGTERM。退出码须为 0，并在 Python 清理临时目录之前核对目录已空。

## 单次运行的核对结果

| 启动参数 | 页面基址 | 平台字段 | HTTP 请求数 |
| --- | --- | --- | ---: |
| `-offline-owner` | `/` | `windows` | 70 |
| `-offline-owner mac` | `/` | `darwin` | 71 |
| `-offline-panel demo` | `/owner/windows/` | `windows` | 72 |
| 同一 demo 进程 | `/owner/mac/` | `darwin` | 76 |

Windows x64、Python 3.12.10 和 Go 1.26.11 实测，默认构建和指定可执行文件结果相同。每次共 289 个请求，含 229 个 API 请求、44 个演示事件请求及 16 次静态资源读取。HTTP 200 共 182 次，204 共 2 次，另有 105 次预期拒绝（400 × 20、403 × 4、404 × 2、405 × 8、409 × 67、415 × 4）。任一非预期状态、跳转、错误正文类型不符、业务断言失败或子进程异常退出都会使脚本失败。这里的 macOS 指演示模式，未在 macOS 或 Linux 实机验证本次结果。

## 业务边界

- 4 份会话分别请求[原设置页的 18 条路径](STATION-UI-PARITY.md)，配置同时测试读取和保存。Windows 预期安装更新返回 404，其余 17 条均有成功响应。macOS 模式先拒绝尚未就绪的更新，再检查并确认样例版本 `1.6.8`，返回无正文的 204。各页面的根、HTML、CSS、JS 只验响应状态、媒体类型和响应头，不依赖 DOM、文件长度或浏览器执行。实际点击和多标签页行为见另一项[浏览器复测](STATION-OWNER.md#浏览器复测)。
- [HTTP 路由](../cmd/station/owner_http.go)中的 `demo/reconnect` 和 `demo/paired` 是额外的本地回放入口。断开后申请重连，确认前不能开机。固定样例 `qa-owner` 经过预览、申请、断开和迟到确认，须在 HTTP 200 正文看到 `pair.ok=false` 与 `pair.code=stale`。再次申请并成功后仍离线，有效权限为空，重复确认被拒绝。
- 对照 [Go 处理器测试](../cmd/station/owner_http_test.go)，分别保存仅任务和含本地环境的配置，检查无效保存未改变现值，区分 2048 MiB 在用值和 3072 MiB 重启后生效值。测试盘重置后保留工具记录并更换确认值，清空后工具为空。跨平台、重置前和用过的确认值均不能清盘。同一面板进程中还检查另一页的开关机、配置、配对、更新及工具记录保持独立。
- 只使用程序内置的合成配对、组件和工具记录。显示目标只核对 `about:blank#` 前缀。没有连接真实隔离区、启动虚拟机、打开桌面、安装更新或读写用户工作盘。脚本不输出临时确认值。
