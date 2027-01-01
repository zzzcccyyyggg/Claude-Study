# pc-agent Linux QEMU 复测

`scripts/pc_agent_qemu_smoke.py` 使用留存的 Linux initramfs、kernel 和 QEMU
运行时，构造一次性 `-nic none` 客机。脚本在 guest 内追加重建的 Linux
`pc-agent`，由 root 进程创建以下本地边界。

- `/run/compute/gate.sock` 由 UID 1001 创建，目录属主为 UID 1001、组为 GID 1000，目录权限为 0750，套接字权限为 0660
- 一个最小的 Python gate 只回答 `stream.pc`，不连接网络，也不提供其他请求
- `pc-agent` 以 UID 1000、GID 1000 启动，并使用一次性 PID 文件

复测会核对流握手、同一 PID 锁的第二次启动返回码、临时套接字路径拒绝、SIGTERM 取消和 guest 内没有除 `lo` 以外的网卡。QEMU 使用 TCG、临时磁盘、`-nodefaults`、`-display none`、`-monitor none` 和 `-nic none`，退出后删除整个临时目录。

## 运行

默认从留存研究目录寻找运行时。也可以显式传入包含 `qemu-system-x86_64.exe`、`kernel` 和 `base.cpio.gz` 的目录。

```powershell
$env:Path = "C:\Users\张涔\Desktop\赚钱\outputs\EnvBuilder-算力站研究\原版复原\.build\go\bin;" + $env:Path
python -B scripts/pc_agent_qemu_smoke.py --runtime "C:\Users\张涔\Desktop\赚钱\outputs\EnvBuilder-算力站研究\原版复原\.build\linux"
```

成功输出会包含 `stream_handshake`、`pid_lock`、`wrong_path_rejected`、`cancel_exit`、`non_root_agent` 和 `no_nic`，这些值必须全为 `true`。找不到运行时会返回 `skipped`，不会下载文件、安装 WSL、修改宿主机或接触生产套接字。

这项复测证明的是本地 guest 的身份和生命周期边界。它没有证明真实 Linux 主机上的 root 登记、systemd、SSH 配对、跨机撤权或虚拟机桌面接线。
