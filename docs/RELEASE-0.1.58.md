# v0.1.58-offline 版本记录

本版在 v0.1.57 的原始部署明文归档基础上加入可重复的归档验证器，并修正文档对部署快照位置的描述。

## 新增内容

- `scripts/verify_original_deployment.py` 校验原始部署归档的文件数、大小、SHA-256 和全部 Python 语法。
- 传入 `--compare-root` 时，验证器会把归档树和外部部署快照逐文件比较，确认没有拷贝截断或换行改写。
- README 和复原状态页明确区分已进入仓库的明文部署树，以及仍保留在仓库外的反汇结果、原版安装包、模型、凭据和真实服务。

## 验证结果

- `python -B scripts/verify_original_deployment.py --syntax --compare-root <原始部署根目录>`：128 个文件全部通过，84 个 Python 文件语法通过。
- Python workspace-mgr 回归：5 个测试通过，Windows 上 1 个 POSIX 专属测试跳过。
- Go 全仓库测试、`go vet`、workspace-proxy 交叉编译、QEMU pc-agent smoke 和 Windows 体验包继续通过。
- 可复现源码包包含 1633 个文件，当前 SHA-256 由 `dist/Claude-Study-source.zip.sha256` 记录。

## 边界

验证器证明的是归档完整性和源码语法。它不会替代真实 Linux root、systemd、nft、xrdp、websockify、微信、外部助手或 SSH 接线验收。
