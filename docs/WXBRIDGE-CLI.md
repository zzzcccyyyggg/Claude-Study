# wxbridge 离线控制入口

`cmd/wxbridge` 复现原部署的本地控制命令，默认使用 `WXBRIDGE_HOME`，也可以在命令前显式传入 `--home DIR`。状态目录必须是非根绝对路径，首次使用时会建立受保护的离线存储标记。

```text
wxbridge version
wxbridge --home /tmp/demo-wxbridge status
wxbridge --home /tmp/demo-wxbridge pause [on|off|status|toggle]
wxbridge --home /tmp/demo-wxbridge watch --once
wxbridge diag 1,3,5
wxbridge --home /tmp/demo-wxbridge calibrate --input calibration.json
wxbridge --home /tmp/demo-wxbridge worktree [path:/home/ws01|name:共享|branch:main]
```

`status` 读取 `status.json`、`title.json`、`contacts.json` 和暂停状态。`watch --once` 使用 `wxbridge.Watch` 状态机记录一轮，并检查 `WXBRIDGE_CONTROL_DIR/off`。`diag` 解析原版诊断步骤并保存 `diag.json`。`calibrate` 读取合成窗口和五条轨迹，调用现有五点校准逻辑并保存 `layout.json`。`worktree` 只保存经过白名单校验的选择器。

这些命令没有启动真实微信、X11、Orca、SSH 或网络连接。`watch` 也不会拉起真实桥进程。它们为三区离线回放、目录迁移和命令参数检查提供本地控制面，真实桌面接线仍由 W1、W2 和 A1 待办跟踪。

在仓库根目录运行以下检查。

```text
go test -count=1 ./cmd/wxbridge ./wxbridge
```
