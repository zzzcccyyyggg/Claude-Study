# v0.1.60-offline 版本记录

本版继续补齐原始部署树，加入服务器侧 `workspace-compute-selftest` 和原始二进制证据清单。

## 新增内容

- 归档 `/usr/local/sbin/workspace-compute-selftest`，保留真实算力站自检的 SSHD、强制命令、配对、撤权和清理检查顺序。
- 原始部署明文归档从 128 个文件扩展为 129 个文件，验证器逐文件比对全部通过。
- 新增 `docs/ORIGINAL-BINARY-MANIFEST.md`，记录 `compute-gate`、`pc-agent`、`vm-agent` 样本和明文 `pc` 的字节数与 SHA-256。二进制本体仍不进入公开仓库。

## 验证结果

- `verify_original_deployment.py --syntax --compare-root`：129 个文件全部匹配，84 个 Python 文件语法通过。
- Python workspace-mgr 回归 5 项通过，Windows 上 1 个 POSIX 专属测试跳过。
- Go 全仓库测试、`go vet`、workspace-proxy 交叉编译、QEMU pc-agent smoke 和核心 Linux 二进制构建通过。

## 边界

自检脚本是原始部署证据，执行它仍需要 Linux root、真实 systemd、sshd、账号、网络和可撤销的测试配对。公开仓库不会直接运行或分发它。
