# v0.1.59-offline 版本记录

本版增强原始部署归档验证器，确保清单和目录之间不存在未登记文件、重复条目或符号链接。

## 新增内容

- `scripts/verify_original_deployment.py` 现在同时检查 manifest 的重复条目、归档目录中的额外文件、缺失文件和符号链接。
- 归档验证仍支持 Python 语法检查以及 `--compare-root` 逐文件字节比较。

## 验证结果

- 128 个原始部署文件全部匹配，84 个 Python 文件语法通过，未发现额外文件或符号链接。
- Python workspace-mgr 回归 5 项通过，Windows 上 1 个 POSIX 专属测试跳过。
- Go 全仓库测试、`go vet`、workspace-proxy 交叉编译、QEMU pc-agent smoke 和 Windows 体验包继续通过。

## 边界

验证器证明的是归档完整性和源码语法。它不会替代真实 Linux root、systemd、nft、xrdp、websockify、微信、外部助手或 SSH 接线验收。
