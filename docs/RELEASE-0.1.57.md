# v0.1.57-offline 版本记录

本版继续补齐隔离区 `workspace-mgr` 中能从服务器部署直接取得的明文辅助组件。它们按字节归档到 `recovered/workspace-mgr/`，不把缺失的真实运行环境伪装成已完成。

## 新增内容

- 归档 `ws-home-owner`，保留 `openat`、`O_NOFOLLOW`、inode 复核和 root/POSIX 权限边界。
- 归档 `ws-novnc-web`，保留 websockify 静态响应的 `Cache-Control: no-cache` 行为。
- 归档 `xfer-server`，保留 authorized_keys 强制命令、固定 `ls`/`put`/`get`/`sweep` 词表、路径/符号链接/覆盖写入检查。
- 归档 `xrdp-front`，保留工作区地址范围、credential 路径限制、`workspace-proxy` 启动和 xrdp 前置流程。
- 扩展 `recovered/workspace-mgr/test_recovered_components.py`，覆盖上述组件的纯输入边界。Windows 上 `ws-home-owner` 的 POSIX 专属测试会明确跳过，源码仍完整保留。
- 按原相对路径归档服务器明文目录 `comm`、`novnc`、`orca`、`setup`、`templates`、`workspace_ctl`、`wxbridge`，以及 `/usr/local/bin/pc` 和 `/usr/local/sbin/workspace-ctl`，共 128 个文件。逐文件校验见 `docs/ORIGINAL-DEPLOYMENT-ARCHIVE.md`。
- 新增 `scripts/verify_original_deployment.py`，可以校验归档清单、全部 Python 语法，并在提供快照根目录时做逐文件字节比较。

## 可复测验证

- 四个新文件与原始部署文件逐字节一致，SHA-256 如下。部署明文树也逐文件保留并列出 SHA-256。
  - `ws-home-owner.original.py` `98672035e5e464eb34efd25dd4818da78f574ded3818439b2045bcf0554fb96d`
  - `ws-novnc-web.original.py` `e5397a9bf686d26c457297a55b612e5b93c099da5576469021b4c8dbbb487c99`
  - `xfer-server.original.py` `bbe8876d1281ec2ef37788d8d87ffdeb5c76c295dd34cb86b60f05fe0a71c853`
  - `xrdp-front.original.py` `c79c235558935ec2800d7c664bd593e3bef6d9b642abeaf4afd471f09dfedfa9`
- Python 明文回归：5 个测试通过，Windows 上 1 个 POSIX 测试跳过。
- Go 全仓库测试、`go vet`、`workspace-proxy` Linux/Windows 交叉编译、Windows 体验包打包、断网 QEMU `pc-agent` smoke 和归档校验继续执行并记录在发布前检查中。

## 边界

这些文件仍依赖原部署环境中的 Linux 权限、systemd、xrdp、websockify、SSH authorized_keys 和实际工作区目录。仓库现在复原了明文逻辑与离线可测边界，真实主机接线仍按 `TODO.md` 的 H3/S1/S6 验收项执行。
