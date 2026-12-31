# X11 微信桌面适配边界

`wxbridge/x11_adapter.go` 把留存的 `wxbridge_lib/x11.py` 中最容易接入真实桌面的命令边界整理成 Go 接口。它不会自动启动微信、登录账号、读取窗口或发送消息。调用方必须显式创建 `X11Adapter` 并调用对应方法。

## 已覆盖的命令边界

| 原始动作 | Go 入口 | 约束 |
| --- | --- | --- |
| `xdotool search --onlyvisible --name/--pid` | `SearchVisibleByName`、`SearchVisibleByPID` | 窗口标题拒绝控制字符，PID 只接受十进制数字 |
| `xwininfo -id` | `Geometry` | 优先读取内容区的绝对坐标和尺寸 |
| `xdotool getwindowgeometry --shell` | `Geometry` | `xwininfo` 失败时才回退 |
| `xdotool getwindowname` | `WindowName` | 只返回窗口标题 |
| 主窗口筛选 | `FindMainWindow` | 由调用方提供 PID，优先 `Weixin`、`微信`、`wechat` 标题，再按面积选择 |
| 前台切换 | `Activate`、`FocusTerminal` | `windowactivate` 失败后回退 `windowfocus` |
| 剪贴板 | `SetClipboard`、`Clipboard` | 使用 `xclip` argv 和 UTF-8 字节，不经过 shell |

`OSX11CommandRunner` 只允许 `xdotool`、`xwininfo`、`xclip` 三个可执行文件，调用使用 `exec.CommandContext` 的参数数组。`DISPLAY` 作为环境变量传入，未指定且系统环境中也没有 `DISPLAY` 时返回不支持错误。测试通过 `X11CommandRunner` 注入固定输出，不需要 X11 会话。

## 仍需实机接线

这层代码没有实现截图、OCR、窗口进程枚举、微信登录、二维码、滚动策略、遮挡判断或发送回执。平台适配器仍需把截图提供给现有 `ProbeChat`、`ReadBubbles` 和 `CheckDelivery`，并由调用方用 `DesktopSupervisor` 管理进程锁和代际。实机验证仍按 [`TODO.md`](../TODO.md) 的 W1、W2、W3 执行。

## 复测

```powershell
go test -count=1 ./wxbridge -run 'TestX11Adapter|TestParseX11Geometry'
```

这些测试只验证 argv、回退顺序、窗口选择和剪贴板边界，不会调用本机 `xdotool` 或 `xclip`。

